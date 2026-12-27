#!/usr/bin/env bash
# The identity broker's four tests, on the cluster: docs/IDENTITY-BROKER.md, "Test first". tests/broker/README.md has them by hand.
#   broker-tests.sh [proof|streams|load|encryption|clean]...        without a name: proof, streams and load
export -n LINODE_TOKEN
. "$(dirname "$0")/actors.sh"
failed=0
BROKER_STOP=${BROKER_STOP:-crash}             # how `load` stops a replica: crash, or replace
[[ $BROKER_STOP =~ ^(crash|replace)$ ]] || stop "BROKER_STOP is crash or replace"
verdict() { # verdict <test> <checks>...: passed if each call in turn ended with PASSED and that many checks, and none with FAILED
    local test=$1 ran
    shift
    ran=$(sed -n 's/^PASSED: //p' "$result" | xargs)
    if ! grep -q '^FAILED' "$result" && [ "$ran" = "$*" ]; then note "RESULT $test: PASSED"; return; fi
    note "expected checks that pass: $*. Saw: ${ran:-none}"
    note "RESULT $test: FAILED"
    failed=1
}
broke_off() { printf '\nFAILED: the call broke off, or got an error\n'; }
ask() { curl -q -sN --fail-with-body --max-time 900 "$1" || broke_off; }

sandboxes() { # sandboxes <one> <two> <template> [policy]
    setup >/dev/null
    only "$1" "$2"
    make "$1" "$3" "${4:-}"
    make "$2" "$3" "${4:-}"
    resume "$1"
    resume "$2"
    for p in ${started[@]+"${started[@]}"}; do kill "$p" 2>/dev/null || true; wait "$p" 2>/dev/null || true; done
    started=()
    reach "$1" 8001
    reach "$2" 8002
}
ask_proof() { # ask_proof <one> <two>
    local one two old                       # first into variables: inside an argument, a failure would stop nothing
    one=$(seal "$1") && two=$(seal "$2") && old=$(seal "$1" -ttl -1m) || stop "no ids were made, so the proof can't be tested"
    ask "localhost:8001/proof?me=broker-test/$1&other=broker-test/$2&id=$one&otherid=$two&expired=$old" | tee -a "$result"
    ask "localhost:8002/proof?me=broker-test/$2&other=broker-test/$1&id=$two&otherid=$one" | tee -a "$result"
}

proof() {
    sandboxes one two agent
    record proof
    ask_proof one two
    verdict proof 10 9
}
streams() {
    sandboxes one two agent
    record streams
    local id
    id=$(seal one) || stop "no id was made"
    ask "localhost:8001/streams?id=$id&silence=4m" | tee -a "$result"
    note "Only the test's own upstream was behind the broker, and not the real gateways"
    verdict streams 4
}
load() {
    sandboxes one two agent
    record load
    local one two first second tried='' stopped=''
    one=$(seal one) && two=$(seal two) || stop "no ids were made"
    # Not through ask(): that would give the id of a shell, and curl would go on after it.
    curl -q -sN --fail-with-body --max-time 900 "localhost:8001/load?id=$one&streams=1000" >"$WORK/load-one" &
    first=$!
    curl -q -sN --fail-with-body --max-time 900 "localhost:8002/load?id=$two&streams=1000" >"$WORK/load-two" &
    second=$!
    started+=("$first" "$second")
    while kill -0 $first 2>/dev/null || kill -0 $second 2>/dev/null; do
        # Each watches for a minute. The replica has to stop while both do.
        if [ -z "$tried" ] && grep -qs '^Now stop' "$WORK/load-one" && grep -qs '^Now stop' "$WORK/load-two"; then
            tried=1                         # once only: after an error the replica can be gone all the same
            stopped=$(k -n broker-test get pods -l app=broker -o name | head -1) || stopped=
            case $stopped/$BROKER_STOP in
            /*) ;;
            */crash) k -n broker-test delete --force "$stopped" >/dev/null || stopped= ;;
            *) k -n broker-test delete --wait=false "$stopped" >/dev/null || stopped= ;;
            esac
        fi
        sleep 1
    done
    wait "$first" || broke_off >>"$WORK/load-one"
    wait "$second" || broke_off >>"$WORK/load-two"
    for s in one two; do note "sandbox $s:"; tee -a "$result" <"$WORK/load-$s"; done
    note "stopped ($BROKER_STOP): ${stopped:-NOTHING, so this run says nothing about losing a replica}"
    [ -n "$stopped" ] || note "FAILED: no replica was stopped"
    k -n broker-test rollout status deployment/broker --timeout=5m >/dev/null
    verdict load 5 5
}
encryption() {
    [ -n "${BROKER_NAME:-}" ] && [ -f "${BROKER_CERT:-}" ] && [ -f "${BROKER_CERT_KEY:-}" ] ||
        stop "set BROKER_NAME, BROKER_CERT and BROKER_CERT_KEY. README.md says how to get them"
    [[ $BROKER_NAME =~ ^[a-z0-9.-]+$ ]] || stop "BROKER_NAME isn't a host's name"
    setup >/dev/null
    k -n broker-test create secret tls broker-tls --cert="$BROKER_CERT" --key="$BROKER_CERT_KEY" --dry-run=client -o yaml | k apply -f - >/dev/null
    # The same broker once more, with the certificate. The first stays as it is.
    k -n broker-test get deployment broker -o json | jq '{apiVersion, kind, metadata: {name: "broker-tls", namespace: "broker-test"}, spec: {replicas: 2, selector: {matchLabels: {app: "broker-tls"}}, template: .spec.template}}
        | .spec.template.metadata.labels = {app: "broker-tls"}
        | .spec.template.spec.volumes += [{name: "tls", secret: {secretName: "broker-tls", defaultMode: 288}}]
        | .spec.template.spec.containers[0] |= (.args += ["-tls-cert=/run/tls/tls.crt", "-tls-key=/run/tls/tls.key"] | .readinessProbe.httpGet.scheme = "HTTPS" | .volumeMounts += [{name: "tls", mountPath: "/run/tls", readOnly: true}])' | k apply -f - >/dev/null
    k apply -f - >/dev/null <<Y
apiVersion: v1
kind: Service
metadata: { name: broker-tls, namespace: broker-test }
spec: { selector: { app: broker-tls }, ports: [{ port: 443, targetPort: 8080 }] }
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: broker-tls, namespace: broker-test }
spec:
  podSelector: { matchLabels: { app: broker-tls } }
  policyTypes: [Ingress]
  ingress:
    - from: [{ namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: ate-system } }, podSelector: { matchLabels: { app: atenet-egress } } }]
      ports: [{ port: 8080 }]
