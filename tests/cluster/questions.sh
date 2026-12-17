#!/usr/bin/env bash
# The questions in docs/CONTROLLER.md, "To try first", that need only Substrate. Each ends with an ANSWER, and neither answer is an error.
# If what it saw proves nothing, it ends with NO ANSWER, and the script fails.
#   questions.sh [cold|warm|healthz|policy|usage|port]...           without a name: all of them
export -n LINODE_TOKEN
. "$(dirname "$0")/actors.sh"
RUNS=${RUNS:-5}
failed=0
unanswered() { note "NO ANSWER  $*"; failed=1; }
complete() { grep -qE '^(PASSED|FAILED): ' "$1"; }  # the agent's own last line: without it the connection broke, and what's missing means nothing
asked() { curl -q -s -o /dev/null -w '%{http_code}' --max-time 60 "localhost:$1/healthz" || true; }  # the HTTP status that /healthz gives, 000 without a reply

timed() { local TIMEFORMAT=%R; { time "$@" >/dev/null 2>>"$WORK/errors"; } 2>&1; }
changes() { # changes <actor>: when Substrate itself says that its state changed
    k -n ate-system logs -l app=ate-api-server -c ate-api-server --tail=-1 |
        jq -rR --arg n "$1" 'fromjson? | select(.msg == "Actor state changed" and ."ate.actor.name" == $n) | "      " + .time + " " + (."ate.actor.operation.name" | tostring) + " " + (."ate.actor.state" | tostring)' | sort
}
start_times() { # start_times <template>: starts new sandboxes, one after the other. Sets $times
    local i t
    times=()
    for ((i = 1; i <= RUNS; i++)); do
        make "time-$i" "$1"
        t=$(timed ate resume actor "time-$i" -a broker-test) || stop "time-$i didn't start: $(cat "$WORK/errors")"
        times+=("$t")
        note "      start $i: $t s, on $(ate get actor "time-$i" -a broker-test -o json | jq -r '.status.assignedNode // "a node that Substrate does not name"')"
        changes "time-$i" | tee -a "$result"
        drop "time-$i"
    done
    note "      of which the command itself takes $(timed ate get atespaces) s"
}
middle() { printf '%s\n' "$@" | sort -n | awk '{ v[NR] = $1 } END { print v[int((NR + 1) / 2)] }'; }

cold() {
    setup >/dev/null
    template agent-cold "$COLD"
    only
    record cold
    start_times agent-cold
    note "ANSWER cold start: half within $(middle "${times[@]}") s. The first on each node also fetches the image and gVisor"
}

warm() {
    setup >/dev/null
    only
    record warm
    if ! golden agent; then
        ate get actor-template agent -a broker-test -o json | jq .status | tee -a "$result"
        note "ANSWER warm start without a network: NO, Substrate made no warm snapshot"
        return
    fi
    start_times agent
    # It must also work: the copy has its own name and not the original's, and reaches the broker, which the original couldn't.
    make warm-1 agent
    resume warm-1
    reach warm-1 8003
    local id
    id=$(seal warm-1) || stop "no id was made"
    curl -q -sN --max-time 120 "localhost:8003/proof?me=broker-test/warm-1&other=broker-test/one&id=$id" >"$WORK/warm" || true
    tee -a "$result" <"$WORK/warm"
    if grep -q '^PASSED: 8$' "$WORK/warm"; then
        note "ANSWER warm start without a network: YES, half within $(middle "${times[@]}") s, and the network works after it"
    elif grep -q '^FAILED: ' "$WORK/warm"; then
        note "ANSWER warm start without a network: NO, it starts, but then doesn't work"
    else
        unanswered "warm start without a network: it starts, but the connection to it broke off, or not all 8 checks ran"
    fi
    drop warm-1
    note "The test agent opens no connection before it's ready. An agent that does needs its own try"
}

