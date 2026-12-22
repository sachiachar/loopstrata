#!/usr/bin/env bash
# Starts and stops the Langfuse of run.sh, for the test. Only run.sh sets what this needs.
#   control.sh up <project-id>      start Langfuse with this project. Again with another id, Langfuse adds that project
#   control.sh stop | start         stop Langfuse's web part, or start it again. Its data stays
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
    k set env deployment/web "LANGFUSE_INIT_ORG_ID=$project" "LANGFUSE_INIT_PROJECT_ID=$project" >/dev/null
    k scale deployment/web --replicas=1 >/dev/null
    web_runs
    forward ;;
cluster/stop)
    unforward
    k scale deployment/web --replicas=0 >/dev/null
    k wait --for=delete pod --selector app=web --timeout=120s >/dev/null ;;
cluster/start)
    k scale deployment/web --replicas=1 >/dev/null
    web_runs
    forward ;;
*) echo "no action $action for $LANGFUSE_WHERE" >&2; exit 1 ;;
esac
