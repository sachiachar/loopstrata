#!/usr/bin/env bash
# Deletes the cluster that create.sh made. Its volumes and NodeBalancers go first, from inside it: the token may only read them.
# If something can't be proved or is left, it says so, fails and keeps the record: run it again.
#   destroy.sh [--anyway] [--not-ours=<id>]... [name]
#     name        a cluster of these scripts whose record is lost
#     --anyway    go on where it would stop, after you looked in Cloud Manager: the volumes don't go, or Linode doesn't have the cluster
#     --not-ours  a volume that only looks like ours. You looked, and it isn't
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
anyway='' asked='' seen='' others=()
for a in "$@"; do case $a in
    --anyway) anyway=1 ;;
    --not-ours=*) [[ $a =~ ^--not-ours=[1-9][0-9]*$ ]] || stop "--not-ours needs a volume's id, such as --not-ours=123"; others+=("${a#*=}") ;;
    -*) stop "no option called $a" ;; *) asked=$a ;;
esac; done
lock
need_token
patience=${LOOPSTRATA_PATIENCE:-60}

name=$(state .name)
if [ -z "$name" ]; then
    find_clusters "$NAME_FORMAT" || stop "Linode doesn't list your clusters: $status $(why). Nothing was deleted"
    [ -n "$asked" ] || stop "no cluster is recorded in $DIR. Nothing was deleted. Linode has of these scripts: ${names:-none}. To delete one that is yours, run destroy.sh with its name"
    [[ $asked =~ $NAME_FORMAT ]] || stop "'$asked' isn't a name from these scripts. Nothing was deleted"
    find_clusters "^$asked\$" && [ "$found" = 1 ] || stop "Linode doesn't list exactly one cluster $asked: $status. Nothing was deleted"
    keep_found
    name=$asked
fi
[[ $name =~ $NAME_FORMAT ]] || stop "$STATE isn't from these scripts: '$name'. Nothing was deleted"
[ -z "$asked" ] || [ "$asked" = "$name" ] || stop "the recorded cluster is $name, and not $asked. Nothing was deleted"

finished() { # the record is kept under another name. It can help if a doubt comes up later
    mv "$STATE" "$DIR/$name.gone.json"
    rm -f "$KUBE" "$KUBE.new" "$DIR/broker.key" "$DIR/broker.pub"
    say "$1 Now revoke the token. The test results are still in $DIR/results."
    exit 0
}

if [ -z "$(state .id)" ]; then
    if [ -z "$(state .asked)" ]; then finished "Linode was never asked for $name."; fi
    for ((i = 0; ; i++)); do                # it can be listed later than it was made
        find_clusters "^$name\$" || stop "Linode doesn't list your clusters: $status $(why). Nothing was deleted"
        if [ "$found" != 0 ] || [ "$i" -ge "$patience" ]; then break; fi
        sleep "$WAIT"
    done
    if [ "$found" = 0 ]; then
        [ -n "$anyway" ] || stop "Linode was asked for $name at $(state .asked), gave no clear answer, and doesn't list it. IT MAY STILL APPEAR, and then costs money. Run this again in an hour. If Cloud Manager doesn't show it then, run destroy.sh --anyway"
        # The hour is a guess, but a minute is surely too short: create.sh would make a second cluster, and the first could still come.
        minutes=$(jq 'now - (.asked | fromdateiso8601) | if . < 3600 then (3600 - .) / 60 | ceil else 0 end' "$STATE")
        [ "$minutes" = 0 ] || stop "Linode was asked for $name at $(state .asked), less than an hour ago. IT MAY STILL APPEAR, and then costs money. Run this again in $minutes minutes"
        finished "This token's list of clusters doesn't have $name."
    fi
    [ "$found" = 1 ] || stop "Linode has several clusters with our name: $names. They all cost money. Nothing was deleted. Delete all but one in Cloud Manager, then run this again"
    keep_found
fi
id=$(state .id)
[[ $id =~ ^[1-9][0-9]*$ ]] || stop "$STATE isn't from these scripts: '$id' is no id. Nothing was deleted"

for o in ${others[@]+"${others[@]}"}; do remember '.others = ((.others // []) + [$o] | unique)' --argjson o "$o"; done

