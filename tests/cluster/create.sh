#!/usr/bin/env bash
# Makes the cluster at Linode, and fetches its kubeconfig. If it was interrupted, it goes on where it stopped.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
lock
need_kubectl
need_token

region=${REGION:-sg-sin-2} type=${NODE_TYPE:-g6-standard-4} count=${NODES:-2} minor=1.37
if [ -z "$(state .name)" ]; then
    [[ $count =~ ^[1-9]$ ]] || stop "NODES must be 1 to 9"
    get lke/versions
    [ "$status" = 200 ] || stop "Linode doesn't list its Kubernetes versions: $status $(why)"
    # Linode names a version by its minor, and installs the newest patch it has.
    jq -e --arg v $minor 'any(.data[]; .id == $v)' "$answer" >/dev/null ||
        stop "LKE doesn't offer Kubernetes $minor now, only: $(jq -r '[.data[].id] | join(", ")' "$answer"). Substrate ${SUBSTRATE#v} needs it. Nothing was made"
    # Without these, destroy.sh couldn't see what is left. Better to know now.
    for list in linode/instances volumes nodebalancers; do
        get_all $list || stop "the token can't read your $list: $status $(why). README.md lists what it needs. Nothing was made"
    done
    # The record may be lost, and the cluster not.
    find_clusters "$NAME_FORMAT" || stop "Linode doesn't list its clusters: $status $(why). Nothing was made"
    [ "$found" = 0 ] || stop "Linode has a cluster of these scripts that isn't recorded here: $names. It costs money. If it's yours, run destroy.sh with its name. Nothing was made"
    # The name says what it is and when it was made, in UTC. Its random end makes it ours alone: destroy.sh goes by it.
    name=throwaway-$(date -u +%Y%m%d-%H%M)-$(od -An -N3 -tx1 /dev/urandom | tr -d ' \n')
    remember '{name: $n, region: $r, type: $t, count: $c, version: $v}' --arg n "$name" --arg r "$region" --arg t "$type" --argjson c "$count" --arg v $minor
fi
name=$(state .name)
[[ $name =~ $NAME_FORMAT ]] || stop "$STATE isn't from these scripts"

if [ -z "$(state .id)" ]; then
    found=0
    if [ -z "$(state .asked)" ]; then
        say "Making $name in $(state .region): $(state .count) nodes $(state .type), Kubernetes $(state .version)"
        body=$(jq '{label: .name, region, k8s_version: .version, tags: ["loopstrata", "throwaway", .name],
            control_plane: {high_availability: false}, node_pools: [{type, count}]}' "$STATE")
        # Before the call, and on the disk: a cluster can't exist without a record. It's asked for once, and never again under this name.
        remember '.asked = $t' --arg t "$(date -u +%FT%TZ)"
        sync
        request POST lke/clusters "$body"
        case $status in
        200) if jq -e '[select((.id | type) == "number")] | select(length == 1)' "$answer" >"$WORK/found" 2>/dev/null; then found=1; fi ;;
        400 | 401 | 403 | 422)              # a clear no. Anything else may have made it
            reason=$(why)
            if [ -n "$reason" ]; then rm "$STATE"; stop "Linode refused it: $status $reason. Nothing was made"; fi
            ;;
        esac
    fi
    for ((i = 0; found == 0; i++)); do
        find_clusters "^$name\$" || found=0
        if [ "$found" != 0 ]; then break; fi
        [ "$i" -lt "${LOOPSTRATA_PATIENCE:-30}" ] ||
            stop "no clear answer from Linode, and $name isn't listed ($status). IT MAY STILL APPEAR, and then costs money. Run this again: it only looks. Or run destroy.sh"
        sleep "$WAIT"
    done
    [ "$found" = 1 ] || stop "Linode has several clusters with our name: $names. They all cost money. Delete all but one in Cloud Manager, then run this again"
    keep_found
fi
id=$(state .id)
say "Cluster $id, $name. It costs money from now on, until destroy.sh has run."

patience=${LOOPSTRATA_PATIENCE:-120}        # how many times to ask: with 10 seconds between, 20 minutes
for ((i = 0; ; i++)); do
    if fetch_kubeconfig "$id"; then break; fi
    case $status in 401 | 403 | 404) stop "no kubeconfig: $status $(why)" ;; esac
    [ "$i" -lt "$patience" ] || stop "still no kubeconfig ($status). Run this again, or destroy.sh"
    sleep "$WAIT"
done
say "Waiting for the nodes"
for ((i = 0; ; i++)); do
    ready=$(k get nodes -o json 2>/dev/null | jq '[.items[] | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | length') || ready=0
    if [ "${ready:-0}" -ge "$(state .count)" ]; then break; fi
    [ "$i" -lt "$patience" ] || stop "only ${ready:-0} of $(state .count) nodes are ready. Run this again, or destroy.sh"
    sleep "$WAIT"
done
# Their ids, while Linode still says whose they are. destroy.sh looks for them once more, so a failure here stops nothing.
if get_all linode/instances; then remember '.nodes = ((.nodes // []) + [$l[0][] | select(.lke_cluster_id == $s[0].id) | .id] | unique)' --slurpfile l "$all" --slurpfile s "$STATE"; fi
say "$ready nodes are ready. The kubeconfig is $KUBE: whoever has it owns the cluster."
