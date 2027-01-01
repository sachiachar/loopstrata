#!/usr/bin/env bash
# Tries a Tool with a key, at a server outside the cluster, with a real agentgateway. README.md here has the results.
#   OUTSIDE=https://<host> tool-keys.sh   install, run, and remove all of it again
#   tool-keys.sh --remove                 only remove what an earlier run left
# The server outside is outside/, which somebody puts at Vercel first. It gets made-up keys only.
# For our kinds, the run has an API server of its own, in its pod. KEEP=1 leaves everything there. It runs beside an installation that has agentgateway
# already, in namespaces of its own, and changes nothing of it. It adds one NetworkPolicy beside agentgateway's controller. It needs the registry that
# tests/cluster/image.sh makes there.
export -n LINODE_TOKEN
. "$(dirname "$0")/../cluster/lib.sh"
cd "$REPO"
mode=${1-}
case $mode in '' | --remove) ;; *) stop "tool-keys.sh [--remove]" ;; esac
lock
need_cluster
need go openssl perl shasum
mark=loopstrata.org/test=tool-keys
namespaces="lt-365-gateways lt-365-system lt-365-run"
files=src/controller/drivers/gateways/agentgateway
before=$DIR/tool-keys-before.txt
everything() {
    k get namespaces,customresourcedefinitions,clusterroles,clusterrolebindings,validatingadmissionpolicies,persistentvolumes -o name | sort
    k get networkpolicies,roles,rolebindings,deployments,statefulsets,services -A -o json | jq -r '.items[] | "\(.kind) \(.metadata.namespace)/\(.metadata.name)"' | sort
}
renamed() { sed -e 's/loopstrata-gateways/lt-365-gateways/g' -e 's/loopstrata-system/lt-365-system/g' "$1"; }
remove() { # nothing here may stop it: what's left must be shown
    set +e
    say "Removing it, $(date -u +%T)"
    k -n lt-365-gateways delete gateway --all --timeout=60s >/dev/null 2>&1
    k -n lt-365-gateways delete pod --all --force --grace-period=0 >/dev/null 2>&1
    k -n agentgateway-system delete networkpolicy lt-365 --ignore-not-found >/dev/null 2>&1
    local n
    for n in $namespaces; do k delete namespace "$n" --ignore-not-found --wait=false >/dev/null 2>&1; done
    for n in $namespaces; do k wait --for=delete "namespace/$n" --timeout=180s >/dev/null 2>&1; done
    if [ -s "$before" ]; then
        everything >"$WORK/after"
        if diff "$before" "$WORK/after" >"$WORK/left"; then say "Nothing is left, but the image in the cluster's registry"; rm -f "$before"
        else say "What differs from before (< gone, > new). Somebody else can have changed it:"; cat "$WORK/left"; fi
    fi
}
if [ "$mode" = --remove ]; then
    [ -n "$(k get namespace -l $mark -o name)" ] || stop "no namespace has the label $mark, so nothing shows that an earlier run left the rest. It removes nothing"
    remove
    exit 0
