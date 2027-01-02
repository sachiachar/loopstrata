#!/usr/bin/env bash
# Runs the controller with two customers on the throwaway cluster of tests/cluster: with a real Keycloak, agentgateway, Langfuse and Substrate.
# README.md here says what it tries.
#   run.sh            install, run every step, and remove all of it again
#   run.sh --check    only say whether it could run. It changes nothing
#   run.sh --steps    run STEPS again on what KEEP=1 left, with new images of our programs. It leaves everything there
#   run.sh --remove   only remove what an earlier run left
# KEEP=1 leaves everything there. STEPS="rights traces" runs only these steps.
# It never makes or deletes a cluster, and it doesn't install Substrate: run CONTROLLER=1 tests/cluster/install.sh first.
export -n LINODE_TOKEN
. "$(dirname "$0")/../cluster/lib.sh"
cd "$REPO"
mode=${1-}
case $mode in '' | --check | --steps | --remove) ;; *) stop "run.sh [--check | --steps | --remove]" ;; esac
lock
need_cluster
need go helm openssl
# gateway.sh calls these by their names. Each may only see the test cluster.
kubectl() { k "$@"; }
helm() { command helm --kubeconfig "$KUBE" "$@"; }
export HELM_CACHE_HOME=$WORK/helm HELM_CONFIG_HOME=$WORK/helm HELM_DATA_HOME=$WORK/helm
PULL=IfNotPresent
. tests/agentgateway/gateway.sh
KEYCLOAK=quay.io/keycloak/keycloak:26.8.4
LANGFUSE=4.101.0                            # tests/langfuse/cluster.yaml has it too
gateway_api=https://github.com/kubernetes-sigs/gateway-api/releases/download/$GATEWAY_API/standard-install.yaml
orgs="acme globex"
# lt-run is the last: its label says that the others are this script's too.
namespaces="acme globex loopstrata-gateways loopstrata-gateways-openapi loopstrata-system loopstrata-proxy loopstrata-broker lt-workers argocd lt-langfuse agentgateway-system lt-run"
mark=loopstrata.org/test=two-customers
policies=(policies/controller-rights.yaml policies/controller.yaml policies/controller-agentgateway.yaml policies/controller-openapi.yaml policies/git.yaml policies/holds.yaml policies/controller-substrate.yaml policies/agent-proxy-rights.yaml policies/identity-broker-rights.yaml)

# What the cluster was before, for the end: also for --remove, after KEEP=1. It has no secret.
before=$DIR/two-customers-before.txt list=$DIR/two-customers-list.json
policy=k8s-credential-provider-namespace-policy # which Org's sandboxes may use which Secrets. The controller adds each Org
# Everything in the cluster that isn't in a namespace of its own, and the namespaces. Before and after, it must be the same.
everything() {
    k get namespaces,customresourcedefinitions,clusterroles,clusterrolebindings,validatingadmissionpolicies,validatingadmissionpolicybindings,validatingwebhookconfigurations,mutatingwebhookconfigurations,apiservices,priorityclasses,persistentvolumes -o name | sort
    k -n ate-system get roles,rolebindings,configmaps,secrets,deployments -o name | sort
    k -n kube-system get roles,rolebindings -o name | sort
    k -n ate-system get deployments atenet-router atenet-egress -o json | jq -r '.items[] | .metadata.name as $n | .spec.template.spec.containers[] | "\($n) \(.name): \(.args // [] | sort | join(" "))"'
}

# --- before anything changes ---

there=$(for n in $namespaces; do k get namespace "$n" --ignore-not-found -o name; done
    k get customresourcedefinitions,validatingadmissionpolicies,clusterroles,clusterrolebindings -o name | grep -E 'loopstrata\.org|loopstrata-|agentgateway|gateway\.networking\.k8s\.io|/lt-' || true)
if [ "$mode" = --steps ]; then
    [ -n "$(k get namespace -l $mark -o name)" ] && [ -s "$before" ] || stop "nothing is installed. Run it with KEEP=1 first"
    KEEP=1
elif [ "$mode" != --remove ]; then
    [ -z "$there" ] || stop "the cluster has some of what this installs. If an earlier run left it, run it with --remove. It could also be somebody else's:
$there"
    [ -x "$DIR/bin/crane" ] && k -n ate-system get deployment kind-registry >/dev/null 2>&1 || stop "run tests/cluster/image.sh first: it makes the registry, and crane"
    k -n ate-system get deployment k8s-credential-provider >/dev/null 2>&1 || stop "Substrate has no credential provider. Run CONTROLLER=1 tests/cluster/install.sh"
    say "The cluster $(state .name), Kubernetes $(k get --raw /version | jq -r .gitVersion)"
    # Langfuse and its stores need about 4 GB, and the rest about 2. What pods ask for isn't what they use, so this only shows it.
    k get pods -A -o json | jq -r '[.items[] | select(.status.phase == "Running" and (.metadata.namespace | IN("ate-system", "kube-system", "otel-system", "podcertificate-controller-system") | not)) | "\(.metadata.namespace)/\(.metadata.name)"] | if length > 0 then "Other pods run here, perhaps of another test: \(join(", "))" else "No other test runs here" end'
    k describe nodes | grep -E '^Name:|^  (cpu|memory) '
    if [ "$mode" = --check ]; then exit 0; fi
