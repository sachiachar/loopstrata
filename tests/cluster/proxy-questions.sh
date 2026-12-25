#!/usr/bin/env bash
# The questions in docs/AGENT-PROXY.md, "To try first", that need Substrate. Each ends with an ANSWER, and neither answer is an error.
# If what it saw proves nothing, it ends with NO ANSWER, and the script fails. It changes the router's flags, and sets them back at its end.
#   proxy-questions.sh [identity|silence|once|dead|late|replaced|longer]...        without a name: all of them
export -n LINODE_TOKEN
. "$(dirname "$0")/actors.sh"
failed=0
WAITS=${WAITS:-1}                           # 0 only for the test of this script: then nothing waits
nap() { [ "$WAITS" = 0 ] || sleep "$1"; }
unanswered() { note "NO ANSWER  $*"; failed=1; }
OURS=spiffe://cluster.local/ns/loopstrata-proxy/sa/agent-proxy

through() { # through <who> <sandbox> [flags of `broker through`]: a line of JSON for each request
    local who=$1 one=$2
    shift 2
    k -n loopstrata-proxy exec "deployment/$who" -- /broker through -sandbox "broker-test/$one" "$@" 2>>"$WORK/errors"
}
ask() { through agent-proxy "$@"; }
arrived() { ask two -path "/arrived?id=$1" -limit 60s | jq -r '.body | fromjson | .arrived' 2>/dev/null || echo unknown; }  # how often a message got to an agent. Sandbox two asks, since one can be dead
short() { jq -r '"at \(.at * 10 | round / 10) s: " + (if .failed then "\(.failed) failed after \(.took * 10 | round / 10) s: \(.error)" else "\(.status) after \(.took * 10 | round / 10) s" end)'; }
worker() { ate get actor "$1" -a broker-test -o json | jq -r '.status.workerAssignment.workerPod // empty'; }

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
        make "$s" agent
        # Substrate leaves a crashed sandbox as it is. In Loopstrata, the controller sees to it.
        if [ "$(actor_state "$s")" = ACTOR_STATE_CRASHED ]; then ate revert actor "$s" -a broker-test >/dev/null; fi
        resume "$s"
    done
}

identity() {
    clients
    if router | grep -q "$OURS"; then flags "--ingress-allowed-spiffe-ids=spiffe://cluster.local/ns/ate-system/sa/atenet-client"; fi
    sandbox one
    record proxy-identity
    local not yes stranger
    not=$(ask one)
    note "      not on the router's list: $(short <<<"$not")"
    allow
    yes=$(ask one)
    note "      on the list: $(short <<<"$yes")"
    stranger=$(through stranger one)
    note "      another account of the same namespace: $(short <<<"$stranger")"
    if [ "$(jq .status <<<"$not")" = 200 ] || [ "$(jq .status <<<"$stranger")" = 200 ]; then
        note "ANSWER a pod certificate of another namespace: the router lets in accounts that aren't on its list"
    elif [ "$(jq .status <<<"$yes")" = 200 ]; then
        note "ANSWER a pod certificate of another namespace opens a tunnel: YES, if the router's list has its account, and only then"
    else
        note "ANSWER a pod certificate of another namespace opens a tunnel: NO"
    fi
}