healthz() {
    setup >/dev/null
    only one
    make one agent
    resume one
    reach one 8004
    record healthz
    local code after
    code=$(asked 8004)
    note "      awake: /healthz gives $code, $(actor_state one)"
    if [ "$code" != 200 ]; then unanswered "/healthz on a suspended sandbox: it doesn't even reach one that is awake"; return; fi
    ate suspend actor one -a broker-test --mode=sync >/dev/null
    note "      suspended: $(actor_state one)"
    [ "$(actor_state one)" = ACTOR_STATE_SUSPENDED ] || stop "it didn't go to sleep"
    code=$(asked 8004)
    sleep 2
    after=$(actor_state one)
    note "      after one /healthz, which gave $code: $after"
    changes one | tail -4 | tee -a "$result"
    if [ "$after" != ACTOR_STATE_SUSPENDED ]; then
        note "ANSWER /healthz leaves a suspended sandbox asleep: NO, it wakes it (HTTP $code)"
    elif [ "$code" = 000 ]; then
        unanswered "/healthz on a suspended sandbox: the call got no reply, so perhaps nothing was asked"
    else
        note "ANSWER /healthz leaves a suspended sandbox asleep: YES (HTTP $code)"
    fi
}

policy() {
    setup >/dev/null
    only one
    make one agent
    resume one
    reach one 8005
    record policy
    local id
    id=$(seal one) || stop "no id was made"
    # Two streams that are silent for 90 seconds and then end. First with nothing changed: if they're cut then too, it isn't the policy.
    curl -q -sN --max-time 200 "localhost:8005/streams?id=$id&silence=90s" >"$WORK/control" || true
    note "      without a change of policy:"
    tee -a "$result" <"$WORK/control"
    if ! grep -q '^PASSED: 4$' "$WORK/control"; then unanswered "a new egress policy and open connections: the streams don't last without a change either"; return; fi
    # Once more. Meanwhile the policy loses the host they go to.
    note "      with the host removed:"
    curl -q -sN --max-time 200 "localhost:8005/streams?id=$id&silence=90s" >"$WORK/streams" &
    local open=$! i refused='' during='' cut ended since
    for i in {1..30}; do
        if [ "$(grep -c 'PASS.*first event' "$WORK/streams")" = 2 ]; then break; fi
        [ "$i" -lt 30 ] || stop "the streams didn't open: $(cat "$WORK/streams")"
        sleep 1
    done
    ate get egress-policy one -a broker-test -o json >"$WORK/policy"
    jq '.rules |= map(select((.http.hostnames // []) | index("broker.broker-test.svc") | not))' "$WORK/policy" >"$WORK/less"
    [ "$(jq '.rules | length' "$WORK/less")" = 1 ] || stop "the policy isn't as expected: $(cat "$WORK/policy")"
    ate update egress-policy one -a broker-test -f "$WORK/less" >/dev/null
    since=$SECONDS
    for ((i = 1; i <= ${POLICY_TRIES:-60}; i++)); do
        # Only the agent's own word counts. A call that gets no reply says nothing about the policy.
        curl -q -s --max-time 20 "localhost:8005/proof?me=broker-test/one&other=broker-test/two" >"$WORK/new" || true
        if grep -q '^FAIL  the placeholder' "$WORK/new"; then
            refused=$i
            if kill -0 $open 2>/dev/null; then during=1; fi
            break
        fi
        sleep 1
    done
    if [ -n "$refused" ]; then
        note "      new calls to the removed host stopped after $refused tries, within $((SECONDS - since + 1)) s of the change"
        note "      the agent's word for it: $(grep '^FAIL  the placeholder' "$WORK/new")"          # shows if it was the lookup of the name or the gateway
    else note "      new calls to the removed host did NOT stop in $((i - 1)) tries, one a second"; fi
    wait $open || true
    tee -a "$result" <"$WORK/streams"
    # Back as it was, with the newest version's number.
    ate get egress-policy one -a broker-test -o json | jq --slurpfile p "$WORK/policy" '.rules = $p[0].rules' >"$WORK/more"
    ate update egress-policy one -a broker-test -f "$WORK/more" >/dev/null
    cut=$(grep -c '^FAIL.*last event' "$WORK/streams") || true
    ended=$(grep -c '^PASS.*last event' "$WORK/streams") || true
    if ! complete "$WORK/streams" || [ $((cut + ended)) != 2 ]; then
        unanswered "a new egress policy and open connections: the connection to the sandbox broke off, so nobody saw how the streams ended"
    elif [ -z "$refused" ]; then
        unanswered "a new egress policy and open connections: the policy wasn't seen to work, not even on new calls"
    elif [ "$ended" != 0 ] && [ -z "$during" ]; then
        unanswered "a new egress policy and open connections: the streams had ended before the policy was seen to work"
    else
        case $cut in
        0) note "ANSWER a new egress policy closes open connections: NO, both streams ended as if nothing had changed" ;;
        2) note "ANSWER a new egress policy closes open connections: YES, both were cut" ;;
        *) note "ANSWER a new egress policy closes open connections: SOME, one of two was cut" ;;
        esac
    fi
}