fi

# --- at the end ---

empty() { # empty <space>: deletes an Org's space in Substrate, with the sandboxes and templates in it. A sandbox that runs must be suspended first
    local kind one
    for kind in actor actor-template; do
        "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" get "${kind}s" -a "$1" -o json </dev/null 2>/dev/null | jq -r '.. | objects | .metadata? // empty | .name // empty' | sort -u | while read -r one; do
            if [ $kind = actor ]; then "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" suspend actor "$one" -a "$1" --mode=sync </dev/null >/dev/null 2>&1; fi
            "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" delete $kind "$one" -a "$1" </dev/null >/dev/null 2>&1 ||
                { sleep 2; "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" delete $kind "$one" -a "$1" </dev/null >/dev/null 2>&1; }
        done
    done
    "$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" delete atespace "$1" </dev/null >/dev/null 2>&1
}
remove() { # nothing here may stop it: what's left must be shown
    set +e
    say "Removing it, $(date -u +%T)"
    local n org
    if k get customresourcedefinition orgs.loopstrata.org >/dev/null 2>&1; then
        for org in $orgs; do k get org "$org" -o jsonpath='{.status.scopes.sandboxes}{"\n"}' 2>/dev/null; done >"$WORK/spaces"
    fi
    # The controller first, so that it makes nothing again. Then the policies, which would refuse what follows.
    k -n loopstrata-system delete deployment controller --ignore-not-found --timeout=120s >/dev/null 2>&1
    k delete -f policies/controller.yaml -f policies/git.yaml -f policies/holds.yaml --ignore-not-found >/dev/null 2>&1
    # Nobody is left to clean up, so the finalizers go by hand. What they'd have removed goes below.
    for kind in agents accesspolicies tools; do
        k get "$kind.loopstrata.org" -A -o jsonpath='{range .items[*]}{.metadata.namespace}{" "}{.metadata.name}{"\n"}{end}' 2>/dev/null | while read -r n one; do
            k -n "$n" patch "$kind.loopstrata.org" "$one" --type=merge -p '{"metadata":{"finalizers":null}}' </dev/null >/dev/null 2>&1
        done
    done
    k get orgs.loopstrata.org -o name 2>/dev/null | while read -r one; do # an Org has no namespace
        k patch "$one" --type=merge -p '{"metadata":{"finalizers":null}}' </dev/null >/dev/null 2>&1
    done
    k delete -f crds/ --ignore-not-found --timeout=120s >/dev/null 2>&1
    helm uninstall agentgateway --namespace agentgateway-system >/dev/null 2>&1
    helm uninstall agentgateway-crds --namespace agentgateway-system >/dev/null 2>&1
    for n in ${namespaces% lt-run}; do k delete namespace "$n" --ignore-not-found --wait=false >/dev/null 2>&1; done
    for n in ${namespaces% lt-run}; do k wait --for=delete "namespace/$n" --timeout=180s >/dev/null 2>&1; done
    k delete -f "$gateway_api" --ignore-not-found --timeout=120s >/dev/null 2>&1
    k delete -f policies/controller-rights.yaml -f policies/controller-agentgateway.yaml -f policies/controller-openapi.yaml -f policies/controller-substrate.yaml -f policies/agent-proxy-rights.yaml -f policies/identity-broker-rights.yaml --ignore-not-found >/dev/null 2>&1
    k delete clusterrolebinding lt-admins --ignore-not-found >/dev/null 2>&1
    if [ -s "$WORK/spaces" ]; then
        grep . "$WORK/spaces" | while read -r n; do empty "$n" || say "LEFT  the space $n in Substrate"; done
    fi
    if [ -z "$(for n in ${namespaces% lt-run}; do k get namespace "$n" --ignore-not-found -o name; done)" ]; then
        k delete namespace lt-run --ignore-not-found --timeout=180s >/dev/null 2>&1
    else
        say "LEFT  a namespace isn't gone yet, so lt-run stays too. Run --remove again"
    fi
    if [ -n "$(k -n ate-system get configmap lt-egress-roots --ignore-not-found -o name)" ]; then
        if CONTROLLER=1 ate_setup deploy atenet --ingress-allowed-spiffe-ids $ROUTER_CLIENT >"$WORK/atenet" 2>&1; then k -n ate-system delete configmap lt-egress-roots >/dev/null
        else say "LEFT  Substrate's gateways trust this test's authority and let agent-proxy in: $(tail -3 "$WORK/atenet")"; fi
    fi
    if [ -s "$list" ]; then k -n ate-system patch configmap $policy --type=merge --patch-file="$list" >/dev/null 2>&1 || say "LEFT  entries of the Orgs in the ConfigMap $policy"; fi
    if [ -s "$before" ]; then
        everything >"$WORK/after"
        if diff "$before" "$WORK/after" >"$WORK/left"; then
            say "Nothing is left, but the images in the cluster's registry"
            rm -f "$before" "$list"
        else
            say "LEFT  what differs from before (< gone, > new):"
            cat "$WORK/left"
        fi
    fi
}
if [ "$mode" = --remove ]; then
    [ -n "$(k get namespace -l $mark -o name)" ] || stop "the cluster has no namespace with the label $mark, so nothing shows that an earlier run left the rest. It removes nothing${there:+. It has:
