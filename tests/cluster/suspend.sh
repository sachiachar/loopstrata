#!/usr/bin/env bash
# Two questions about suspending a sandbox, for the controller's Holds and for a host that's taken away:
#   open   Does a suspend end the connections that a sandbox has open? And do they come back when it starts again?
#   old    A host leaves a sandbox's egress policy while it's suspended, and it starts again at once. How long can it still reach that host? The
#          controller waits 15 seconds before it starts such a sandbox.
# TRIES sets how often `old` is tried: 5. It needs Substrate and image.sh, as questions.sh does. Name the questions, or it asks both.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
lock
. "$HERE/actors.sh"
need go
AGENTS=$REPO/tests/two-customers/agent
at=line.broker-test.svc.cluster.local
one=suspend-$(printf %08x "$(date +%s)")

"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
started+=($!)
for i in {1..30}; do
    if curl -q -fs http://localhost:5001/v2/ >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer: $(cat "$WORK/forward")"
    sleep 1
done
mkdir -p "$WORK/root"
(cd "$AGENTS" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/root/program" .)
chmod 755 "$WORK/root/program"
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/root" -cf "$WORK/layer.tar" program
base=$("$DIR/bin/crane" append --platform linux/amd64 --base gcr.io/distroless/static-debian12:nonroot --new_layer "$WORK/layer.tar" --new_tag localhost:5001/suspend-agent:base 2>/dev/null)
agent=$("$DIR/bin/crane" mutate --entrypoint /program --tag localhost:5001/suspend-agent:1 "$base" 2>/dev/null)
[[ $agent =~ ^localhost:5001/suspend-agent@sha256:[0-9a-f]{64}$ ]] || stop "crane gave no digest: $agent"

setup >/dev/null
k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: line, namespace: broker-test, labels: { app: line } }
spec: { containers: [{ name: line, image: "$agent", args: [lines], readinessProbe: { tcpSocket: { port: 9000 }, periodSeconds: 1 } }] }
---
apiVersion: v1
kind: Service
metadata: { name: line, namespace: broker-test }
spec: { selector: { app: line }, ports: [{ port: 9000 }] }
YAML
k -n broker-test wait --for=condition=Ready pod/line --timeout=120s >/dev/null
"$KUBECTL" --kubeconfig "$KUBE" -n broker-test port-forward pod/line 9001:9000 >"$WORK/line" 2>&1 9>&- &
started+=($!)
ate create actor-template -f - >/dev/null <<YAML
metadata: { atespace: broker-test, name: $one }
workerSelector: { matchLabels: { workload: broker-test } }
containers:
  - name: agent
    image: $agent
    wakeupProbe: { httpGet: { path: /readyz, port: 8080 } }
resources: { limits: { cpuMillicores: 250, memoryBytes: 268435456 } }
$COLD
YAML
gone() {
    ate suspend actor "$one" -a broker-test --mode=sync >/dev/null 2>&1
    ate delete actor "$one" -a broker-test >/dev/null 2>&1
    ate delete actor-template "$one" -a broker-test >/dev/null 2>&1
    k -n broker-test delete pod/line service/line --ignore-not-found >/dev/null 2>&1
    finish
}
trap gone EXIT

