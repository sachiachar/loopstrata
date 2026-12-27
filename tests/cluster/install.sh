#!/usr/bin/env bash
# Installs Substrate 1.1.0 from its released images, with PostgreSQL and the snapshots' storage inside the cluster.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
lock
need_cluster
need go git
version=$SUBSTRATE commit=16a64bfcacc70d0c151d3a4be810fe87632f34a5

# ate-setup takes the manifests from Substrate's source, so it has to be the release's. A tag can move, and a commit can't.
# Each version has a folder of its own, so that a computer that had an older one takes nothing from it.
source=${SUBSTRATE_DIR:-$DIR/substrate-$version}
if [ ! -d "$source" ]; then
    say "Fetching Substrate $version"
    rm -rf "$source.new"                    # from a run that was cut off
    git clone --quiet --depth 1 --branch $version https://github.com/agent-substrate/substrate.git "$source.new"
    mv "$source.new" "$source"
fi
[ -n "${SUBSTRATE_DIR:-}" ] || [ "$(git -C "$source" rev-parse HEAD)" = $commit ] || stop "$source isn't Substrate's commit $commit. Find out why before you go on. Delete the folder to fetch it again"
mkdir -p "$DIR/bin"
if [ ! -x "$DIR/bin/ate-setup" ] || [ ! -x "$DIR/bin/kubectl-ate" ] || [ "$(cat "$DIR/bin/substrate-version" 2>/dev/null)" != $version ]; then
    say "Building ate-setup and kubectl-ate $version"
    rm -f "$DIR/bin/substrate-version"      # a build that's cut off must not count
    (cd "$source" && CGO_ENABLED=0 go build -trimpath -o "$DIR/bin/" ./cmd/ate-setup ./cmd/kubectl-ate)
    echo $version >"$DIR/bin/substrate-version"
fi

# Ours is the only default, so that every volume can be deleted with the cluster. LKE's own default keeps volumes.
for class in $(k get storageclasses -o name); do
    k annotate --overwrite "$class" storageclass.kubernetes.io/is-default-class=false >/dev/null
done
sed "s/NAME/$(state .name)/" "$HERE/storage.yaml" | k apply -f -

# kubectl-ate shows a service account's token, and ate-api-server fetches the keys for it from the issuer. ate-setup gives it the cluster's
# own authority and a token for that only if the issuer has one of two names. With another name it needs them too, unless the issuer answers
# the public. ate-setup keeps a configuration that is there already. It goes to the cluster's own issuer only.
issuer=$(issuer)
case $issuer in
https://kubernetes.default.svc | https://kubernetes.default.svc.cluster.local | unknown) ;;
*)
    if [ "$(curl -q -s --proto =https --max-time 20 "${issuer%/}/.well-known/openid-configuration" | jq -r .issuer 2>/dev/null)" = "$issuer" ]; then
        say "The issuer $issuer answers the public"
    else
        say "The issuer is $issuer: ate-api-server gets the cluster's authority for it"
        k create namespace ate-system --dry-run=client -o yaml | k apply -f - >/dev/null
        jq -n --arg i "$issuer" '{jwtProviders: [{name: "kubernetes", issuer: $i, audiences: ["api.ate-system.svc"],
            certificateAuthorityFile: "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt", discoveryTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token"}]}' >"$WORK/authentication.yaml"
        k -n ate-system create configmap ate-api-authentication --from-file="$WORK/authentication.yaml" --dry-run=client -o yaml | k apply -f - >/dev/null
    fi
    ;;
esac

# --kind is the only profile that keeps snapshots in the cluster: the other one needs Google's storage and account.
# It refuses to start unless `docker info` works. It uses Docker for nothing else here, so a stand-in answers that one question.
mkdir -p "$WORK/docker"
printf '#!/bin/sh\n[ "$*" = info ]\n' >"$WORK/docker/docker"
chmod 700 "$WORK/docker/docker"
# CONTROLLER=1 is for driver.sh: with the credential provider, and with the controller as an owner beside the installer's own account.
credentials='{"enabled":false}' owners=system:serviceaccount:ate-system:ate-client
if [ -n "${CONTROLLER:-}" ]; then credentials='{"name":"k8s.io"}' owners=$owners,spiffe://cluster.local/ns/loopstrata-system/sa/controller; fi
(cd "$source" && env -i HOME="$HOME" PATH="$WORK/docker:$PATH" TMPDIR="${TMPDIR:-/tmp}" ATE_API_AUTHZ_BOOTSTRAP_OWNERS="$owners" "$DIR/bin/ate-setup" deploy ate-system \
    --kind --kubeconfig "$KUBE" --context "$(k config current-context)" --record-dir "$DIR/ate-setup" --no-report-defaults \
    --image-repo ghcr.io/agent-substrate/substrate --image-tag $version --sandbox-classes gvisor --rollout-timeout 10m \
    --credential-provider "$credentials" --ingress-allowed-spiffe-ids spiffe://cluster.local/ns/ate-system/sa/atenet-client)

k -n ate-system get pods -o wide
# The pods can be ready while every call is refused. So ask it something.
"$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" get atespaces >/dev/null || stop "Substrate is installed, but refuses kubectl-ate. The issuer is $issuer. Look at: kubectl -n ate-system logs deployment/ate-api-server"
releases=$(gvisor)
[ -n "$releases" ] || stop "Substrate names no gVisor release, so nobody knows what its sandboxes run on"
for r in $releases; do
    [[ $r =~ ^([0-9]{8})\.[0-9]+$ ]] && [ "${BASH_REMATCH[1]}" -ge $GVISOR ] ||
        stop "a sandbox could start with gVisor $r. It must be $GVISOR or newer, for its security fixes. Look at: kubectl get sandboxconfigs -o yaml"
done
say "Substrate $version runs, with gVisor $(xargs <<<"$releases")"