usage() {
    setup >/dev/null
    only
    make one agent
    record usage
    # The collector prints so much that Kubernetes soon cuts its log. So listen from now on, and don't look back later.
    k -n otel-system logs deployment/opentelemetry-collector --since=1s -f >"$WORK/collector" &
    started+=($!)
    resume one
    note "      waiting 150 s: the workers measure once a minute"
    sleep "${USAGE_WAIT:-150}"
    k -n broker-test-workers logs -l ate.dev/worker-pool=broker-test --tail=-1 |
        jq -cR 'fromjson? | select(.msg == "Actor usage sampled" and ."ate.actor.name" == "one")' >"$WORK/written"
    # The collector prints each record it gets, over several lines.
    arrived usage_sampled <"$WORK/collector" >"$WORK/arrived"
    arrived state_changed <"$WORK/collector" >"$WORK/arrived-states"
    tail -1 "$WORK/written" | tee -a "$result"
    note "      about this sandbox: $(wc -l <"$WORK/written" | tr -d ' ') usage records written, $(cat "$WORK/arrived") arrived at the collector, with $(cat "$WORK/arrived-states") changes of state"
    # The changes of state go the same way, and some must be there. If not, the collector or the counting is at fault.
    if [ ! -s "$WORK/written" ]; then
        unanswered "Substrate's usage records: the worker wrote none, so none could arrive"
    elif [ "$(cat "$WORK/arrived-states")" = 0 ]; then
        unanswered "Substrate's usage records: not even the changes of state arrived"
    elif [ "$(cat "$WORK/arrived")" -ge 2 ]; then note "ANSWER Substrate's usage records arrive: YES"; else note "ANSWER Substrate's usage records arrive: NO"; fi
}
arrived() { # arrived <event>: how many records of that event name the sandbox "one"
    awk -v e="$1" '/LogRecord #/ { if (event && actor) n++; event = actor = 0 } /EventName/ && index($0, e) { event = 1 } /ate\.actor\.name/ && /\(one\)/ { actor = 1 } END { if (event && actor) n++; print n + 0 }'
}

port() {
    setup >/dev/null
    only
    template agent-8080 "" "s|args: \[agent\]|args: [agent, -listen, ':8080']|; s|port: 80 }|port: 8080 }|"
    golden agent-8080 || true
    make on-8080 agent-8080
    resume on-8080
    reach on-8080 8006 8080
    reach on-8080 8007 80
    record port
    local right wrong code after
    right=$(asked 8006)
    wrong=$(asked 8007)
    note "      the agent listens on 8080 only. Port 8080 gives $right, and port 80 gives $wrong"
    if [ "$right" = 000 ] || [ "$wrong" = 200 ]; then
        unanswered "an agent on another port than 80: port 8080 gave no reply, or port 80 answers too"
    elif [ "$right" != 200 ]; then
        note "ANSWER an agent can listen on another port than 80: NO (HTTP $right)"
    else
        ate suspend actor on-8080 -a broker-test --mode=sync >/dev/null
        [ "$(actor_state on-8080)" = ACTOR_STATE_SUSPENDED ] || stop "it didn't go to sleep"
        code=$(asked 8006)
        after=$(actor_state on-8080)
        note "      suspended, port 8080 gives $code, and then it's $after"
        note "ANSWER an agent can listen on another port than 80: YES, and a request there $([ "$after" = ACTOR_STATE_SUSPENDED ] && echo "doesn't wake" || echo wakes) a suspended sandbox"
    fi
    drop on-8080
    note "The client was Substrate's own. A pod certificate of another namespace needs its own try"
}

[ $# -gt 0 ] || set -- cold warm healthz policy usage port
for q in "$@"; do case $q in cold | warm | healthz | policy | usage | port) ;; *) stop "no question called $q" ;; esac; done
for q in "$@"; do $q; done
exit $failed
