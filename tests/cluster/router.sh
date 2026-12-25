# shellcheck shell=bash
# What proxy-questions.sh and sandboxes.sh share: a pod that plays agent-proxy, a router that lets it in, and sandboxes that die. Read actors.sh first.
OURS=spiffe://cluster.local/ns/loopstrata-proxy/sa/agent-proxy

through() { # through <who> <sandbox> [flags of `broker through`]: a line of JSON for each request
    local who=$1 one=$2
    shift 2
    k -n loopstrata-proxy exec "deployment/$who" -- /broker through -sandbox "broker-test/$one" "$@" 2>>"$WORK/errors"
}
worker() { ate get actor "$1" -a broker-test -o json | jq -r '.status.workerAssignment.workerPod // empty'; }
kill_worker() { # kill_worker <sandbox>: its worker dies suddenly
    local pod
    pod=$(worker "$1")
    [ -n "$pod" ] || stop "Substrate doesn't say where $1 runs: $(ate get actor "$1" -a broker-test -o json | jq -c .status)"
    k -n broker-test-workers delete pod "$pod" --grace-period=0 --force >/dev/null 2>&1
}

# The router's flags. They're set back when the script ends, however it ends.
router() { k -n ate-system get deployment atenet-router -o json | jq 'del(.metadata.resourceVersion)'; }  # without the version, the cluster's own changes of its status don't stop ours
flags() { # flags <flag=value>...: replaces or adds each, and waits until only the new router serves
    router | jq 'reduce $new[] as $f (.; ($f | split("=")[0] + "=") as $n |
        .spec.template.spec.containers |= map(if .name == "atenet-router" then .args = [.args[] | select(startswith($n) | not)] + [$f] else . end))' --argjson new "$(printf '%s\n' "$@" | jq -R . | jq -s .)" >"$WORK/router"
    k replace -f "$WORK/router" >/dev/null
    settled
}
settled() {
    k -n ate-system rollout status deployment/atenet-router --timeout=10m >/dev/null
    for _ in {1..120}; do                   # the old one still drains after the rollout
        if [ "$(k -n ate-system get pods -l app=atenet-router -o name | wc -l | tr -d ' ')" = "$(router | jq .spec.replicas)" ]; then return; fi
        sleep 5
    done
    stop "an old router doesn't go"
}
before=
back() {
    if [ -n "$before" ]; then
        router | jq --slurpfile b "$before" '.spec.template.spec = $b[0].spec.template.spec | .spec.replicas = $b[0].spec.replicas' >"$WORK/router"
        k replace -f "$WORK/router" >/dev/null || say "The router's flags are NOT set back"
    fi
    finish
}
clients() { # the pods that play agent-proxy, and a router that lets the right one in
    setup >/dev/null
    sed "s|IMAGE|$image|" "$DEPLOY/proxy.yaml" | k apply -f - >/dev/null
    k -n loopstrata-proxy rollout status deployment/agent-proxy deployment/stranger --timeout=5m >/dev/null
    if [ -z "$before" ]; then
        router >"$WORK/before"
        before=$WORK/before
        trap back EXIT
    fi
}
allow() {
    clients
    router | grep -q "$OURS" || flags "--ingress-allowed-spiffe-ids=spiffe://cluster.local/ns/ate-system/sa/atenet-client,$OURS"
}
sandbox() { # sandbox <name>...: these run, and no other
    only "$@"
    local s
    for s in "$@"; do
        make "$s" "${SANDBOX_TEMPLATE:-agent}"
        # Substrate leaves a crashed sandbox as it is. In Loopstrata, the controller sees to it.
        if [ "$(actor_state "$s")" = ACTOR_STATE_CRASHED ]; then ate revert actor "$s" -a broker-test >/dev/null; fi
        resume "$s"
    done
}