message() { # message <sandbox> <id> <silence> <limit> [more]: one message, whose answer comes after the silence
    ask "$1" -method POST -path "/message?id=$2&silence=$3" -limit "$4" "${@:5}"
}
silences() { # silences: two messages at once, with 4 min 50 s and 6 min of silence. Sets $under and $over to their answers
    local id=$RANDOM$RANDOM
    message one "$id-a" 4m50s 8m >"$WORK/a" &
    message one "$id-b" 6m 8m >"$WORK/b" || true
    wait $! || true
    if [ ! -s "$WORK/a" ] || [ ! -s "$WORK/b" ]; then
        note "      kubectl said: $(grep -v 'still asking' "$WORK/errors" | tail -3)"
        unanswered "a long silence: the connection to the client itself broke off"
        return 1
    fi
    note "      4 min 50 s of silence: $(short <"$WORK/a")"
    note "      6 min of silence: $(short <"$WORK/b")"
    under=$([ "$(jq .status "$WORK/a")" = 200 ] && echo YES || echo NO) over=$([ "$(jq .status "$WORK/b")" = 200 ] && echo YES || echo NO)
}
silence() {
    allow
    sandbox one
    record proxy-silence
    local under over
    silences || return 0
    note "ANSWER with the default --route-timeout, a reply arrives after 4 min 50 s of silence: $under. After 6 min: $over"
}
longer() {
    allow
    flags --route-timeout=10m
    sandbox one
    record proxy-longer
    local under over
    silences || return 0
    note "ANSWER with --route-timeout=10m, a reply arrives after 4 min 50 s of silence: $under. After 6 min: $over"
}

kill_worker() { # kill_worker <sandbox>: its worker dies suddenly
    local pod
    pod=$(worker "$1")
    [ -n "$pod" ] || stop "Substrate doesn't say where $1 runs: $(ate get actor "$1" -a broker-test -o json | jq -c .status)"
    k -n broker-test-workers delete pod "$pod" --grace-period=0 --force >/dev/null 2>&1
}
once() {
    allow
    record proxy-once
    local how id got n most=0 seen=
    for how in plain retry; do
        sandbox one two
        id=$RANDOM$RANDOM seen=
        local more=()
        # What makes Envoy repeat a request, if it believes the caller to be internal.
        if [ $how = retry ]; then more=(-header "x-envoy-retry-on=5xx,reset,connect-failure,gateway-error,refused-stream" -header x-envoy-max-retries=3 -header X-Forwarded-For=10.0.0.1); fi
        message one "$id" 60s 5m ${more[@]+"${more[@]}"} >"$WORK/message" &
        got=$!
        for _ in {1..20}; do case $(arrived "$id") in 0 | unknown) sleep 1 ;; *) seen=1; break ;; esac; done
        [ -n "$seen" ] || stop "the message didn't arrive"
        kill_worker one
        # It starts again while the message may still be under way. That's when a repeated one could arrive.
        for _ in {1..30}; do if [ "$(actor_state one)" = ACTOR_STATE_CRASHED ]; then break; fi; sleep 1; done
        note "      $how: the worker died in the middle, and then the sandbox was $(actor_state one)"
        k -n broker-test-workers rollout status deployment/broker-test --timeout=3m >/dev/null
        sandbox one two
        wait $got || true
        nap 30
        n=$(arrived "$id")
        note "      $how: the answer: $(short <"$WORK/message"). The message arrived $n time(s)"
        [[ $n =~ ^[0-9]+$ ]] || { unanswered "a message whose worker dies: nobody knows how often it arrived"; return; }
        if [ "$n" -gt "$most" ]; then most=$n; fi
    done
    note "ANSWER a message is delivered at most once when its worker dies in the middle: $([ "$most" = 1 ] && echo YES || echo "NO, $most times")"
}