policy() { # policy <yes|no>: the sandbox's policy, with the host or without it
    local rules='[{"http": {"hostnames": ["broker.broker-test.svc.cluster.local"]}}]'
    if [ "$1" = yes ]; then rules=$(jq -c --arg h $at '. + [{http: {hostnames: [$h], ports: {numbers: [9000]}}}]' <<<"$rules"); fi
    if ate get egress-policy "$one" -a broker-test -o json 2>/dev/null | jq --argjson r "$rules" 'select(.metadata.uid) | .rules = $r' >"$WORK/policy" && [ -s "$WORK/policy" ]; then
        ate update egress-policy "$one" -a broker-test -f "$WORK/policy" >/dev/null
    else jq -n --argjson r "$rules" '{rules: $r}' | ate create egress-policy "$one" -a broker-test -f - >/dev/null; fi
}
tell() { # tell <steps>: a message to the agent
    jq -nc --arg s "$1" '{message: {messageId: "1", role: "ROLE_USER", parts: [{text: $s}]}}' |
        curl -q -fsS --max-time 30 --retry 5 --retry-all-errors -H 'Content-Type: application/json' --data @- http://localhost:9002/message:send >/dev/null
}
now() { curl -q -fsS --max-time 10 http://localhost:9001/now; } # the clock of the Service that counts
count() { curl -q -fsS --max-time 10 http://localhost:9001/lines | jq -r --arg n "$1" '.[$n].Count // 0'; }
last() { curl -q -fsS --max-time 10 http://localhost:9001/lines | jq -r --arg n "$1" '.[$n].Last | capture("^(?<s>[^.Z]*)(?<f>[.][0-9]+)?") | (.s + "Z" | fromdateiso8601) + (.f // "0" | tonumber)'; }
minus() { jq -n --argjson a "$1" --argjson b "$2" '($a - $b) * 10 | round / 10'; }
arrives() { # arrives <name>...: waits until each does
    local n i
    for n in "$@"; do
        for i in {1..60}; do
            if [ "$(count "$n")" -gt 10 ]; then break; fi
            [ "$i" -lt 60 ] || stop "NO ANSWER: nothing of $n arrived"
            sleep 0.5
        done
    done
}
state_is() { [ "$(actor_state "$one")" = "$1" ] || stop "NO ANSWER: the sandbox is $(actor_state "$one"), and not $1"; }

ate create actor "$one" -a broker-test --template "$one" >/dev/null
policy yes
ate resume actor "$one" -a broker-test >/dev/null
reach "$one" 9002 8080
record suspend

open() {
    note "open: does a suspend end open connections?"
    tell "[{\"do\": \"line\", \"to\": \"http://$at:9000/open/$one\"}, {\"do\": \"poll\", \"to\": \"http://$at:9000/poll/$one\"}]"
    arrives "/open/$one" "/poll/$one"
    local asked done after
    asked=$(now)
    ate suspend actor "$one" -a broker-test --mode=sync >/dev/null
    done=$(now)
    sleep 15
    state_is ACTOR_STATE_SUSPENDED
    note "  The suspend took $(minus "$done" "$asked") s. The last byte on the open connection came $(minus "$(last "/open/$one")" "$asked") s after it was asked for, and the last new connection $(minus "$(last "/poll/$one")" "$asked") s"
    after=$(count "/open/$one")
    ate resume actor "$one" -a broker-test >/dev/null
    sleep 15
    note "  After it started again, with the same policy: the old connection sent $(($(count "/open/$one") - after)) more bytes in 15 s, and the last new connection came $(minus "$(now)" "$(last "/poll/$one")") s ago"
}
old() {
    note "old: the host leaves the policy while the sandbox is suspended, and it starts again at once"
    local try n changed up
    for try in $(seq "${TRIES:-5}"); do
        n=$one-$try
        policy yes
        resume "$one"
        tell "[{\"do\": \"poll\", \"to\": \"http://$at:9000/poll/$n\", \"for\": \"100ms\"}]"
        arrives "/poll/$n"
        ate suspend actor "$one" -a broker-test --mode=sync >/dev/null
        policy no
        changed=$(now)
        ate resume actor "$one" -a broker-test >/dev/null
        up=$(now)
        sleep 20
        state_is ACTOR_STATE_RUNNING
        if jq -en --argjson l "$(last "/poll/$n")" --argjson c "$changed" '$l < $c' >/dev/null; then note "  try $try: it ran again $(minus "$up" "$changed") s after the change, and reached the host no more"
        else note "  try $try: it ran again $(minus "$up" "$changed") s after the change, and reached the host until $(minus "$(last "/poll/$n")" "$changed") s after the change"; fi
    done
}
for q in ${*:-open old}; do
    case $q in open | old) "$q" ;; *) stop "suspend.sh [open] [old]" ;; esac
done
