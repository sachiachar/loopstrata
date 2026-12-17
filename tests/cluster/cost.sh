#!/usr/bin/env bash
# What the cluster costs, from Linode's public price list. It needs no token.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
linode_token=

region=$(state .region) type=$(state .type) count=$(state .count)
region=${region:-${REGION:-sg-sin-2}} type=${type:-${NODE_TYPE:-g6-standard-4}} count=${count:-${NODES:-2}}
gigabytes=20                                # two volumes, of Linode's smallest size

hourly() { # hourly <path> <id>: the price in this region
    get_all "$1" || stop "the price list can't be read: $1 gave $status"
    jq -er --arg id "$2" --arg r "$region" 'first(.[] | select(.id == $id)) | (first(.region_prices[]? | select(.id == $r)) // .price).hourly' "$all" ||
        stop "$2 isn't in the price list"
}
node=$(hourly linode/types "$type")
volume=$(hourly volumes/types volume)
plane=$(hourly lke/types lke-sa)
awk -v n="$count" -v t="$type" -v r="$region" -v a="$node" -v g=$gigabytes -v v="$volume" -v p="$plane" 'BEGIN {
    h = n * a + g * v + p
    printf "%d nodes %s in %s: %.4f an hour each\n", n, t, r, a
    printf "volumes, %d GB: %.4f an hour\ncontrol plane: %.4f an hour\n", g, g * v, p
    printf "Together: about USD %.3f an hour, %.2f a day, %.0f in 30 days, before tax\n", h, h * 24, h * 720 }'
created=$(state .created)
if [ -n "$created" ]; then say "The cluster was made at $created UTC."; fi
say "It costs this until destroy.sh has run. Nothing else stops it: neither closing this window nor an expired token."
