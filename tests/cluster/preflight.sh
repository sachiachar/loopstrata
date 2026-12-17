#!/usr/bin/env bash
# Can this cluster run Substrate 1.0.1? It changes nothing in the cluster.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
need_cluster
failed=0
check() { # check <0 or 1> <what> <what was seen>
    if [ "$1" = 0 ]; then say "PASS  $2: $3"; else say "FAIL  $2: $3"; failed=1; fi
}
# 0 if $1 is $2 or newer, as <major>.<minor>
newer() { awk -v a="$1" -v b="$2" 'BEGIN { split(a, x, "."); split(b, y, "."); exit !(x[1] > y[1] || x[1] == y[1] && x[2] + 0 >= y[2] + 0) }'; }

# 0 if $1 has OverlayFS's `lowerdir+`: Linux 6.7, or 6.6.23, which got it later. As in Substrate 1.0.1's internal/imagecache/bundle_linux.go.
new_kernel() {
    newer "$1" 6.7 || { [[ $1 =~ ^6\.6\.([0-9]+) ]] && [ "${BASH_REMATCH[1]}" -ge 23 ]; }
}

k version -o json >"$WORK/version" || stop "the cluster doesn't answer"
server=$(jq -r '.serverVersion | .major + "." + (.minor | gsub("[^0-9]"; ""))' "$WORK/version")
newer "$server" 1.37 && r=0 || r=1
check $r "Kubernetes 1.37 or newer" "$server"

k get nodes -o json >"$WORK/nodes"
while read -r node kernel runtime arch; do
    new_kernel "$kernel" && r=0 || r=1
    check $r "$node: Linux 6.7, or 6.6.23, or newer, for Substrate's image cache" "$kernel, $runtime"
    [ "$arch" = amd64 ] && r=0 || r=1
    check $r "$node: amd64, as image.sh builds for" "$arch"
done < <(jq -r '.items[] | [.metadata.name, .status.nodeInfo.kernelVersion, .status.nodeInfo.containerRuntimeVersion, .status.nodeInfo.architecture] | @tsv' "$WORK/nodes")

found=$(k api-resources --api-group=certificates.k8s.io -o name | tr '\n' ' ')
for kind in podcertificaterequests clustertrustbundles; do
    case $found in *"$kind."*) r=0 ;; *) r=1 ;; esac
    check $r "the API has $kind" "$(k api-versions | grep certificates | tr '\n' ' ')"
done
k create --dry-run=server -o json -f "$HERE/certificates-check.yaml" >"$WORK/pod" 2>"$WORK/refused" || echo '{}' >"$WORK/pod"
kept=$(jq '[.spec.volumes[]?.projected.sources[]? | select(.podCertificate or .clusterTrustBundle)] | length' "$WORK/pod")
[ "$kept" = 2 ] && r=0 || r=1
check $r "pods can mount their certificates and trust bundles" "$kept of 2 $(tr '\n' ' ' <"$WORK/refused")"

# Substrate's and the tests' own requests are 1.6 CPUs and 3.1 GiB. Two sandboxes use up to 1 CPU and 1 GiB each, and the pods without
# requests need room too. README.md has the sum.
jq -r 'def n: tostring | capture("^(?<v>[0-9.]+)(?<u>[a-zA-Z]*)$") | (.v | tonumber) * ({"": 1, m: 0.001, k: 1e3, M: 1e6, G: 1e9, Ki: 1024, Mi: 1048576, Gi: 1073741824}[.u]);
    .items[] | [.metadata.name, (.status.allocatable | (.cpu | n), (.memory | n) / 1073741824, (."ephemeral-storage" | n) / 1073741824)] | @tsv' "$WORK/nodes" >"$WORK/sizes"
while read -r node cpu memory disk; do
    awk -v c="$cpu" -v m="$memory" -v d="$disk" 'BEGIN { exit !(c >= 1.5 && m >= 3 && d >= 30) }' && r=0 || r=1
    check $r "$node can allocate 1.5 CPUs, 3 GiB and 30 GiB of disk" "$(printf '%.1f CPUs, %.1f GiB, %.0f GiB' "$cpu" "$memory" "$disk")"
done <"$WORK/sizes"
read -r cpu memory < <(awk '{ c += $2; m += $3 } END { print c + 0, m + 0 }' "$WORK/sizes")
awk -v c="$cpu" -v m="$memory" 'BEGIN { exit !(c >= 5 && m >= 10) }' && r=0 || r=1
check $r "all nodes together can allocate 5 CPUs and 10 GiB" "$(printf '%.1f CPUs, %.1f GiB' "$cpu" "$memory")"

k get csidrivers -o name | grep -q linodebs.csi.linode.com && r=0 || r=1
check $r "the cluster can make Linode volumes" "$(k get csidrivers -o name | tr '\n' ' ')"

# Only to know: no name is proof. network-check.sh tries whether policies are applied, and install.sh takes care of the issuer.
plugin=$(k get daemonsets -A -o name | grep -E 'calico|cilium' | tr '\n' ' ') || plugin=
say "NOTE  network plugin: ${plugin:-none that is known}"
say "NOTE  issuer of service accounts' tokens: $(issuer)"
[ $failed = 0 ] || stop "this cluster can't run it, and these scripts can't change that. IT STILL COSTS MONEY: run destroy.sh now. README.md says what to do then"
