#!/usr/bin/env bash
# Starts and stops the Langfuse of run.sh, for the test. Only run.sh sets what this needs.
#   control.sh up <project-id>      start Langfuse with this project. Again with another id, Langfuse adds that project
#   control.sh stop | start         stop Langfuse's web part, or start it again. Its data stays
#   control.sh key <secret>         start Langfuse again with what new-key.sh made, as NAME=value lines on stdin. In the cluster only
#   control.sh route closed | open | none   put agentgateway in front of Langfuse, on PORT+1. It lets the two calls through that the driver needs, all, or nothing. In the cluster only
# In containers on this computer (LANGFUSE_WHERE=compose), or in a namespace of the test cluster (cluster).
# In the cluster, a kubectl port-forward on 127.0.0.1 stands in for the published port. It goes while the web part is stopped.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
action=${1:?up, stop or start} project=${2:-x}

compose() { PROJECT_ID=$project docker compose -f "$here/compose.yml" "$@"; }
k() { "${KUBECTL:-kubectl}" --namespace "$LANGFUSE_NAMESPACE" --request-timeout=60s "$@"; }
unforward() {
    if [ -f "$LANGFUSE_FORWARD" ]; then kill "$(cat "$LANGFUSE_FORWARD")" 2>/dev/null || true; rm -f "$LANGFUSE_FORWARD"; fi
}
forward_gateway() {
    if [ -f "$LANGFUSE_FORWARD.gateway" ]; then kill "$(cat "$LANGFUSE_FORWARD.gateway")" 2>/dev/null || true; fi
    nohup "${KUBECTL:-kubectl}" --namespace "$LANGFUSE_NAMESPACE" port-forward --address 127.0.0.1 svc/traces "$((PORT + 1)):8080" >/dev/null 2>&1 &
    echo $! >"$LANGFUSE_FORWARD.gateway"
    for _ in $(seq 60); do # without a route, it answers 404
        if curl -qs -o /dev/null "http://127.0.0.1:$((PORT + 1))/"; then return 0; fi
        sleep 1
    done
    echo "the port-forward to the gateway doesn't answer" >&2
    exit 1
}
forward() { # until the port answers, or a minute has gone
    unforward
    nohup "${KUBECTL:-kubectl}" --namespace "$LANGFUSE_NAMESPACE" port-forward --address 127.0.0.1 svc/web "$PORT:3000" >/dev/null 2>&1 &
    echo $! >"$LANGFUSE_FORWARD"
    for _ in $(seq 60); do
        if curl -qsf -o /dev/null "http://127.0.0.1:$PORT/api/public/ready"; then return 0; fi
        sleep 1
    done
    echo "the port-forward to Langfuse doesn't answer" >&2
    exit 1
}
web_runs() { # the stores and the worker first, as compose.yml has them
    for d in postgres clickhouse redis minio worker web; do k rollout status "deployment/$d" --timeout=600s >/dev/null; done
}

case ${LANGFUSE_WHERE:?run run.sh}/$action in
compose/up)
    compose up -d --wait --wait-timeout 240 clickhouse postgres
    compose up -d ;;
compose/stop) compose stop web ;;
compose/start) compose start web ;;
cluster/up)
    unforward
    # Without the key of new-key.sh: Langfuse would move it to this project.
    k set env deployment/web "LANGFUSE_INIT_ORG_ID=$project" "LANGFUSE_INIT_PROJECT_ID=$project" LANGFUSE_INIT_PROJECT_PUBLIC_KEY- LANGFUSE_INIT_PROJECT_SECRET_KEY- >/dev/null
    k scale deployment/web --replicas=1 >/dev/null
    web_runs
    forward ;;
cluster/stop)
    unforward
    k scale deployment/web --replicas=0 >/dev/null
    k wait --for=delete pod --selector app=web --timeout=120s >/dev/null ;;
cluster/key)
    k create secret generic "$project" --from-env-file=/dev/stdin >/dev/null
    unforward
    k set env deployment/web --from="secret/$project" >/dev/null
    web_runs
    forward ;;
cluster/route)
    # The whole configuration each time, and a new pod: so the change is there when this ends.
    case $project in
    none) routes='' ;;
    closed) routes='{ matches: [{ method: POST, path: { exact: /api/public/otel/v1/traces } }, { method: GET, path: { exact: /api/public/projects } }], backends: [{ host: "web:3000" }] }' ;;
    open) routes='{ matches: [{ path: { pathPrefix: / } }], backends: [{ host: "web:3000" }] }' ;;
    *) echo "route closed, open or none" >&2; exit 1 ;;
    esac
    printf '%s\n' 'config: { adminAddr: "off", statsAddr: "off", readinessAddr: "0.0.0.0:15021" }' "binds: [{ port: 8080, listeners: [{ routes: [$routes] }] }]" |
        k create configmap traces --from-file=config.yaml=/dev/stdin --dry-run=client -o yaml | k apply -f - >/dev/null
    k apply -f "$here/gateway.yaml" >/dev/null
    k rollout restart deployment/traces >/dev/null
    k rollout status deployment/traces --timeout=180s >/dev/null
    forward_gateway ;;
cluster/start)
    k scale deployment/web --replicas=1 >/dev/null
    web_runs
    forward ;;
*) echo "no action $action for $LANGFUSE_WHERE" >&2; exit 1 ;;
esac
