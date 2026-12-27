#!/usr/bin/env bash
# Stops, adds and removes copies of a real agentgateway while calls are open, on the throwaway cluster of tests/cluster. README.md here has the results.
#   scale.sh            install, run every step, and remove all of it again
#   scale.sh --steps    run STEPS again on what KEEP=1 left, with a new image of the test
#   scale.sh --remove   only remove what an earlier run left
# KEEP=1 leaves everything there. STEPS="drain" runs only these steps: default, drain, scale, sizes, memory.
# It never makes or deletes a cluster. It needs the registry that tests/cluster/image.sh makes there.
export -n LINODE_TOKEN
. "$(dirname "$0")/../cluster/lib.sh"
cd "$REPO"
mode=${1-}
case $mode in '' | --steps | --remove) ;; *) stop "scale.sh [--steps | --remove]" ;; esac
lock
need_cluster
need go helm openssl
kubectl() { k "$@"; }
helm() { command helm --kubeconfig "$KUBE" "$@"; }
export HELM_CACHE_HOME=$WORK/helm HELM_CONFIG_HOME=$WORK/helm HELM_DATA_HOME=$WORK/helm
PULL=IfNotPresent
. tests/agentgateway/gateway.sh
install=src/controller/drivers/gateways/agentgateway/gateway.yaml
gateway_api=https://github.com/kubernetes-sigs/gateway-api/releases/download/$GATEWAY_API/standard-install.yaml
namespaces="acme globex loopstrata-gateways loopstrata-gateways-openapi loopstrata-system agentgateway-system lt-metrics lt-run" # lt-run is the last: its label says that the others are this script's
mark=loopstrata.org/test=gateway-scale
policies=(-f policies/controller-rights.yaml -f policies/controller.yaml -f policies/controller-agentgateway.yaml -f policies/controller-openapi.yaml)
before=$DIR/gateway-scale-before.txt
everything() {
    k get namespaces,customresourcedefinitions,clusterroles,clusterrolebindings,validatingadmissionpolicies,validatingadmissionpolicybindings,apiservices -o name | sort
    k -n kube-system get roles,rolebindings -o name | sort
}
there=$(for n in $namespaces; do k get namespace "$n" --ignore-not-found -o name; done
    k get customresourcedefinitions,validatingadmissionpolicies,clusterroles,clusterrolebindings,apiservices -o name | grep -E 'loopstrata\.org|loopstrata-|agentgateway|gateway\.networking\.k8s\.io|custom\.metrics|/lt-' || true)

remove() { # nothing here may stop it: what's left must be shown
    set +e
    say "Removing it, $(date -u +%T)"
    local n
    k delete apiservice v1beta1.custom.metrics.k8s.io --ignore-not-found >/dev/null 2>&1
    # The copies wait for their open calls. Nobody makes any now.
    k -n loopstrata-gateways delete gateway --all --timeout=60s >/dev/null 2>&1
    k -n loopstrata-gateways delete pod --all --force --grace-period=0 >/dev/null 2>&1
    helm uninstall agentgateway --namespace agentgateway-system >/dev/null 2>&1
    helm uninstall agentgateway-crds --namespace agentgateway-system >/dev/null 2>&1
    k delete "${policies[@]}" --ignore-not-found --wait=false >/dev/null 2>&1
    for n in ${namespaces% lt-run}; do k delete namespace "$n" --ignore-not-found --wait=false >/dev/null 2>&1; done
    for n in ${namespaces% lt-run}; do k wait --for=delete "namespace/$n" --timeout=180s >/dev/null 2>&1; done
    k delete -f "$gateway_api" --ignore-not-found --timeout=120s >/dev/null 2>&1
    k delete clusterrole,clusterrolebinding -l $mark >/dev/null 2>&1
    k -n kube-system delete rolebinding -l $mark >/dev/null 2>&1
    if [ -z "$(for n in ${namespaces% lt-run}; do k get namespace "$n" --ignore-not-found -o name; done)" ]; then
        k delete namespace lt-run --ignore-not-found --timeout=180s >/dev/null 2>&1
    else say "LEFT  a namespace isn't gone yet, so lt-run stays too. Run --remove again"; fi
    if [ -s "$before" ]; then
        everything >"$WORK/after"
        if diff "$before" "$WORK/after" >"$WORK/left"; then say "Nothing is left, but the image in the cluster's registry"; rm -f "$before"
        else say "LEFT  what differs from before (< gone, > new):"; cat "$WORK/left"; fi
    fi
}
ours=$(k get namespace -l $mark -o name)
case $mode in
--remove)
    [ -n "$ours" ] || stop "the cluster has no namespace with the label $mark, so nothing shows that an earlier run left the rest. It removes nothing"
    remove
    exit 0
    ;;