dead() {
    allow
    sandbox one
    record proxy-dead
    local how dies a b at slowest without
    note "      what it costs to ask first, in ms (half within, and the slowest of 100):"
    ask one -every 10ms -for 3s -keep >"$WORK/kept"
    ask one -every 10ms -for 3s >"$WORK/new"
    for how in kept new; do
        note "      in $how tunnel(s): $(jq -s 'map(select(.status == 200) | .took * 1000) | sort | "\(length) answers, \(.[length / 2 | floor] * 100 | round / 100), \(.[length * 0.99 | floor] * 100 | round / 100) for 99 of 100, \(.[-1] * 100 | round / 100)"' -r "$WORK/$how")"
    done
    slowest=0
    for dies in worker worker worker agent; do
        sandbox one
        ask one -every 200ms -for 40s -keep -limit 1s >"$WORK/kept" &
        a=$!
        ask one -every 200ms -for 40s -limit 1s >"$WORK/new" &
        b=$!
        nap 10
        if [ $dies = worker ]; then kill_worker one; else ask one -method POST -path /exit >/dev/null; fi
        at=
        for _ in {1..100}; do                # the client can be slow to start, and its last line can be half written
            if at=$(jq -s -e '.[-1].at | round' "$WORK/new" 2>/dev/null); then break; fi
            sleep 0.1
        done
        [ -n "$at" ] || stop "the client that asks a sandbox until it dies gave no answer"
        wait $a $b || true
        note "      the $dies died at about $at s, by the second client's clock. Then the sandbox is $(actor_state one)"
        for how in kept new; do
            note "      in $how tunnel(s), each change:"
            jq -s -c 'reduce .[] as $r ([]; if length > 0 and (.[-1] | [.status, .failed]) == ($r | [.status, .failed]) then . else . + [$r] end) | .[]' "$WORK/$how" | short | sed 's/^/        /' | tee -a "$result"
        done
        # From the first request that failed to the end of the last one that got no answer at all.
        without=$(jq -s '(map(select(.status != 200)) | .[0].at) as $f | (map(select(.at >= $f and .failed == "request")) | (.[-1] // {at: $f, took: 0}) | .at + .took - $f) * 10 | round / 10' "$WORK/new")
        note "      no answer at all for $without s, and then an error"
        slowest=$(printf '%s\n' "$slowest" "$without" | sort -n | tail -1)
        ate revert actor one -a broker-test >/dev/null      # an agent that ended by itself leaves its sandbox RUNNING
        k -n broker-test-workers rollout status deployment/broker-test --timeout=3m >/dev/null
    done
    note "ANSWER /healthz fails after a sandbox dies: at once, or without an answer for up to $slowest s before the router says 503"
}
changes() { # changes <actor>: when Substrate itself says that its state changed
    k -n ate-system logs -l app=ate-api-server -c ate-api-server --tail=-1 |
        jq -rR --arg n "$1" 'fromjson? | select(.msg == "Actor state changed" and ."ate.actor.name" == $n) | "      " + .time + " " + (."ate.actor.operation.name" | tostring) + " " + (."ate.actor.state" | tostring)' | sort
}

replaced() {
    allow
    record proxy-replaced
    local how id s
    for how in default longer; do
        if [ $how = longer ]; then
            router | jq '.spec.template.spec.terminationGracePeriodSeconds = 420 | .spec.replicas = 2' >"$WORK/router"
            k replace -f "$WORK/router" >/dev/null
            flags --drain-timeout=360s
        fi
        sandbox one
        id=$RANDOM$RANDOM
        for s in 20 60 180; do message one "$id-$s" "${s}s" 5m >"$WORK/replaced-$s" & done
        nap 5
        k -n ate-system rollout restart deployment/atenet-router >/dev/null
        note "      $how --drain-timeout, all routers replaced after 5 s:"
        wait
        for s in 20 60 180; do note "      an answer after $s s: $(short <"$WORK/replaced-$s")"; done
        settled
    done
    note "ANSWER a request of 3 minutes survives the router's replacement, with a longer --drain-timeout: $([ "$(jq .status "$WORK/replaced-180")" = 200 ] && echo YES || echo NO)"
}