fi
[[ ${OUTSIDE:-} =~ ^https://[a-z0-9.-]+$ ]] || stop "OUTSIDE must be the address of the server outside, such as https://name.example.com. README.md says how to make it"
for n in $namespaces; do [ -z "$(k get namespace "$n" --ignore-not-found -o name)" ] || stop "the namespace $n is there already. If an earlier run left it, run tool-keys.sh --remove"; done
k -n agentgateway-system get deployment agentgateway >/dev/null || stop "agentgateway isn't installed there"
[ -x "$DIR/bin/crane" ] && k -n ate-system get deployment kind-registry >/dev/null || stop "run tests/cluster/image.sh first: it makes the registry, and crane"
# The installation beside it must stay as it is: agentgateway's controller doesn't restart, and each Gateway that was Programmed stays so.
# Somebody else can add a Gateway meanwhile, or repair one.
beside() {
    k -n agentgateway-system get pods -l app.kubernetes.io/name=agentgateway -o json | jq -r '.items[] | "\(.metadata.name) \([.status.containerStatuses[]?.restartCount] | add)"'
    k get gateways.gateway.networking.k8s.io -A -o json | jq -r '.items[] | select(.metadata.namespace | startswith("lt-") | not) | select(any(.status.conditions[]?; .type == "Programmed" and .status == "True")) | "\(.metadata.namespace)/\(.metadata.name) Programmed"'
}
others=$(beside)
unharmed() {
    local now
    now=$(beside)
    [ -z "$(grep -vxF -e "$now" <<<"$others")" ] || stop "the installation beside this run changed. Before: $others. Now: $now"
}
everything >"$before"
# shellcheck disable=SC2329
end() {
    code=$?
    trap - EXIT
    if [ -n "${KEEP:-}" ]; then say "Kept. Remove it with: tests/agentgateway/tool-keys.sh --remove"; else remove; fi
    finish
    exit "$code"
}
trap end EXIT
trap 'exit 130' INT TERM
mkdir -p "$DIR/results"
exec > >(tee "$DIR/results/tool-keys-$(date -u +%Y%m%d-%H%M%S).txt") 2>&1
say "Keys of Tools, commit $(git rev-parse --short HEAD)$(git diff --quiet HEAD || echo ' with changes'), $(date -u +%FT%TZ)"

# --- the test's own binary, as scale.sh makes it: without Docker ---
"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
started+=($!)
export DOCKER_CONFIG=$WORK/docker
mkdir -p "$DOCKER_CONFIG" "$WORK/try"
(cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -trimpath -o "$WORK/try/program" ./drivers/gateways/agentgateway/try)
chmod 755 "$WORK/try/program"
# The API server's programs, in the version and with the hash that CI has
version=$(sed -n 's/^version=//p' tests/get-apiserver.sh) sha512=$(sed -n 's/^sha512=//p' tests/get-apiserver.sh)
archive=$DIR/envtest-$version-linux-amd64.tar.gz
[ -s "$archive" ] || { curl -q -fsSL --proto =https -o "$WORK/envtest.tgz" "https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-$version/envtest-$version-linux-amd64.tar.gz" && mv "$WORK/envtest.tgz" "$archive"; }
echo "$sha512  $archive" | shasum -a 512 --check --status || stop "$archive hasn't the hash that tests/get-apiserver.sh has. Delete it, and run this again"
mkdir "$WORK/try/envtest"
tar -xzf "$archive" -C "$WORK/try/envtest" --strip-components=2
rm -f "$WORK/try/envtest/kubectl"
cp -R crds policies "$WORK/try/"
chmod -R a+rX "$WORK/try"
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/try" -cf "$WORK/try.tar" .
for i in {1..30}; do
    if curl -q -fs http://localhost:5001/v2/ >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer: $(cat "$WORK/forward")"
    sleep 1
done
IMAGE=$("$DIR/bin/crane" append --platform linux/amd64 --base "$(sed -n 's/^FROM \(gcr.io[^ ]*\)$/\1/p' src/controller/Dockerfile)" --new_layer "$WORK/try.tar" --new_tag localhost:5001/tool-keys:base 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
IMAGE=$("$DIR/bin/crane" mutate --entrypoint /program,-test.v,-test.timeout=20m --tag localhost:5001/tool-keys:1 "$IMAGE" 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
PULL=IfNotPresent
# shellcheck source=tests/agentgateway/gateway.sh
. tests/agentgateway/gateway.sh

say "Installing, $(date -u +%T)"
for n in $namespaces; do k create namespace "$n" --save-config >/dev/null; k label namespace "$n" $mark >/dev/null; done
# Made up for this run, and never printed.
for i in 1 2 3; do openssl rand -hex 32 | tr -d '\n' >"$WORK/KEY_$i"; done
k -n lt-365-system create secret generic keys --from-file="$WORK/KEY_1" --from-file="$WORK/KEY_2" --from-file="$WORK/KEY_3" >/dev/null
k apply -f - >/dev/null <<'YAML'
# agentgateway's controller must take the new Gateway's copies, and fetch the issuer's keys. This adds to what its own policies allow.
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: lt-365, namespace: agentgateway-system }
spec:
  podSelector: { matchLabels: { app.kubernetes.io/name: agentgateway } }
  policyTypes: [Ingress, Egress]
  ingress: [{ from: [{ namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: lt-365-gateways } } }], ports: [{ port: 9978 }] }]
  egress: [{ to: [{ namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: lt-365-run } } }], ports: [{ port: 9000 }] }]