--steps) [ -n "$ours" ] || stop "nothing is installed. Run it with KEEP=1 first"; KEEP=1 ;;
*)
    [ -z "$there" ] || stop "the cluster has some of what this installs. If an earlier run left it, run it with --remove. It could also be somebody else's:
$there"
    [ -x "$DIR/bin/crane" ] && k -n ate-system get deployment kind-registry >/dev/null 2>&1 || stop "run tests/cluster/image.sh first: it makes the registry, and crane"
    everything >"$before"
    ;;
esac
# shellcheck disable=SC2329
end() {
    code=$?
    trap - EXIT
    if [ -n "${KEEP:-}" ]; then say "Kept. Remove it with: tests/agentgateway/scale.sh --remove"; else remove; fi
    finish
    exit "$code"
}
trap end EXIT
trap 'exit 130' INT TERM

mkdir -p "$DIR/results"
exec > >(tee "$DIR/results/gateway-scale-$(date -u +%Y%m%d-%H%M%S).txt") 2>&1
say "Copies of the gateway, commit $(git rev-parse --short HEAD)$(git diff --quiet HEAD || echo ' with changes')"

# --- the test's own binary, as tests/two-customers/run.sh does it: without Docker ---
"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
started+=($!)
for i in {1..30}; do
    if curl -q -fs http://localhost:5001/v2/ >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer: $(cat "$WORK/forward")"
    sleep 1
