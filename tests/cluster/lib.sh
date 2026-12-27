# shellcheck shell=bash
# What the scripts here share: where things are kept, and the only calls to the Linode API. Each script reads it first.
set -euo pipefail
set +x                                      # a trace would print the token

# From here on no program that a script starts finds the token in its environment. Each script's first line did the same for `dirname`.
linode_token=${LINODE_TOKEN-}
export -n linode_token
unset LINODE_TOKEN

say() { printf '%s\n' "$*"; }
stop() { printf 'STOP  %s\n' "$*" >&2; exit 1; }
need() { for tool in "$@"; do command -v "$tool" >/dev/null || stop "$tool is needed, and isn't installed"; done; }
need curl jq

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
REPO=$(cd "$HERE/../.." && pwd -P)
umask 077
mkdir -p "${LOOPSTRATA_CLUSTER_DIR:=$HOME/.loopstrata-test-cluster}"
DIR=$(cd "$LOOPSTRATA_CLUSTER_DIR" && pwd -P)
case $DIR/ in "$REPO"/*) stop "LOOPSTRATA_CLUSTER_DIR is in the repository. What's kept there must never be committed" ;; esac
STATE=$DIR/state.json
KUBE=$DIR/kubeconfig
SUBSTRATE=v1.1.0                            # the version the scripts install and test. install.sh has its commit
GVISOR=20261130                             # the oldest gVisor release that may run a sandbox: docs/COMPATIBILITY.md says why
WORK=$(mktemp -d)
started=()                                  # what a script runs in the background
# shellcheck disable=SC2317,SC2329
finish() { for p in ${started[@]+"${started[@]}"}; do kill "$p" 2>/dev/null || true; done; rm -rf "$WORK"; }
trap finish EXIT
[ ! -f "$STATE" ] || jq -es 'length == 1 and (.[0] | type) == "object"' "$STATE" >/dev/null 2>&1 ||
    stop "$STATE can't be read. Rename it, then run destroy.sh: it looks for the cluster at Linode"

# One script at a time changes the state. The system lets go of the lock when the script ends, however it ends.
lock() {
    need perl
    exec 9>"$DIR/lock"
    perl -e 'use Fcntl ":flock"; open(my $f, ">&=", 9) or exit 1; exit !flock($f, LOCK_EX | LOCK_NB)' ||
        stop "another script is at work in $DIR. Wait until it has ended"
}

# The state: {name, region, type, count, version, asked, id, created, nodes, gone, volumes, nodebalancers, others, image, worker}. It holds no secret.
state() { if [ -f "$STATE" ]; then jq -r "$1 // empty" "$STATE"; fi; }
remember() { # remember <jq filter> [jq arguments]: changes the state, all or nothing
    local filter=$1
    shift
    if [ -f "$STATE" ]; then cp "$STATE" "$WORK/state"; else echo '{}' >"$WORK/state"; fi
    jq "$@" "$filter" "$WORK/state" >"$DIR/.state.new"
    mv "$DIR/.state.new" "$STATE"
}

# The token goes to Linode, or to a stand-in on this computer, and nowhere else.
API=${LINODE_API:-https://api.linode.com}
PROTOCOL="=https"
if [ "$API" != https://api.linode.com ]; then
    [[ $API =~ ^http://127\.0\.0\.1:[0-9]+$ ]] || stop "LINODE_API may only be a stand-in on 127.0.0.1"
    PROTOCOL="=http"
else
    case $DIR/ in /tmp/* | /var/tmp/* | /private/tmp/* | /private/var/tmp/* | /private/var/folders/*) stop "LOOPSTRATA_CLUSTER_DIR is a temporary folder. The record of what costs money must outlive a restart" ;; esac
fi
WAIT=${LOOPSTRATA_WAIT:-10}                 # seconds between two questions. The tests set it to 0

need_token() {
    [ -n "$linode_token" ] || stop "LINODE_TOKEN isn't set. README.md says how to make a token and set it"
    [[ $linode_token =~ ^[A-Za-z0-9_-]+$ ]] || stop "LINODE_TOKEN has characters that no token has"
}

# Sets $status, and $answer: a file with the body. -q leaves out ~/.curlrc, which could log the token.
answer=$WORK/answer
request() { # request <method> <path> [body]
    local with=()
    if [ $# -gt 2 ]; then with=(--header "Content-Type: application/json" --data "$3"); fi
    status=$(if [ -n "$linode_token" ]; then printf 'header = "Authorization: Bearer %s"\n' "$linode_token"; fi |
        curl -q --config - --silent --proto "$PROTOCOL" --max-time 60 --output "$answer" --write-out '%{http_code}' \
            --request "$1" ${with[@]+"${with[@]}"} "$API/v4/$2") || status=000
}
why() { jq -r '[.errors[]? | [.field, .reason] | map(select(. != null)) | join(": ")] | join("; ")' "$answer" 2>/dev/null || true; }

get() { # get <path>: asks again if Linode is busy. The caller looks at $status
    local i
    for i in 1 2 3 4 5; do
        request GET "$1"
        case $status in 000 | 429 | 5??) if [ "$i" -lt 5 ]; then sleep "$WAIT"; fi ;; *) return 0 ;; esac
    done
}
get_all() { # get_all <path>: every page of a list, as one list in the file $all. It fails if it can't be sure that it has them all
    local page=1 pages=1
    all=$WORK/all
    echo '[]' >"$all"
    while [ "$page" -le "$pages" ]; do
        get "$1?page=$page&page_size=500"
        [ "$status" = 200 ] || return 1
        status="200, but no list"           # what isn't a list must never pass for an empty one
        jq -es 'length == 1 and (.[0] | (.data | type) == "array" and (.results | type) == "number" and (.pages | type) == "number" and .pages >= 1)' "$answer" >/dev/null 2>&1 || return 1
        jq -s '.[0] + .[1].data' "$all" "$answer" >"$all.new" && mv "$all.new" "$all" || return 1
        pages=$(jq .pages "$answer") || return 1
        page=$((page + 1))
    done
    status="the list changed while it was read"
    jq -e --slurpfile last "$answer" '(map(.id) | unique | length) == $last[0].results' "$all" >/dev/null || return 1
    status=200
}

# The only place here that deletes anything at Linode. The token may delete clusters only: the rest goes from inside the cluster.
remove_cluster() { # remove_cluster <id>
    [[ $1 =~ ^[1-9][0-9]*$ ]] || stop "not an id: '$1'"
    request DELETE "lke/clusters/$1"
}

NAME_FORMAT='^throwaway-[0-9]{8}-[0-9]{4}-[0-9a-f]{6}$'
# The clusters whose label fits, and is also a tag: that's the mark of these scripts. Linode doesn't say that a label is unique.
find_clusters() { # find_clusters <pattern>: sets $found, how many, and $names. The file $WORK/found has them
    get_all lke/clusters || return 1
    jq --arg p "$1" '[.[] | select((.label | test($p)) and (.label as $l | (.tags // []) | index($l)))]' "$all" >"$WORK/found" || return 1
    found=$(jq length "$WORK/found") names=$(jq -r 'map("\(.label) (cluster \(.id))") | join(", ")' "$WORK/found")
}
keep_found() { remember '. += ($c[0][0] | {name: .label, id, created, region})' --slurpfile c "$WORK/found"; }

fetch_kubeconfig() { # fetch_kubeconfig <id>
    request GET "lke/clusters/$1/kubeconfig"
    [ "$status" = 200 ] && jq -er '.kubeconfig | strings | @base64d' "$answer" >"$KUBE.new" 2>/dev/null || return 1
    rm -f "$answer"
    mv "$KUBE.new" "$KUBE"                  # mode 600, from the umask
}

# Kubernetes supports a kubectl that is one minor version older or newer than the cluster, which is 1.37.
find_kubectl() { # sets $KUBECTL: yours, or the first on PATH that fits
    local path
    while read -r path; do
        case $("$path" version --client -o json 2>/dev/null | jq -r '.clientVersion | .major + "." + .minor' 2>/dev/null) in
        1.36* | 1.37* | 1.38*) KUBECTL=$path; return 0 ;;
        esac
    done < <(type -aP "${KUBECTL:-kubectl}")
    return 1
}
need_kubectl() { find_kubectl || stop "kubectl 1.36, 1.37 or 1.38 is needed, and ${KUBECTL:-none on PATH} isn't one. Install it, or set KUBECTL to its path"; }

k() { "$KUBECTL" --kubeconfig "$KUBE" "$@"; }
# ate_setup deploy <part> [flags]: Substrate's own installer, as install.sh uses it. A part can be deployed again with other flags.
# --kind is the only profile that keeps snapshots in the cluster: the other one needs Google's storage and account.
# It refuses to start unless `docker info` works. It uses Docker for nothing else here, so a stand-in answers that one question.
# CONTROLLER=1 is for driver.sh and two-customers: with the credential provider, and with the controller as an owner beside the installer's own account.
ate_setup() {
    local credentials='{"enabled":false}' owners=system:serviceaccount:ate-system:ate-client
    if [ -n "${CONTROLLER:-}" ]; then credentials='{"name":"k8s.io"}' owners=$owners,spiffe://cluster.local/ns/loopstrata-system/sa/controller; fi
    mkdir -p "$WORK/stand-in"
    printf '#!/bin/sh\n[ "$*" = info ]\n' >"$WORK/stand-in/docker"
    chmod 700 "$WORK/stand-in/docker"
    (cd "${SUBSTRATE_DIR:-$DIR/substrate-$SUBSTRATE}" && env -i HOME="$HOME" PATH="$WORK/stand-in:$PATH" TMPDIR="${TMPDIR:-/tmp}" ATE_API_AUTHZ_BOOTSTRAP_OWNERS="$owners" "$DIR/bin/ate-setup" "$@" \
        --kind --kubeconfig "$KUBE" --context "$(k config current-context)" --record-dir "$DIR/ate-setup" --no-report-defaults \
        --image-repo ghcr.io/agent-substrate/substrate --image-tag "$SUBSTRATE" --rollout-timeout 10m --credential-provider "$credentials")
}
ROUTER_CLIENT=spiffe://cluster.local/ns/ate-system/sa/atenet-client # the only one that Substrate's router lets in by default

# The gVisor releases that a new sandbox can start with, one a line. A version that's disabled isn't one. One without a release in its address is "unknown".
gvisor() {
    k get sandboxconfigs.ate.dev -o json | jq -r '[.items[].spec | select(.sandboxClass == "gvisor") | .versions[] | select(.state != "Disabled") | .assets[].gvisor.url
        | (capture("/release/(?<r>[0-9]+[.][0-9]+)/").r // "unknown")] | unique[]'
}
# Sets $worker: the release's worker, with the digest that its tag has now. ate-setup pins its own images in the same way.
# A worker of another release that the state remembers doesn't count.
find_worker() {
    worker=$(state .worker)
    if [[ $worker == *:$SUBSTRATE@* ]]; then return; fi
    worker=ghcr.io/agent-substrate/substrate/ateworker-gvisor:$SUBSTRATE
    worker=$worker@$("$DIR/bin/crane" digest "$worker")
    remember '.worker = $w' --arg w "$worker"
}
issuer() { k get --raw /.well-known/openid-configuration 2>/dev/null | jq -r '.issuer // "unknown"' 2>/dev/null || echo unknown; }
need_cluster() {
    need_kubectl
    [ -n "$(state .id)" ] && [ -f "$KUBE" ] || stop "there's no cluster yet: run up.sh"
}