$there}"
    remove
    exit 0
fi
if [ "$mode" != --steps ]; then
    everything >"$before"
    k -n ate-system get configmap $policy -o json | jq '{data, binaryData}' >"$list"
fi
# shellcheck disable=SC2329
end() {
    code=$?
    trap - EXIT
    if [ -n "${KEEP:-}" ]; then say "Kept. Remove it with: tests/two-customers/run.sh --remove"; else remove; fi
    finish
    exit "$code"
}
trap end EXIT
trap 'exit 130' INT TERM

mkdir -p "$DIR/results"
log=$DIR/results/two-customers-$(date -u +%Y%m%d-%H%M%S).txt
exec > >(tee "$log") 2>&1
say "Two customers, $(date -u +%FT%TZ), commit $(git rev-parse --short HEAD)$(git diff --quiet HEAD || echo ' with changes')"
say "Keycloak ${KEYCLOAK##*:}, agentgateway $AGENTGATEWAY, Gateway API $GATEWAY_API, Langfuse $LANGFUSE, Substrate $SUBSTRATE"

# --- the images: our four programs, the test agent, and the test's own binary. As driver.sh does it, without Docker ---

"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
started+=($!)
for i in {1..30}; do
    if curl -q -fs http://localhost:5001/v2/ >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer: $(cat "$WORK/forward")"
    sleep 1
done
export DOCKER_CONFIG=$WORK/docker           # your own registries' passwords stay out of this
mkdir -p "$DOCKER_CONFIG" "$WORK"/{controller,reader,try,proxy,broker,agent}
export CGO_ENABLED=0
(cd src/controller && export GOOS=linux GOARCH=amd64 && go build -trimpath -o "$WORK/controller/program" ./cmd/controller &&
    go build -trimpath -o "$WORK/reader/program" ./cmd/reader &&
    go test -c -trimpath -o "$WORK/try/program" ./drivers/gateways/agentgateway/try)
