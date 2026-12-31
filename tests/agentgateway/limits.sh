#!/usr/bin/env bash
# Tries limits and budgets with a real agentgateway and the counter of counter.yaml, on the throwaway cluster of tests/cluster. README.md here has the results.
#   limits.sh            install, run, and remove all of it again
#   limits.sh --remove   only remove what an earlier run left
# STEPS="loops" runs only that step. `driver` gives the driver its limits itself. `loops` has them in Orgs and AccessPolicies, and runs the controller's loops.
# For our kinds, `loops` has an API server of its own, in its pod: a cluster has one Platform at most, and the cluster's own isn't touched.
# KEEP=1 leaves everything there. It runs beside an installation that has agentgateway already, in namespaces of its own, and changes nothing of it. It adds
# one NetworkPolicy beside agentgateway's controller. It needs the registry that tests/cluster/image.sh makes there.
export -n LINODE_TOKEN
. "$(dirname "$0")/../cluster/lib.sh"
cd "$REPO"
mode=${1-}
case $mode in '' | --remove) ;; *) stop "limits.sh [--remove]" ;; esac
lock
need_cluster
need go openssl perl shasum
steps=${STEPS:-driver loops}
for s in $steps; do case $s in driver | loops) ;; *) stop "STEPS has driver and loops" ;; esac; done
mark=loopstrata.org/test=gateway-limits
namespaces="lt-119-gateways lt-119-counter lt-119-system lt-119-run"
files=src/controller/drivers/gateways/agentgateway
before=$DIR/gateway-limits-before.txt
everything() {
    k get namespaces,customresourcedefinitions,clusterroles,clusterrolebindings,validatingadmissionpolicies,persistentvolumes -o name | sort
    k get networkpolicies,roles,rolebindings,deployments,statefulsets,services -A -o json | jq -r '.items[] | "\(.kind) \(.metadata.namespace)/\(.metadata.name)"' | sort
}
renamed() { sed -e 's/loopstrata-gateways/lt-119-gateways/g' -e 's/loopstrata-counter/lt-119-counter/g' -e 's/loopstrata-system/lt-119-system/g' "$1"; }
remove() { # nothing here may stop it: what's left must be shown
    set +e
    say "Removing it, $(date -u +%T)"
    k -n lt-119-gateways delete gateway --all --timeout=60s >/dev/null 2>&1
    k -n lt-119-gateways delete pod --all --force --grace-period=0 >/dev/null 2>&1
    k -n agentgateway-system delete networkpolicy lt-119 --ignore-not-found >/dev/null 2>&1
    local n
    for n in $namespaces; do k delete namespace "$n" --ignore-not-found --wait=false >/dev/null 2>&1; done
    for n in $namespaces; do k wait --for=delete "namespace/$n" --timeout=180s >/dev/null 2>&1; done
    for _ in $(seq 30); do [ -n "$(k get persistentvolumes -o json | jq -r '.items[] | select(.spec.claimRef.namespace == "lt-119-counter") | .metadata.name')" ] || break; sleep 3; done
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
# The counts for a day start again at midnight UTC, and the test would then see calls that it doesn't expect.
[ $((10#$(date -u +%H) * 60 + 10#$(date -u +%M))) -lt 1410 ] || stop "it's less than 30 minutes before midnight UTC. Start it after that"
for n in $namespaces; do [ -z "$(k get namespace "$n" --ignore-not-found -o name)" ] || stop "the namespace $n is there already. If an earlier run left it, run limits.sh --remove"; done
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
    if [ -n "${KEEP:-}" ]; then say "Kept. Remove it with: tests/agentgateway/limits.sh --remove"; else remove; fi
    finish
    exit "$code"
}
trap end EXIT
trap 'exit 130' INT TERM
mkdir -p "$DIR/results"
exec > >(tee "$DIR/results/gateway-limits-$(date -u +%Y%m%d-%H%M%S).txt") 2>&1
say "Limits, commit $(git rev-parse --short HEAD)$(git diff --quiet HEAD || echo ' with changes'), $(date -u +%FT%TZ)"

# --- the test's own binary, as scale.sh makes it: without Docker ---
"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
started+=($!)
export DOCKER_CONFIG=$WORK/docker
mkdir -p "$DOCKER_CONFIG" "$WORK/try"
(cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -trimpath -o "$WORK/try/program" ./drivers/gateways/agentgateway/try)
chmod 755 "$WORK/try/program"
if [[ $steps = *loops* ]]; then # the API server's programs, in the version and with the hash that CI has
    version=$(sed -n 's/^version=//p' tests/get-apiserver.sh) sha512=$(sed -n 's/^sha512=//p' tests/get-apiserver.sh)
    archive=$DIR/envtest-$version-linux-amd64.tar.gz
    [ -s "$archive" ] || { curl -q -fsSL --proto =https -o "$WORK/envtest.tgz" "https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-$version/envtest-$version-linux-amd64.tar.gz" && mv "$WORK/envtest.tgz" "$archive"; }
    echo "$sha512  $archive" | shasum -a 512 --check --status || stop "$archive hasn't the hash that tests/get-apiserver.sh has. Delete it, and run this again"
    mkdir "$WORK/try/envtest"
    tar -xzf "$archive" -C "$WORK/try/envtest" --strip-components=2
    rm -f "$WORK/try/envtest/kubectl"
    cp -R crds policies "$WORK/try/"
    chmod -R a+rX "$WORK/try"
fi
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/try" -cf "$WORK/try.tar" .
for i in {1..30}; do
    if curl -q -fs http://localhost:5001/v2/ >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer: $(cat "$WORK/forward")"
    sleep 1
done
IMAGE=$("$DIR/bin/crane" append --platform linux/amd64 --base "$(sed -n 's/^FROM \(gcr.io[^ ]*\)$/\1/p' src/controller/Dockerfile)" --new_layer "$WORK/try.tar" --new_tag localhost:5001/gateway-limits:base 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
IMAGE=$("$DIR/bin/crane" mutate --entrypoint /program,-test.v,-test.timeout=20m --tag localhost:5001/gateway-limits:1 "$IMAGE" 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
PULL=IfNotPresent
# shellcheck source=tests/agentgateway/gateway.sh
. tests/agentgateway/gateway.sh

say "Installing, $(date -u +%T)"
for n in $namespaces; do k create namespace "$n" --save-config >/dev/null; k label namespace "$n" $mark >/dev/null; done
# Made up for this run, and never printed.
openssl rand -hex 32 | tr -d '\n' >"$WORK/password"
k -n lt-119-counter create secret generic store --from-file=password="$WORK/password" >/dev/null
k apply -f - >/dev/null <<'YAML'
# agentgateway's controller must take the new Gateway's copies, and fetch the issuer's keys. This adds to what its own policies allow.
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: lt-119, namespace: agentgateway-system }
spec:
  podSelector: { matchLabels: { app.kubernetes.io/name: agentgateway } }
  policyTypes: [Ingress, Egress]
  ingress: [{ from: [{ namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: lt-119-gateways } } }], ports: [{ port: 9978 }] }]
  egress: [{ to: [{ namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: lt-119-run } } }], ports: [{ port: 9000 }] }]