---
# An installation can give agentgateway's controller its rights in named namespaces only. This gives it the same role in the run's own.
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: agentgateway, namespace: lt-365-gateways }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: agentgateway-agentgateway-system-deployer }
subjects: [{ kind: ServiceAccount, name: agentgateway, namespace: agentgateway-system }]
---
apiVersion: v1
kind: ServiceAccount
metadata: { name: controller, namespace: lt-365-system }
YAML
renamed policies/controller-agentgateway.yaml | k apply -f - >/dev/null
renamed $files/gateway.yaml | k apply -f - >/dev/null
# Each pod says what it needs, so that it doesn't land on a full node.
{ standin lt-365-run issuer standin-issuer; standin lt-365-run tls standin-tls; } |
    awk '/readinessProbe/ { print "      resources: { requests: { cpu: 20m, memory: 64Mi }, limits: { memory: 256Mi } }" } { print }' | k apply -f - >/dev/null
k -n lt-365-run wait --for=condition=Ready pod --all --timeout=180s >/dev/null
for _ in $(seq 60); do
    [ "$(k -n lt-365-gateways get deployment gateway -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" = 2 ] && break
    sleep 2
done
[ "$(k -n lt-365-gateways get deployment gateway -o jsonpath='{.status.readyReplicas}')" = 2 ] || stop "the Gateway hasn't two copies: $(k -n lt-365-gateways get pods,events | tail -8)"
say "Kubernetes $(k get --raw /version | jq -r .gitVersion), agentgateway $(k -n agentgateway-system get deployment agentgateway -o jsonpath='{.spec.template.spec.containers[0].image}' | sed 's/@.*//'), $(date -u +%T)"

unharmed

failed=
k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: try, namespace: lt-365-system, labels: { app: controller } }
spec:
  serviceAccountName: controller
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      workingDir: /
      args: ["-test.run=TestWithARealAgentgateway"]
      resources: { requests: { cpu: 100m, memory: 640Mi }, limits: { memory: 1536Mi } }
      envFrom: [{ secretRef: { name: keys } }]
      env:
        - { name: AGENTGATEWAY_TRY, value: tool-keys }
        - { name: GATEWAY_NAMESPACE, value: lt-365-gateways }
        - { name: RUN_NAMESPACE, value: lt-365-run }
        - { name: KUBEBUILDER_ASSETS, value: /envtest }
        - { name: OUTSIDE, value: "$OUTSIDE" }
        - { name: TLS_IP, value: "$(k -n lt-365-run get service tls -o jsonpath='{.spec.clusterIP}')" }
YAML
k -n lt-365-system wait --for=jsonpath='{.status.phase}'=Running pod/try --timeout=120s >/dev/null || true
while read -r line; do
    say "$line"
    case $line in *RESULT*) unharmed ;; esac
done < <(k -n lt-365-system logs -f pod/try)
sleep 2
phase=$(k -n lt-365-system get pod try -o jsonpath='{.status.phase}')
say "The run: $phase, $(date -u +%T)"
[ "$phase" = Succeeded ] || { failed=1; k -n lt-365-system describe pod try | tail -15; }

# --- is a key anywhere but in Secrets? Only the number of places is printed ---
{
    for n in lt-365-gateways lt-365-run; do for p in $(k -n "$n" get pods -o name); do k -n "$n" logs "$p" --all-containers; done; done
    k -n lt-365-system logs pod/try
    k -n agentgateway-system logs deployment/agentgateway --since=30m
    for n in $namespaces; do k -n "$n" get configmaps,events,pods,agentgatewaybackends,agentgatewaypolicies,httproutes -o json; done
} >"$WORK/said"
say "RESULT | Lines in the logs and the objects that were searched | $(wc -l <"$WORK/said" | tr -d ' ') |"
for i in 1 2 3; do grep -cF -f "$WORK/KEY_$i" "$WORK/said" >"$WORK/count" || true; say "RESULT | Lines with the key $i | $(cat "$WORK/count") |"; [ "$(cat "$WORK/count")" = 0 ] || failed=1; done
say "RESULT | Secrets with a Tool's key that are left at the gateway, for the last Tool | $(k -n lt-365-gateways get secrets -l lt-365/owner -o name | wc -l | tr -d ' ') |"
unharmed
say "The installation beside it is as before: $(echo $others)"
[ -z "$failed" ]