Y
    k -n broker-test rollout status deployment/broker-tls --timeout=5m
    local ip seen
    ip=$(k -n broker-test get service broker-tls -o jsonpath='{.spec.clusterIP}')
    seen=$(k -n broker-test run "lookup-$RANDOM" --rm -i --restart=Never --quiet --image=postgres:18-alpine --command -- getent hosts "$BROKER_NAME" | awk '{print $1}') || seen=
    [ "$seen" = "$ip" ] || stop "$BROKER_NAME has to lead to $ip inside the cluster, and leads to '$seen'. Make a DNS record of type A with that address, and run this again"
    # The first rule, to the broker, becomes https, with the public name only. The second, to the upstream, stays.
    awk -v n="$BROKER_NAME" '/^  - http:/ && !done { sub("http:", "https:"); done = 1 } { sub(/\["broker\.[^]]*\]/, "[\"" n "\"]"); print }' "$DEPLOY/egress.yaml" >"$WORK/egress-tls.yaml"
    only                                    # its warm snapshot needs a worker
    ate get actor-template agent-tls -a broker-test >/dev/null 2>&1 ||
        sed "s|IMAGE|$image|; s|name: agent }|name: agent-tls }|; s|http://broker.broker-test.svc|https://$BROKER_NAME|" "$DEPLOY/template.yaml" | ate create actor-template -f -
    golden agent-tls || true
    sandboxes one-tls two-tls agent-tls "$WORK/egress-tls.yaml"
    record encryption
    ask_proof one-tls two-tls
    local id
    id=$(seal one-tls) || stop "no id was made"
    ask "localhost:8001/streams?id=$id&silence=30s" | tee -a "$result"
    verdict encryption 10 9 4
}
clean() {
    local a
    for a in $(ate get actors -a broker-test -o json | jq -r '.. | objects | select(.status?.state?) | .metadata.name'); do drop "$a"; done
    for a in agent agent-cold agent-8080 agent-tls proxy-agent; do ate delete actor-template "$a" -a broker-test 2>/dev/null || true; done
    ate delete atespace broker-test
    k delete namespace broker-test broker-test-workers
    rm -f "$DIR/broker.key" "$DIR/broker.pub"
}

[ $# -gt 0 ] || set -- proof streams load
for t in "$@"; do case $t in proof | streams | load | encryption | clean) ;; *) stop "no test called $t" ;; esac; done
for t in "$@"; do $t; done
exit $failed