---
# An installation can give agentgateway's controller its rights in named namespaces only. This gives it the same role in the run's own.
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: agentgateway, namespace: lt-119-gateways }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: agentgateway-agentgateway-system-deployer }
subjects: [{ kind: ServiceAccount, name: agentgateway, namespace: agentgateway-system }]
---
apiVersion: v1
kind: ServiceAccount
metadata: { name: controller, namespace: lt-119-system }
YAML
renamed policies/controller-agentgateway.yaml | k apply -f - >/dev/null
renamed $files/counter.yaml | k apply -f - >/dev/null
k label namespace lt-119-counter $mark >/dev/null
renamed $files/gateway.yaml | k apply -f - >/dev/null
{ standin lt-119-run issuer standin-issuer; standin lt-119-run model standin-model; } | k apply -f - >/dev/null
k -n lt-119-run wait --for=condition=Ready pod --all --timeout=180s >/dev/null
k -n lt-119-counter rollout status statefulset/valkey --timeout=300s >/dev/null || stop "Valkey didn't start: $(k -n lt-119-counter get events | tail -5)"
k -n lt-119-counter rollout status deployment/ratelimit --timeout=180s >/dev/null || stop "ratelimit didn't start: $(k -n lt-119-counter get events | tail -5)"
for _ in $(seq 60); do
    [ "$(k -n lt-119-gateways get deployment gateway -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" = 2 ] && break
    sleep 2