(cd src/proxy && GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/proxy/program" ./cmd/agent-proxy)
(cd src/broker && GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/broker/program" ./cmd/identity-broker)
(cd tests/two-customers/agent && GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/agent/program" .)
publish() { # publish <name>: sets $image
    chmod 755 "$WORK/$1/program"
    COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/$1" -cf "$WORK/$1.tar" program
    # The base of src/controller/Dockerfile.
    image=$("$DIR/bin/crane" append --platform linux/amd64 --base "$(sed -n 's/^FROM \(gcr.io[^ ]*\)$/\1/p' src/controller/Dockerfile)" --new_layer "$WORK/$1.tar" --new_tag "localhost:5001/two-customers-$1:base" 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
    image=$("$DIR/bin/crane" mutate --entrypoint /program --tag "localhost:5001/two-customers-$1:1" "$image" 2>"$WORK/crane") || stop "crane: $(tail -3 "$WORK/crane")"
    [[ $image =~ ^localhost:5001/two-customers-$1@sha256:[0-9a-f]{64}$ ]] || stop "crane gave no digest: $image"
}
publish try
IMAGE=$image
publish agent
AGENT_IMAGE=$image
publish controller
CONTROLLER=$image
publish reader
READER=$image
publish proxy
PROXY_IMAGE=$image
publish broker
BROKER_IMAGE=$image
argo() { k --as=system:serviceaccount:argocd:argocd-application-controller apply -f - >/dev/null; }
install() { # its text isn't indented, for what goes to kubectl as it stands
# --- the products ---

say "Installing the products, $(date -u +%T)"
k create namespace lt-run >/dev/null
k label namespace lt-run $mark >/dev/null
k apply --server-side --force-conflicts -f "$gateway_api" >/dev/null
helm upgrade -i agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --create-namespace --namespace agentgateway-system --version $AGENTGATEWAY >/dev/null
helm upgrade -i agentgateway oci://cr.agentgateway.dev/charts/agentgateway --namespace agentgateway-system --version $AGENTGATEWAY --wait >/dev/null

# Made up for this run, and never printed.
for s in model-key keycloak-admin controller-secret client-secret stores; do openssl rand -hex 16 | tr -d '\n' >"$WORK/$s"; done
printf 'Aa1-%s' "$(openssl rand -hex 16)" >"$WORK/langfuse-admin"
for n in lt-langfuse argocd loopstrata-gateways; do k create namespace $n >/dev/null; done
k -n lt-run create secret generic model-key --from-file=key="$WORK/model-key" >/dev/null
k -n lt-run create secret generic run --from-file=keycloak-admin="$WORK/keycloak-admin" --from-file=client-secret="$WORK/client-secret" --from-file=langfuse-admin="$WORK/langfuse-admin" >/dev/null
printf 'STORES=%s\nENCRYPTION=%s\nADMIN=%s\nNEXTAUTH_URL=http://web.lt-langfuse.svc.cluster.local:3000\n' "$(cat "$WORK/stores")" "$(openssl rand -hex 32)" "$(cat "$WORK/langfuse-admin")" |
    k -n lt-langfuse create secret generic values --from-env-file=/dev/stdin >/dev/null
k -n lt-langfuse apply -f tests/langfuse/cluster.yaml >/dev/null

# Keycloak, in its development mode, over http: the API takes http for a Service in the cluster.
{
    standin lt-run model standin-model
    cat <<YAML
apiVersion: v1
kind: Pod
metadata: { name: keycloak, namespace: lt-run, labels: { app: keycloak } }
spec:
  containers:
    - name: keycloak
      image: $KEYCLOAK
      args: [start-dev]
      env:
        - { name: KC_BOOTSTRAP_ADMIN_USERNAME, value: root }
        - { name: KC_BOOTSTRAP_ADMIN_PASSWORD, valueFrom: { secretKeyRef: { name: run, key: keycloak-admin } } }
        - { name: KC_CLI_PASSWORD, valueFrom: { secretKeyRef: { name: run, key: keycloak-admin } } }
      resources: { limits: { memory: 1Gi } }
      readinessProbe: { httpGet: { path: /realms/master, port: 8080 }, periodSeconds: 2, failureThreshold: 90 }
---
apiVersion: v1
kind: Service
metadata: { name: keycloak, namespace: lt-run }
spec: { selector: { app: keycloak }, ports: [{ port: 8080 }] }
YAML
} | k apply -f - >/dev/null
make_gateway

# What a cluster admin installs: our kinds, the admission policies and the controller's rights.
k apply --server-side -f crds/ >/dev/null
k wait --for=condition=Established -f crds/ --timeout=60s >/dev/null
for p in "${policies[@]}"; do k apply -f "$p" >/dev/null; done
# What the file asks the operator for. A small gateway is one pod, and the old and the new ones run together for a moment.
k -n loopstrata-gateways-openapi create quota small-gateways --hard=pods=40 >/dev/null
# The test's own accounts.
k apply -f - >/dev/null <<'YAML'
apiVersion: v1
kind: ServiceAccount
metadata: { name: argocd-application-controller, namespace: argocd }
---
apiVersion: v1
kind: ServiceAccount
metadata: { name: runner, namespace: lt-run }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: lt-admins }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin }
subjects:
  - { kind: ServiceAccount, name: argocd-application-controller, namespace: argocd }
  - { kind: ServiceAccount, name: runner, namespace: lt-run }
YAML
k wait --for=condition=Ready pod --all -n lt-run --timeout=300s >/dev/null
gateway_ready
for d in postgres clickhouse redis minio worker; do k -n lt-langfuse rollout status "deployment/$d" --timeout=600s >/dev/null; done

# The controller's client in Keycloak, as the skill driver-keycloak says.
kc() { k -n lt-run exec -i keycloak -- /opt/keycloak/bin/kcadm.sh "$@"; }
kc config credentials --server http://localhost:8080 --realm master --user root >/dev/null 2>&1
client=$(kc create clients -r master -i -f - <<JSON
{"clientId": "loopstrata-controller", "secret": "$(cat "$WORK/controller-secret")", "publicClient": false, "serviceAccountsEnabled": true,
 "standardFlowEnabled": false, "directAccessGrantsEnabled": false, "attributes": {"client.use.lightweight.access.token.enabled": "true"}}
JSON
)
kc add-roles -r master --uusername service-account-loopstrata-controller --rolename create-realm
scope=$(kc get client-scopes -r master --fields id,name --format csv --noquotes | sed -n 's/,kc-admin-api$//p')
kc update "clients/$client/default-client-scopes/$scope" -r master

# --- agent-proxy and the identity broker, as their deployment.yaml has them ---

# A private authority signs both servers' certificates, and another one the edge's. Neither key leaves this computer.
BROKER=identity-broker.loopstrata-broker.svc.cluster.local EDGE=agents.example.net
(
    cd "$WORK"
    for a in ca edge-authority; do openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj "/CN=two-customers $a" -addext keyUsage=critical,keyCertSign -keyout $a.key -out $a.crt 2>/dev/null; done
    certificate() { # certificate <file> <name> <authority> <use>
        openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$1" -keyout "$1.key" -out "$1.csr" 2>/dev/null
        openssl x509 -req -in "$1.csr" -CA "$3.crt" -CAkey "$3.key" -CAcreateserial -days 2 -extfile <(printf 'subjectAltName=DNS:%s\nextendedKeyUsage=%s\n' "$2" "$4") -out "$1.crt" 2>/dev/null
    }
    certificate tls $BROKER ca serverAuth
    certificate host $EDGE ca serverAuth
    certificate edge $EDGE edge-authority clientAuth
    openssl genpkey -algorithm x25519 -out broker.key 2>/dev/null
    openssl pkey -in broker.key -pubout -out broker.pub
    openssl genpkey -algorithm ed25519 -out signing.key 2>/dev/null
    openssl pkey -in signing.key -pubout -out signing.pub
    openssl rand -hex 32 >context.key
)
from() { local f; for f in "$@"; do printf -- '--from-file=%s\n' "$WORK/$f"; done; }
# shellcheck disable=SC2046
{
    k -n loopstrata-broker create secret generic identity-broker $(from tls.crt tls.key broker.key signing.pub)
    k -n loopstrata-proxy create secret generic agent-proxy $(from host.crt host.key edge-authority.crt broker.pub signing.key context.key)
    k -n lt-run create secret generic edge $(from ca.crt edge.crt edge.key)
} >/dev/null
# With the longest request at a minute, a sandbox that must go goes sooner. One user asks more than a person would.
manifest() { # manifest <file> <image> [flag]...
    k create --dry-run=client -o json -f "$1" | jq -s --arg i "$2" '
        [.[] | (.items // [.])[] | if .kind == "Deployment" then .spec.template.spec.containers[0] |= (.image = $i | .args = [.args[] | select(startswith("--host=") | not)] + $ARGS.positional) else . end]
        | {apiVersion: "v1", kind: "List", items: .}' --args -- "${@:3}" | k apply -f - >/dev/null
}
manifest src/broker/deployment.yaml "$BROKER_IMAGE" --longest-request=1m
manifest src/proxy/deployment.yaml "$PROXY_IMAGE" --longest-request=1m --host=$EDGE --per-user-minute=100000
# Substrate's egress gateway must trust the broker's certificate, and its router must let agent-proxy in. Both are set back at the end.
k -n ate-system exec deployment/atenet-egress -c envoy -- cat /etc/ssl/certs/ca-certificates.crt >"$WORK/roots.crt"
grep -q BEGIN "$WORK/roots.crt" || stop "the egress gateway's public authorities can't be read"
cat "$WORK/roots.crt" "$WORK/ca.crt" >"$WORK/egress-roots.crt"
k -n ate-system create configmap lt-egress-roots --from-file=ca.crt="$WORK/egress-roots.crt" >/dev/null
CONTROLLER=1 ate_setup deploy atenet --ingress-allowed-spiffe-ids "$ROUTER_CLIENT,spiffe://cluster.local/ns/loopstrata-proxy/sa/agent-proxy" --egress-upstream-ca-bundle-configmap=lt-egress-roots >"$WORK/atenet" 2>&1 || stop "ate-setup: $(tail -5 "$WORK/atenet")"
# Where the sandboxes run.
find_worker
k create namespace lt-workers >/dev/null
k apply -f - >/dev/null <<YAML
apiVersion: ate.dev/v1
kind: WorkerPool
metadata: { name: agents, namespace: lt-workers }
spec: { replicas: 2, workerImage: "$worker", sandboxClasses: [{ name: gvisor }] }
YAML

# --- the controller, and what people write ---

gateway=gateway.loopstrata-gateways.svc.cluster.local
secret() { # secret <name> <hosts> <--from-file>...
    local name=$1 hosts=$2
    shift 2
    k -n loopstrata-system create secret generic "$name" "$@" --dry-run=client -o json |
        k annotate --local -f - "loopstrata.org/hosts=$hosts" -o json | k create -f - >/dev/null
}
printf loopstrata-controller >"$WORK/controller-id"
secret login keycloak.lt-run.svc.cluster.local --from-file=client-id="$WORK/controller-id" --from-file=client-secret="$WORK/controller-secret"
secret in-house "model.lt-run.svc.cluster.local,$gateway" --from-file=api-key="$WORK/model-key"

# The controller and the reader as src/controller/deployment.yaml has them, with these images. The reader must refuse the cluster's own public
# addresses: the nodes' and the API server's. So must its NetworkPolicy.
server=$(k config view --minify -o jsonpath='{.clusters[0].cluster.server}')
own=$({
    k get nodes -o json | jq -r '.items[].status.addresses[] | select(.type == "ExternalIP") | .address'
    curl -q -sk --max-time 20 -o /dev/null -w '%{remote_ip}\n' "$server"
} | sort -u | jq -Rn '[inputs | select(. != "") | . + (if contains(":") then "/128" else "/32" end)]')
[ "$(jq length <<<"$own")" -ge 2 ] || stop "the nodes' and the API server's addresses can't be found, which the reader must refuse"
k create --dry-run=client -o json -f src/controller/deployment.yaml | jq -s --arg c "$CONTROLLER" --arg r "$READER" --arg b $BROKER --arg e $EDGE --argjson own "$own" '
    [.[] | (.items // [.])[]
     | if .kind == "Deployment" then .spec.template.spec.containers[0] |= (.image = if .name == "reader" then $r else $c end
             | .args |= map(if startswith("--also-refuse=") then "--also-refuse=" + ($own | join(","))
                 elif startswith("--identity-broker=") then "--identity-broker=https://" + $b
                 elif startswith("--agent-proxy=") then "--agent-proxy=" + $e else . end)
             | if .name == "controller" then .args += ["--longest-request=1m"] else . end)
       elif .kind == "NetworkPolicy" and .metadata.name == "reader" then
         .spec.egress[].to[] |= (if .ipBlock then (.ipBlock.cidr | contains(":")) as $six | .ipBlock.except += [$own[] | select(contains(":") == $six)] else . end)
       else . end] | {apiVersion: "v1", kind: "List", items: .}' | k apply -f - >/dev/null
k -n loopstrata-system rollout status deployment/reader --timeout=180s >/dev/null
k -n loopstrata-system rollout status deployment/controller --timeout=180s >/dev/null

line() { # line <org>: the Service that says how long a sandbox's connections stayed open
    cat <<YAML
apiVersion: v1
kind: Pod
metadata: { name: line, namespace: $1, labels: { app: line } }
spec: { containers: [{ name: line, image: "$AGENT_IMAGE", args: [lines], readinessProbe: { tcpSocket: { port: 9000 }, periodSeconds: 1 } }] }
---
apiVersion: v1
kind: Service
metadata: { name: line, namespace: $1 }
spec: { selector: { app: line }, ports: [{ port: 9000 }] }
---
YAML
}
# As Argo CD applies it: first the Platform, its Models and the Orgs. Then what's in each Org's namespace, once that's there.
{
    cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: Platform
metadata: { name: default }
spec:
  providers:
    login: { driver: keycloak, url: "http://keycloak.lt-run.svc.cluster.local:8080", credential: { name: login } }
    agw: { driver: agentgateway, url: "http://$gateway", config: { openapi: { namespace: loopstrata-gateways-openapi, image: "$SMALL" } } }
    in-house: { driver: openai-compatible, url: "http://model.lt-run.svc.cluster.local:9000/v1", credential: { name: in-house } }
  use: { identity: login, models: agw, tools: agw }
YAML
    for n in 1 2 3; do printf -- '---\napiVersion: loopstrata.org/v1alpha1\nkind: Model\nmetadata: { name: m%s }\nspec: { provider: in-house, upstream: made-up-%s }\n' $n $n; done
    for org in $orgs; do printf -- '---\napiVersion: loopstrata.org/v1alpha1\nkind: Org\nmetadata: { name: %s }\nspec: { roles: [customer, support], traces: { driver: langfuse, url: "http://web.lt-langfuse.svc.cluster.local:3000", credential: { name: traces-%s } } }\n' $org $org; done
} | argo
for org in $orgs; do
    for i in {1..90}; do
        if k get rolebinding loopstrata -n $org >/dev/null 2>&1; then break; fi
        [ "$i" -lt 90 ] || stop "the controller didn't make the namespace of $org: $(k get org $org -o json | jq -c '[.status.conditions[]? | {type, status, reason}]')"
        sleep 1
    done
    # Its API and its MCP server. The policy waits a minute at most for what a Tool has behind it, so these come first.
    { standin "$org" orders standin-api; standin "$org" stock standin-stock; line "$org"; } | k apply -f - >/dev/null
    k -n "$org" wait --for=condition=Ready pod/orders pod/stock pod/line --timeout=120s >/dev/null
    if [ $org = acme ]; then a="m1, m2, m3" b=m2 may="orders.get_order, orders.refund, stock.get_stock, stock.order_stock, stock-old.get_stock, stock-old.order_stock" may_b="orders.get_order, stock.get_stock, stock-old.get_stock"
    else a=m1 b='' may="orders.get_order, stock.get_stock, stock-old.get_stock" may_b=''; fi
    {
        for name in a b; do
            cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: Agent
metadata: { name: $name, namespace: $org }
spec:
  archetype: service
  image: "$AGENT_IMAGE"
  port: 8080
  resources: { cpu: 250m, memory: 256Mi }
---
YAML
            # Agent a neither asks for it nor gets it here. The steps `taken` and `hold` change that.
            if [ $org-$name = acme-a ]; then printf 'apiVersion: loopstrata.org/v1alpha1\nkind: EgressProfile\nmetadata: { name: lines }\nspec: { internal: true, rules: [{ http: { hosts: [line.acme.svc.cluster.local], ports: [9000] } }] }\n---\n'; fi
        done
        cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: Tool
metadata: { name: orders, namespace: $org }
spec:
  description: Orders and refunds.
  backend: { openapi: { url: "http://orders.$org.svc.cluster.local:9000/openapi.json" } }
  actsAs: user
  operations: { get_order: { effect: read }, refund: { effect: irreversible } }
---
YAML
        # An MCP server's address for each form of the protocol. two_mcp_test.go has the same words.
        for name in stock stock-old; do
            if [ $name = stock ]; then path=new; else path=old; fi
            cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: Tool
metadata: { name: $name, namespace: $org }
spec:
  description: Stock and orders.
  backend: { mcp: { url: "http://stock.$org.svc.cluster.local:9000/$path" } }
  actsAs: user
  operations:
    get_stock: { effect: read, description: "Says how much is in stock. \\"Now\\" <only>, \\\\ é 😀\\nOne article at a time." }
    order_stock: { effect: irreversible }
---
YAML
        done
        cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: AccessPolicy
metadata: { name: default, namespace: $org }
spec:
  roles: { orders.get_order: [customer, support], orders.refund: [support], stock.get_stock: [customer, support], stock.order_stock: [support], stock-old.get_stock: [customer, support], stock-old.order_stock: [support] }
  agents: { a: { models: [$a], tools: [$may] }, b: { models: [$b], tools: [$may_b] } }
YAML
    } | argo
done

# Langfuse makes the project of its settings at each start, if it isn't there. The id has the Org's uid: the driver asks for that.
for org in $orgs; do
    project=$org-$(k get org $org -o jsonpath='{.metadata.uid}')
    k -n lt-langfuse set env deployment/web "LANGFUSE_INIT_ORG_ID=$project" "LANGFUSE_INIT_PROJECT_ID=$project" >/dev/null
    k -n lt-langfuse scale deployment/web --replicas=1 >/dev/null
    k -n lt-langfuse rollout status deployment/web --timeout=600s >/dev/null
done
say "Installed, $(date -u +%T)"
}
if [ "$mode" != --steps ]; then install; else
    k -n loopstrata-system set image deployment/controller controller="$CONTROLLER" >/dev/null
    k -n loopstrata-system set image deployment/reader reader="$READER" >/dev/null
    k -n loopstrata-proxy set image deployment/agent-proxy agent-proxy="$PROXY_IMAGE" >/dev/null
    k -n loopstrata-broker set image deployment/identity-broker identity-broker="$BROKER_IMAGE" >/dev/null
    for d in loopstrata-system/controller loopstrata-system/reader loopstrata-proxy/agent-proxy loopstrata-broker/identity-broker; do k -n "${d%/*}" rollout status "deployment/${d#*/}" --timeout=300s >/dev/null; done
    for org in $orgs; do for name in a b; do k -n "$org" get agent $name -o json | jq --arg i "$AGENT_IMAGE" '{apiVersion, kind, metadata: (.metadata | {name, namespace}), spec: (.spec | .image = $i)}' | argo; done; done
fi

# --- the steps ---

failed=
step() { # step <name> [pod]: runs one step in a pod, and prints what it found
    local name=two-$1 phase=
    k -n lt-run delete pod "$name" --ignore-not-found >/dev/null
    k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $name, namespace: lt-run }
spec:
  serviceAccountName: runner
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      args: ["-test.v", "-test.timeout=40m", "-test.run=TestTwoCustomers"]
      env:
        - { name: AGENTGATEWAY_TRY, value: $name }
        - { name: CUT_POD, value: "${2:-}" }
        - { name: IMAGE, value: "$IMAGE" }
        - { name: KEYCLOAK_ADMIN_PASSWORD, valueFrom: { secretKeyRef: { name: run, key: keycloak-admin } } }
        - { name: LANGFUSE_ADMIN, valueFrom: { secretKeyRef: { name: run, key: langfuse-admin } } }
        - { name: CLIENT_SECRET, valueFrom: { secretKeyRef: { name: run, key: client-secret } } }
        - { name: MODEL_KEY, valueFrom: { secretKeyRef: { name: model-key, key: key } } }
        - { name: TEST_CA, valueFrom: { secretKeyRef: { name: edge, key: ca.crt } } }
        - { name: EDGE_CERTIFICATE, valueFrom: { secretKeyRef: { name: edge, key: edge.crt } } }
        - { name: EDGE_KEY, valueFrom: { secretKeyRef: { name: edge, key: edge.key } } }
YAML
    k -n lt-run wait --for=jsonpath='{.status.phase}'=Running "pod/$name" --timeout=60s >/dev/null 2>&1 || true
    k -n lt-run logs -f "$name" || true
    for i in {1..900}; do                   # a log stream can break off, and the step goes on
        phase=$(k -n lt-run get pod "$name" -o jsonpath='{.status.phase}' || true)
        case $phase in Succeeded | Failed) break ;; esac
        sleep 3
        if [ $((i % 5)) = 0 ]; then k -n lt-run logs -f "$name" --since=15s || true; fi
    done
    say "step $1: $phase"
    if [ "$phase" != Succeeded ]; then failed="$failed $1"; fi
}

# cut_off cuts one copy of the gateway off from agentgateway's controller: its packets to the controller's ports, and theirs back, are dropped. A
# container that's added to the pod does it, in the pod's own network only. It has Calico's image, which each node has already.
cut_off() {
    victim=$(k -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway -o jsonpath='{.items[0].metadata.name}')
    ports=$(k -n agentgateway-system get service agentgateway -o jsonpath='{.spec.ports[*].port}')
    if ! k -n loopstrata-gateways get pod "$victim" -o json | jq -e 'any(.status.ephemeralContainerStatuses[]?; .name == "cut" and .state.running != null)' >/dev/null; then
        echo '{"securityContext": {"runAsUser": 0, "runAsNonRoot": false, "capabilities": {"add": ["NET_ADMIN", "NET_RAW"]}}}' >"$WORK/cut.json"
        k -n loopstrata-gateways debug "$victim" --container=cut --profile=netadmin --custom="$WORK/cut.json" \
            --image="$(k -n kube-system get daemonset calico-node -o jsonpath='{.spec.template.spec.containers[0].image}')" -- sleep 86400 >/dev/null 2>&1
        for i in {1..60}; do
            if k -n loopstrata-gateways exec "$victim" -c cut -- iptables -S >/dev/null 2>&1; then break; fi
            [ "$i" -lt 60 ] || stop "no container can be added to $victim that changes its network"
            sleep 1
        done
    fi
    rules -A
    say "cut off: $victim, from the controller's ports $ports, $(date -u +%T)"
}
rules() {
    local p
    for p in $ports; do
        k -n loopstrata-gateways exec "$victim" -c cut -- iptables "$1" OUTPUT -p tcp --dport "$p" -j DROP
        k -n loopstrata-gateways exec "$victim" -c cut -- iptables "$1" INPUT -p tcp --sport "$p" -j DROP
    done
}
give_back() { rules -D; say "given back: $(date -u +%T)"; }
leader() { k -n loopstrata-system get leases -o json | jq -r '[.items[].spec.holderIdentity // ""] | join(" ")'; }
after_the_leader() { # gives the copy its network back 20 s after another replica leads, or once the step has ended
    local first=$1 now i
    for i in {1..600}; do
        if [ -e "$WORK/ended" ]; then break; fi
        now=$(leader 2>/dev/null || true)
        if [ -n "${now// /}" ] && [ "$now" != "$first" ]; then break; fi
        sleep 1
    done
    sleep 20
    give_back
}

[ "$mode" = --steps ] || step keys          # each Org's keys in Langfuse: every other step needs the Orgs' traces
for s in ${STEPS:-rights traces agents roll crash taken hold tools reach bad take first mcp mcptake mcpgone remove stop cut}; do
    case $s in
    stop)
        cut_off
        rm -f "$WORK/ended"
        after_the_leader "$(leader)" &
        step stop
        touch "$WORK/ended"
        wait $! || failed="$failed give-back" ;;
    cut)
        cut_off
        step cut "$victim"
        give_back
        step heal ;;
    crash)                                  # the worker under the sandbox of Acme's agent a
        space=$(k get org acme -o jsonpath='{.status.scopes.sandboxes}')
        sandbox=$(k -n acme get agent a -o jsonpath='{.status.revisions.current.sandboxes[0]}')
        step crash "$("$DIR/bin/kubectl-ate" --kubeconfig "$KUBE" get actor "$sandbox" -a "$space" -o json 2>/dev/null | jq -r '.status.workerAssignment.workerPod // empty')" ;;
    *) step "$s" ;;
    esac
done
for p in loopstrata-proxy/agent-proxy loopstrata-broker/identity-broker; do
    say "What ${p#*/} answered, and how often:"
    k -n "${p%/*}" logs -l "app=${p#*/}" --tail=-1 --prefix=false | jq -Rr 'fromjson? | select(.msg == "a request" or .msg == "a call") | "\(.org // "") \(.agent // .sandbox // "") \(.status) \(.answer // "") \(.why // "")"' | sort | uniq -c | sort -rn | head -40
done
say "What the controller logged as an error, or as forbidden:"
k -n loopstrata-system logs -l app=controller --tail=-1 --prefix=false | { grep -E '"level":"ERROR"|forbidden' || true; } |
    jq -Rr '(fromjson? // {err: .}) | "\(.controller // .logger // "") \(.name // ""): \(.err // .msg)"' | cut -c1-300 | sort | uniq -c | sort -rn | head -20
[ -z "$failed" ] || { say "FAILED:$failed"; exit 1; }
say "PASSED"