done
export DOCKER_CONFIG=$WORK/docker
mkdir -p "$DOCKER_CONFIG" "$WORK/try"
(cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -trimpath -o "$WORK/try/program" ./drivers/gateways/agentgateway/try)
chmod 755 "$WORK/try/program"
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/try" -cf "$WORK/try.tar" program
IMAGE=$("$DIR/bin/crane" append --platform linux/amd64 --base "$(sed -n 's/^FROM \(gcr.io[^ ]*\)$/\1/p' src/controller/Dockerfile)" --new_layer "$WORK/try.tar" --new_tag localhost:5001/gateway-scale:base 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
IMAGE=$("$DIR/bin/crane" mutate --entrypoint /program,-test.v,-test.timeout=40m --tag localhost:5001/gateway-scale:1 "$IMAGE" 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"

if [ "$mode" != --steps ]; then
    say "Installing, $(date -u +%T)"
    k create namespace lt-run >/dev/null
    k label namespace lt-run $mark >/dev/null
    k apply --server-side --force-conflicts -f "$gateway_api" >/dev/null
    helm upgrade -i agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --create-namespace --namespace agentgateway-system --version $AGENTGATEWAY >/dev/null
    helm upgrade -i agentgateway oci://cr.agentgateway.dev/charts/agentgateway --namespace agentgateway-system --version $AGENTGATEWAY --wait >/dev/null
    openssl rand -hex 16 | tr -d '\n' >"$WORK/model-key" # made up for this run, and never printed
    for n in acme globex loopstrata-gateways lt-metrics; do k create namespace $n >/dev/null; done
    k apply "${policies[@]}" >/dev/null
    for n in lt-run loopstrata-system; do k -n $n create secret generic model-key --from-file=key="$WORK/model-key" >/dev/null; done
    { standin lt-run issuer standin-issuer; standin lt-run model standin-model; standin acme orders standin-mcp; standin acme stock standin-mcp; standin acme slow standin-hangs; standin acme books standin-api; standin globex orders standin-mcp; } | k apply -f - >/dev/null
    k apply -f "$install" >/dev/null
    # The autoscaler's numbers come from here. An installation has its own Prometheus and adapter.
    k apply -f tests/agentgateway/metrics.yaml >/dev/null
    for n in lt-run acme globex; do k wait --for=condition=Ready pod --all -n $n --timeout=180s >/dev/null; done
    for n in prometheus adapter; do k -n lt-metrics rollout status deployment/$n --timeout=180s >/dev/null; done
else
    # The two stand-ins that answer the long calls. The others keep the earlier image.
    k -n lt-run delete pod model >/dev/null
    k -n acme delete pod orders >/dev/null
    { standin lt-run model standin-model; standin acme orders standin-mcp; } | k apply -f - >/dev/null
    k -n lt-run wait --for=condition=Ready pod/model --timeout=120s >/dev/null
    k -n acme wait --for=condition=Ready pod/orders --timeout=120s >/dev/null
    k apply -f "$install" -f tests/agentgateway/metrics.yaml >/dev/null
fi
gateway_ready
say "agentgateway $AGENTGATEWAY, Gateway API $GATEWAY_API, Kubernetes $(k get --raw /version | jq -r .gitVersion), $(k get nodes -o name | wc -l | tr -d ' ') nodes, $(date -u +%FT%TZ)"

settled() { # waits until the Gateway's Deployment has replaced its copies, and the old ones are gone
    sleep 5
    k -n loopstrata-gateways rollout status deployment/gateway --timeout=600s >/dev/null
    for _ in $(seq 450); do # the autoscaler takes one copy a minute away, after 5 minutes
        [ "$(k -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway -o name | wc -l)" -eq 2 ] && return
        sleep 2
    done
    stop "the Gateway hasn't two copies"
}
memory_of() { k get --raw "/api/v1/nodes/$(k -n loopstrata-gateways get pod "$1" -o jsonpath='{.spec.nodeName}')/proxy/stats/summary" | jq -r --arg p "$1" '.pods[] | select(.podRef.name == $p) | .containers[0].memory.workingSetBytes / 1048576 | floor'; }
step() { # step <name of the row> <the test's step>: runs it as the controller's service account, and does what its lines NOW ask
    local name=try-$1 line phase
    say "--- $1, $(date -u +%T)"
    k -n loopstrata-system delete pod "$name" --ignore-not-found >/dev/null
    k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $name, namespace: loopstrata-system }
spec:
  serviceAccountName: controller
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      args: ["-test.run=TestWithARealAgentgateway"]
      env: [{ name: AGENTGATEWAY_TRY, value: $2 }, { name: SMALL_IMAGE, value: "$SMALL" }, { name: MODEL_KEY, valueFrom: { secretKeyRef: { name: model-key, key: key } } }]
YAML
    k -n loopstrata-system wait --for=jsonpath='{.status.phase}'=Running "pod/$name" --timeout=90s >/dev/null || true
    while read -r line; do
        case $line in
        "NOW stop "*) k -n loopstrata-gateways delete pod "${line#NOW stop }" --wait=false >/dev/null ;;
        "NOW read "*)
            set -- ${line#NOW read }
            sleep 30 # the node's numbers are some seconds old
            say "RESULT | Memory of a copy, $2 | $(memory_of "$1") MiB |"
            ;;
        *) say "$line" ;;
        esac
    done < <(k -n loopstrata-system logs -f "pod/$name")
    for _ in $(seq 30); do
        phase=$(k -n loopstrata-system get pod "$name" -o jsonpath='{.status.phase}')
        [ "$phase" = Succeeded ] || [ "$phase" = Failed ] && break
        sleep 1
    done
    say "step $name: $phase"
}

settled
last=
for s in ${STEPS:-default drain scale sizes memory}; do
    [ -z "$last" ] || settled
    last=$s
    case $s in
    default) # agentgateway's own time to stop, for comparison
        k -n loopstrata-gateways patch agentgatewayparameters gateway --type=json -p '[{"op":"remove","path":"/spec/shutdown"}]' >/dev/null
        settled
        step default drain
        k apply -f "$install" >/dev/null
        ;;
    drain | scale | sizes | memory) step $s $s ;;
    *) stop "no such step: $s" ;;
    esac
done