done
[ "$(k -n lt-119-gateways get deployment gateway -o jsonpath='{.status.readyReplicas}')" = 2 ] || stop "the Gateway hasn't two copies: $(k -n lt-119-gateways get pods,events | tail -8)"
say "Kubernetes $(k get --raw /version | jq -r .gitVersion), agentgateway $(k -n agentgateway-system get deployment agentgateway -o jsonpath='{.spec.template.spec.containers[0].image}' | sed 's/@.*//'), $(date -u +%T)"

unharmed

# --- who reaches the counter: a pod of each kind tries both ports ---
reach() { # reach <namespace> <label> <what> <expected>
    local got
    k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: dial, namespace: $1, labels: { app: $2 } }
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  containers:
    - name: d
      image: $IMAGE
      args: ["-test.run=TestStandIn"]
      env: [{ name: AGENTGATEWAY_TRY, value: standin-dial }, { name: TARGETS, value: "ratelimit.lt-119-counter.svc:8081 valkey.lt-119-counter.svc:6379" }]
YAML
    k -n "$1" wait --for=jsonpath='{.status.phase}'=Succeeded pod/dial --timeout=60s >/dev/null || true
    got=$(k -n "$1" get pod dial -o jsonpath='{.status.containerStatuses[0].state.terminated.message}')
    k -n "$1" delete pod dial --wait=true >/dev/null
    got=${got#open:} got=$(echo $got)
    say "RESULT | $3 reaches | ${got:-nothing} |"
    [ "$got" = "$4" ] || { say "FAIL  $3 should reach: ${4:-nothing}"; failed=1; }
}
failed=
reach lt-119-system controller "A pod with the controller's label" "ratelimit.lt-119-counter.svc:8081"
reach lt-119-system stranger "Another pod in the controller's namespace" ""
reach lt-119-gateways stranger "Another pod in the gateway's namespace" ""
reach lt-119-run controller "A pod with the controller's label in another namespace" ""

c="k -n lt-119-counter"
# step <pod> <AGENTGATEWAY_TRY>: runs one step in a pod with the controller's name and label, and does what its lines with NOW ask for.
step() {
    local phase
    k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $1, namespace: lt-119-system, labels: { app: controller } }
spec:
  serviceAccountName: controller
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      workingDir: /
      args: ["-test.run=TestWithARealAgentgateway"]
      resources: { requests: { cpu: 100m, memory: ${3:-64Mi} }, limits: { memory: 1536Mi } }
      env:
        - { name: AGENTGATEWAY_TRY, value: $2 }
        - { name: GATEWAY_NAMESPACE, value: lt-119-gateways }
        - { name: RUN_NAMESPACE, value: lt-119-run }
        - { name: COUNTER_NAMESPACE, value: lt-119-counter }
        - { name: KUBEBUILDER_ASSETS, value: /envtest }
YAML
    k -n lt-119-system wait --for=jsonpath='{.status.phase}'=Running "pod/$1" --timeout=120s >/dev/null || true
    while read -r line; do
        say "$line"
        case $line in *RESULT*) unharmed ;; esac
        case $line in
        *"NOW replace ratelimit") $c delete "$($c get pod -l app=ratelimit -o name | head -1)" --wait=false >/dev/null ;;
        *"NOW stop valkey") $c scale statefulset/valkey --replicas=0 >/dev/null ;;
        *"NOW start valkey") $c scale statefulset/valkey --replicas=1 >/dev/null ;;
        *"NOW stop ratelimit") $c scale deployment/ratelimit --replicas=0 >/dev/null ;;
        *"NOW start ratelimit") $c scale deployment/ratelimit --replicas=2 >/dev/null ;;
        esac
    done < <(k -n lt-119-system logs -f "pod/$1")
    sleep 2
    phase=$(k -n lt-119-system get pod "$1" -o jsonpath='{.status.phase}')
    say "The step $2: $phase, $(date -u +%T)"
    unharmed
    [ "$phase" = Succeeded ] || { failed=1; $c get pods; k -n lt-119-system describe pod "$1" | tail -15; }
}
for s in $steps; do
    case $s in
    driver) step try-limits limits ;;
    loops)
        # What the step before left has other owners. Only the operator's policy stays.
        k -n lt-119-gateways delete httproutes,agentgatewaybackends --all >/dev/null
        k -n lt-119-gateways delete agentgatewaypolicies --field-selector metadata.name!=loopstrata-deny >/dev/null
        step try-limits-loops limits-loops 640Mi
        ;;
    esac
done
say "The installation beside it is as before: $(echo $others)"
[ -z "$failed" ]
