# shellcheck shell=bash
# What broker-tests.sh and questions.sh share: the test broker in the cluster, its sandboxes, and the results.
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
need_cluster
DEPLOY=$REPO/tests/broker/deploy
image=$(state .image)
[ -n "$image" ] || stop "there's no image yet: run image.sh"
mkdir -p "$WORK/docker"
export DOCKER_CONFIG=$WORK/docker           # empty: your own registries' passwords stay out of this

ate() { "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" "$@"; }
broker_test() { "$DIR/bin/broker-test" "$@"; }
seal() { broker_test seal -public "$DIR/broker.pub" -sandbox "broker-test/$1" "${@:2}"; }
actor_state() { ate get actor "$1" -a broker-test -o json | jq -r .status.state; }

setup() { # the broker, the upstream, the workers and the first template. It can be run again
    local new=
    if [ ! -f "$DIR/broker.key" ] || [ ! -f "$DIR/broker.pub" ]; then     # half a pair is of no use
        rm -f "$DIR/broker.key" "$DIR/broker.pub"
        broker_test keys -private "$DIR/broker.key" -public "$DIR/broker.pub"
        new=1
    fi
    sed "s|IMAGE|$image|" "$DEPLOY/broker.yaml" | k apply -f - >/dev/null
    k -n broker-test create secret generic broker-key --from-file=broker.key="$DIR/broker.key" --dry-run=client -o yaml | k apply -f - >/dev/null
    [ -z "$new" ] || k -n broker-test rollout restart deployment/broker >/dev/null      # a broker reads its key only when it starts
    # The release's worker, with the digest that its tag has now. ate-setup pins its own images in the same way.
    local worker
    worker=$(state .worker)
    if [ -z "$worker" ]; then
        worker=ghcr.io/agent-substrate/substrate/ateworker-gvisor:v1.0.1
        worker=$worker@$("$DIR/bin/crane" digest "$worker")
        remember '.worker = $w' --arg w "$worker"
    fi
    sed "s|WORKER_IMAGE|$worker|" "$DEPLOY/workers.yaml" | k apply -f - >/dev/null
    k -n broker-test rollout status deployment/broker deployment/upstream --timeout=5m
    for _ in {1..60}; do
        if k -n broker-test-workers rollout status deployment/broker-test --timeout=5m 2>/dev/null; then break; fi
        sleep 2
    done
    ate get atespace broker-test >/dev/null 2>&1 || ate create atespace broker-test
    template agent ""
    golden agent || true                    # making the warm snapshot takes a worker too. warm() says if it failed
}
template() { # template <name> <what to add> [more for sed]
    ate get actor-template "$1" -a broker-test >/dev/null 2>&1 ||
        { sed "s|IMAGE|$image|; s|name: agent }|name: $1 }|; ${3:-}" "$DEPLOY/template.yaml"; printf '%s\n' "$2"; } | ate create actor-template -f -
}
COLD='snapshotConfig: { goldenSnapshotConfig: { mode: GOLDEN_SNAPSHOT_MODE_DISABLED } }'
golden() { # waits for a template's warm snapshot
    local t
    for _ in {1..60}; do
        t=$(ate get actor-template "$1" -a broker-test -o json)
        if [ -n "$(jq -r '.status.goldenSnapshotStatus.errorMessage // empty' <<<"$t")" ]; then return 1; fi
        if [ -n "$(jq -r '.status.goldenSnapshotStatus.goldenTag.name // empty' <<<"$t")" ]; then return 0; fi
        sleep 5
    done
    return 1
}

# Two workers, and a sandbox fills one. So what isn't in use is suspended.
only() { # only <name>...: suspends every other sandbox
    local a
    for a in $(ate get actors -a broker-test -o json | jq -r '.. | objects | select(.status?.state? == "ACTOR_STATE_RUNNING") | .metadata.name'); do
        case " $* " in *" $a "*) ;; *) ate suspend actor "$a" -a broker-test --mode=sync >/dev/null ;; esac
    done
}
make() { # make <name> <template> [policy]: a sandbox that hasn't started
    ate get actor "$1" -a broker-test >/dev/null 2>&1 || ate create actor "$1" -a broker-test --template "$2" >/dev/null
    # Without a policy, `get` says so in words and still ends with 0. So only a policy in its answer counts.
    ate get egress-policy "$1" -a broker-test -o json 2>/dev/null | jq -e '.rules | length > 0' >/dev/null 2>&1 || ate create egress-policy "$1" -a broker-test -f "${3:-$DEPLOY/egress.yaml}" >/dev/null
}
resume() { [ "$(actor_state "$1")" = ACTOR_STATE_RUNNING ] || ate resume actor "$1" -a broker-test >/dev/null; }
drop() { if [ "$(actor_state "$1" 2>/dev/null)" = ACTOR_STATE_RUNNING ]; then ate suspend actor "$1" -a broker-test >/dev/null; fi; ate delete actor "$1" -a broker-test >/dev/null; }
reach() { # reach <name> <port> [its port]: the sandbox answers on this computer's port. The proxy itself wakes nothing: a request does
    # Not through ate(): that would give the id of a shell, and the proxy would go on after it.
    "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" proxy actor "$1" "$2:${3:-80}" -a broker-test >"$WORK/proxy-$2" 2>&1 &
    started+=($!)
    for _ in {1..30}; do
        if grep -q Proxying "$WORK/proxy-$2"; then return; fi
        sleep 1
    done
    stop "no proxy to $1: $(cat "$WORK/proxy-$2")"
}

mkdir -p "$DIR/results"
record() { # record <name>: from here on, what the test says also goes to a file
    result=$DIR/results/$(date -u +%Y%m%dT%H%M%SZ)-$1.txt
    {
        say "$1, $(date -u +%FT%TZ)"
        say "Kubernetes $(k version -o json | jq -r .serverVersion.gitVersion), Substrate 1.0.1 (envoy), $(state .count) nodes $(state .type) in $(state .region)"
        k get nodes -o json | jq -r '.items[].status.nodeInfo | "node: " + .kernelVersion + ", " + .containerRuntimeVersion'
        say ""
    } | tee "$result"
}
note() { say "$*" | tee -a "$result"; }