# To stop a program on a node for a while, as a node without time does. A program can't be stopped from inside its own container.
freezers() {
    local node
    api=()
    while read -r name uid node; do
        api+=("$name $uid $node")
        k apply -f - >/dev/null <<Y
apiVersion: v1
kind: Pod
metadata: { name: "freezer-$node", namespace: broker-test, labels: { app: freezer } }
spec:
  nodeName: $node
  hostPID: true
  terminationGracePeriodSeconds: 0
  tolerations: [{ operator: Exists }]
  containers: [{ name: freezer, image: "busybox:1.37", command: [sleep, "3600"], securityContext: { privileged: true } }]
Y
    done < <(k -n ate-system get pods -l app=ate-api-server -o json | jq -r '.items[] | "\(.metadata.name) \(.metadata.uid) \(.spec.nodeName)"')
    k -n broker-test wait --for=condition=Ready pod -l app=freezer --timeout=2m >/dev/null
}
signal() { # signal <STOP|CONT> <"name uid node">
    local name uid node
    read -r name uid node <<<"$2"
    # shellcheck disable=SC2016
    k -n broker-test exec "freezer-$node" -- sh -c 'n=0; for p in /proc/[0-9]*; do
        if grep -qE "$2|$3" $p/cgroup 2>/dev/null && [ "$(cat $p/comm)" = ateapi ]; then kill -"$1" "${p#/proc/}" && n=1; fi; done; [ $n = 1 ]' sh "$1" "$uid" "${uid//-/_}" ||
        stop "no program of $name got the signal $1"
}
ready() { k -n ate-system get pod "$1" -o json | jq -r '.status.conditions[] | select(.type == "Ready") | .status'; }
late() {
    allow
    record proxy-late
    local try hung first second closed woke='' api
    for try in 1 2 3 4 5 6; do
        k -n ate-system rollout status deployment/ate-api-server --timeout=5m >/dev/null
        sandbox one
        freezers
        [ ${#api[@]} = 2 ] || stop "two of ateapi are needed, and there are ${#api[@]}"
        if [ $((try % 2)) = 1 ]; then first=${api[0]} second=${api[1]}; else first=${api[1]} second=${api[0]}; fi
        signal STOP "$first"
        signal STOP "$second"
        hung=$(ask one -limit 2s)
        closed=$SECONDS
        signal CONT "$second"
        if [ "$(jq .status <<<"$hung")" = 200 ]; then signal CONT "$first"; note "      try $try: /healthz was answered while ateapi stood still"; continue; fi
        for _ in {1..20}; do if [ "$(ready "${first%% *}")" = False ] && [ "$(ready "${second%% *}")" = True ]; then break; fi; sleep 1; done
        ate suspend actor one -a broker-test --mode=sync >/dev/null
        [ "$(actor_state one)" = ACTOR_STATE_SUSPENDED ] || stop "it didn't go to sleep"
        while [ "$WAITS" != 0 ] && [ $((SECONDS - closed)) -lt 18 ]; do sleep 1; done
        [ "$(actor_state one)" = ACTOR_STATE_SUSPENDED ] || { signal CONT "$first"; woke=$((SECONDS - closed)); note "      try $try: it woke before that ateapi went on"; break; }
        signal CONT "$first"
        for _ in {1..10}; do
            if [ "$(actor_state one)" != ACTOR_STATE_SUSPENDED ]; then woke=$((SECONDS - closed)); break; fi
            nap 1
        done
        note "      try $try: /healthz closed after 2 s ($(jq -r .failed <<<"$hung")). Suspended. One ateapi went on after 18 s: $([ -n "$woke" ] && echo "the sandbox woke, $woke s after the close" || echo "it stayed asleep")"
        if [ -n "$woke" ]; then break; fi
    done
    changes one | tail -6 | tee -a "$result"
    k -n broker-test delete pod -l app=freezer --wait=false >/dev/null
    if [ -n "$woke" ]; then note "ANSWER the router can wake a sandbox that was just suspended: YES, $woke s after the request was closed"
    else note "ANSWER the router can wake a sandbox that was just suspended: not seen in $try tries"; fi
}

[ $# -gt 0 ] || set -- identity once dead late replaced silence longer
for q in "$@"; do case $q in identity | silence | once | dead | late | replaced | longer) ;; *) stop "no question called $q" ;; esac; done
for q in "$@"; do $q; done
exit $failed