# What the cluster has at Linode besides itself. A volume is ours if it was seen as ours before, has our tag or hangs on our node.
# It may be ours if it has the volume driver's kind of name, and was made in our region after the cluster: the driver may not set the tag.
# Such a one is named too, until a person says that it isn't ours. It's never recorded as ours.
leftovers() { # sets $left: one line each
    local kind
    for kind in linode/instances nodebalancers volumes; do
        get_all $kind || stop "your $kind can't be listed: $status $(why). Run this again"
        mv "$all" "$WORK/${kind#*/}"
    done
    jq -n --argjson id "$id" --slurpfile s "$STATE" --slurpfile l "$WORK/instances" --slurpfile b "$WORK/nodebalancers" --slurpfile v "$WORK/volumes" '
        $s[0] as $s | [$l[0][] | select(.lke_cluster_id == $id or (.id | IN($s.nodes[]?))) | .id] as $nodes
        | def ours: (.id | IN($s.volumes[]?)) or ((.tags // []) | index($s.name)) or (.linode_id | IN($nodes[])); {
            nodes: $nodes,
            nodebalancers: [$b[0][] | select(.lke_cluster.id == $id or (.id | IN($s.nodebalancers[]?))) | .id],
            volumes: [$v[0][] | select(ours) | .id],
            maybe: [$v[0][] | select((ours | not) and .region == $s.region and .created >= ($s.created // "9") and (.label | startswith("pvc")) and (.id | IN($s.others[]?) | not)) | {id, label, tags}]}' >"$WORK/ours"
    remember '.nodes = ((.nodes // []) + $o[0].nodes | unique) | .volumes = ((.volumes // []) + $o[0].volumes | unique) | .nodebalancers = ((.nodebalancers // []) + $o[0].nodebalancers | unique)' --slurpfile o "$WORK/ours"
    left=$(jq -r '(.nodes[] | "Linode \(.)"), (.nodebalancers[] | "NodeBalancer \(.)"), (.volumes[] | "volume \(.)"),
        (.maybe[] | "volume \(.id) (PERHAPS NOT OURS: only its name and time fit. It is \(.label | @json), with the tags \(.tags | @json). Look whose it is. If it is not from this cluster, keep it, and add --not-ours=\(.id))")' "$WORK/ours")
}
besides_nodes() { grep -v '^Linode' <<<"$left" | grep . | tr '\n' ' '; }

# Kubernetes deletes a claim's volume at Linode, and a Service's NodeBalancer, with the cluster's own token. Pods hold on to their claims,
# so the whole namespace goes.
empty_cluster() {
    local x
    find_kubectl && fetch_kubeconfig "$id" || return 1
    k --request-timeout=30s get persistentvolumes -o json >"$WORK/kept" && k --request-timeout=30s get persistentvolumeclaims,services -A -o json >"$WORK/users" || return 1
    for x in $(jq -r '.items[] | select(.spec.csi.driver == "linodebs.csi.linode.com") | .metadata.name' "$WORK/kept"); do
        k --request-timeout=30s patch persistentvolume "$x" --type=merge -p '{"spec":{"persistentVolumeReclaimPolicy":"Delete"}}' >/dev/null || return 1
    done
    for x in $(jq -r '[.items[] | select(.kind == "PersistentVolumeClaim" or .spec.type == "LoadBalancer") | .metadata.namespace] | unique[]' "$WORK/users"); do
        say "Deleting the namespace $x in the cluster, with its volumes and NodeBalancers"
        k --request-timeout=30s delete namespace "$x" --wait=false >/dev/null || return 1
    done
}

get "lke/clusters/$id"
case $status in
200)
    # An id alone isn't proof: the label, with its random end, and the tag must be the ones we wrote.
    jq -e --arg n "$name" --arg i "$id" '(.id | tostring) == $i and .label == $n and ((.tags // []) | index($n) != null)' "$answer" >/dev/null ||
        stop "cluster $id isn't $name: it's $(jq -c '[.label, .tags, .created]' "$answer"). Nothing was deleted. If you know that it's yours, delete it in Cloud Manager"
    seen=1
    leftovers
    if empty_cluster; then
        for ((i = 0; i < patience; i++)); do
            leftovers
            if [ -z "$(besides_nodes)" ]; then break; fi
            sleep "$WAIT"
        done
    else
        say "The cluster can't be emptied from inside: no kubectl from 1.36 to 1.38, or it doesn't answer"
    fi
    still=$(besides_nodes) || true
    [ -z "$still" ] || [ -n "$anyway" ] ||
        stop "these don't go: $still. The cluster is the only one that can delete them for you, so it stays. IT STILL COSTS MONEY. Run this again. Or run destroy.sh --anyway, and delete what is ours in Cloud Manager"
    say "Deleting cluster $id, $name"
    remove_cluster "$id"
    case $status in 200 | 404) ;; *) stop "Linode didn't delete it: $status $(why). IT STILL COSTS MONEY. Run this again" ;; esac
    for ((i = 0; ; i++)); do
        get "lke/clusters/$id"
        if [ "$status" = 404 ]; then break; fi
        [ "$i" -lt "$patience" ] || stop "cluster $id is still there ($status). Run this again"
        sleep "$WAIT"
    done
    remember '.gone = true'                 # the token that just found it finds it no more. Only that is proof
    ;;
404)
    [ -n "$(state .gone)$anyway" ] ||
        stop "this token finds no cluster $id, and these scripts never saw it go. Is the token of another account? THE CLUSTER MAY STILL COST MONEY. Look for $name in Cloud Manager. If it's gone, run destroy.sh --anyway"
    say "This token finds no cluster $id"
    ;;
*) stop "Linode doesn't show cluster $id: $status $(why). Nothing was deleted" ;;
esac

for ((i = 0; ; i++)); do                    # the nodes go a little later than the cluster
    leftovers
    if [[ $left != *Linode* ]] || [ "$i" -ge "$patience" ]; then break; fi
    sleep "$WAIT"
done
find_clusters "^$name\$" || stop "Linode doesn't list your clusters: $status $(why). Run this again"
if [ "$found" != 0 ]; then left="$left another $names"; fi
[ -z "$left" ] || stop "of $name these are left, and cost money: $(tr '\n' ' ' <<<"$left"). Delete what is ours in Cloud Manager: the token can't. Then run this again"
if [ -z "$seen" ]; then finished "The lists of this token show nothing of $name. They can't show another account's things: if you changed the token, look in Cloud Manager."; fi
finished "Nothing of $name is left."
