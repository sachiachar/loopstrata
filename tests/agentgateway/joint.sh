#!/usr/bin/env bash
# Runs the whole controller, with a real agentgateway and a real Keycloak, on a kind cluster on this computer. README.md here says what it tries.
# It needs Docker, kind, helm, kubectl and Go. It makes the cluster lt-171-joint, and deletes it at the end. KEEP=1 keeps it.
set -euo pipefail
cd "$(dirname "$0")/../.."
CLUSTER=${CLUSTER:-lt-171-joint}
KEYCLOAK=quay.io/keycloak/keycloak:26.8.4
CONTROLLER=loopstrata-controller-try:$CLUSTER
. tests/agentgateway/cluster.sh
make_cluster

# The program, from this source. Its own Dockerfile adds only the system's certificate authorities, which nothing here needs but Anthropic's address.
(cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go build -trimpath -o "$WORK/program/program" ./cmd/controller)
docker run --rm --entrypoint cat "$KEYCLOAK" /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem > "$WORK/program/ca.pem"
printf 'FROM scratch\nCOPY program /program\nCOPY ca.pem /etc/ssl/certs/ca-certificates.crt\nUSER 65532:65532\nENTRYPOINT ["/program"]\n' > "$WORK/program/Dockerfile"
docker build -q -t "$CONTROLLER" "$WORK/program" >/dev/null
kind load docker-image "$CONTROLLER" --name "$CLUSTER" >/dev/null
docker rmi "$CONTROLLER" >/dev/null

# Made up for this run, and never printed.
for s in model-key keycloak-admin controller-secret client-secret; do openssl rand -hex 16 | tr -d '\n' > "$WORK/$s"; done
for ns in lt-run argocd loopstrata-gateways; do kubectl create namespace $ns >/dev/null; done
kubectl -n lt-run create secret generic model-key --from-file=key="$WORK/model-key" >/dev/null
kubectl -n lt-run create secret generic run --from-file=keycloak-admin="$WORK/keycloak-admin" --from-file=client-secret="$WORK/client-secret" >/dev/null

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
      readinessProbe: { httpGet: { path: /realms/master, port: 8080 }, periodSeconds: 2, failureThreshold: 90 }
---
apiVersion: v1
kind: Service
metadata: { name: keycloak, namespace: lt-run }
spec: { selector: { app: keycloak }, ports: [{ port: 8080 }] }
YAML
} | kubectl apply -f - >/dev/null
make_gateway

# What a cluster admin installs: our kinds, the admission policies and the controller's rights. Substrate isn't here, and its rights aren't either.
kubectl apply --server-side -f crds/ >/dev/null
kubectl wait --for=condition=Established crd -l '!none' --timeout=60s >/dev/null
kubectl apply -f policies/controller-rights.yaml >/dev/null
kubectl apply -f policies/controller.yaml -f policies/controller-agentgateway.yaml -f policies/git.yaml -f policies/holds.yaml >/dev/null
# The test's own accounts. lt-agent-status is a group that only the runner takes on, to write an Agent's identity client: the controller has no
# loop for that, and no right.
kubectl apply -f - >/dev/null <<'YAML'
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
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: lt-agent-status }
rules: [{ apiGroups: [loopstrata.org], resources: [agents/status], verbs: [update] }]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: lt-agent-status }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: lt-agent-status }
subjects: [{ apiGroup: rbac.authorization.k8s.io, kind: Group, name: lt-agent-status }]
YAML
kubectl wait --for=condition=Ready pod --all -n lt-run --timeout=300s >/dev/null
gateway_ready

# The controller's client in Keycloak, as the skill driver-keycloak says.
kc() { kubectl -n lt-run exec -i keycloak -- /opt/keycloak/bin/kcadm.sh "$@"; }
kc config credentials --server http://localhost:8080 --realm master --user root >/dev/null 2>&1
client=$(kc create clients -r master -i -f - <<JSON
{"clientId": "loopstrata-controller", "secret": "$(cat "$WORK/controller-secret")", "publicClient": false, "serviceAccountsEnabled": true,
 "standardFlowEnabled": false, "directAccessGrantsEnabled": false, "attributes": {"client.use.lightweight.access.token.enabled": "true"}}
JSON
)
kc add-roles -r master --uusername service-account-loopstrata-controller --rolename create-realm
scope=$(kc get client-scopes -r master --fields id,name --format csv --noquotes | sed -n 's/,kc-admin-api$//p')
kc update "clients/$client/default-client-scopes/$scope" -r master

# The Secrets of the Platform's providers. Each names its hosts. The key of elsewhere is made up, and no Model that uses it reaches the gateway.
gateway=gateway.loopstrata-gateways.svc.cluster.local
secret() { # secret <name> <hosts> <--from-file>...
  local name=$1 hosts=$2
  shift 2
  kubectl -n loopstrata-system create secret generic "$name" "$@" --dry-run=client -o json |
    kubectl annotate --local -f - "loopstrata.org/hosts=$hosts" -o json | kubectl create -f - >/dev/null
}
printf loopstrata-controller > "$WORK/controller-id"
secret login keycloak.lt-run.svc.cluster.local --from-file=client-id="$WORK/controller-id" --from-file=client-secret="$WORK/controller-secret"
secret in-house "model.lt-run.svc.cluster.local,$gateway" --from-file=api-key="$WORK/model-key"
secret elsewhere "api.anthropic.com,$gateway" --from-file=api-key="$WORK/client-secret"

# The controller, as src/controller/deployment.yaml has it, but without Substrate's certificate.
kubectl apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: { name: controller, namespace: loopstrata-system, labels: { app: controller } }
spec:
  replicas: 2
  selector: { matchLabels: { app: controller } }
  template:
    metadata: { labels: { app: controller } }
    spec:
      serviceAccountName: controller
      terminationGracePeriodSeconds: 90
      securityContext: { runAsNonRoot: true, runAsUser: 65532, seccompProfile: { type: RuntimeDefault } }
      containers:
        - name: controller
          image: $CONTROLLER
          imagePullPolicy: Never
          args: [--namespace=loopstrata-system, --health-address=:8081, --identity-broker=https://broker.example.net, --agent-proxy=agents.example.net]
          ports: [{ name: health, containerPort: 8081 }]
          readinessProbe: { httpGet: { path: /readyz, port: health } }
          resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { memory: 512Mi } }
          securityContext: { allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: { drop: [ALL] } }
YAML
kubectl -n loopstrata-system rollout status deployment/controller --timeout=120s >/dev/null

# What people write, as Argo CD applies it: first the Platform, its Models and the Orgs. Then what's in each Org's namespace, once that's there.
argo() { kubectl --as=system:serviceaccount:argocd:argocd-application-controller apply -f - >/dev/null; }
{
  cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: Platform
metadata: { name: default }
spec:
  providers:
    login: { driver: keycloak, url: "http://keycloak.lt-run.svc.cluster.local:8080", credential: { name: login } }
    agw: { driver: agentgateway, url: "http://$gateway" }
    in-house: { driver: openai-compatible, url: "http://model.lt-run.svc.cluster.local:9000/v1", credential: { name: in-house } }
    elsewhere: { driver: openai-compatible, url: "https://api.anthropic.com/a-path", credential: { name: elsewhere } }   # agentgateway's driver sends no such path
  use: { identity: login, models: agw, tools: agw }
---
apiVersion: loopstrata.org/v1alpha1
kind: Model
metadata: { name: elsewhere }
spec: { provider: elsewhere, upstream: made-up }
YAML
  for n in 1 2 3; do printf -- '---\napiVersion: loopstrata.org/v1alpha1\nkind: Model\nmetadata: { name: m%s }\nspec: { provider: in-house, upstream: made-up-%s }\n' $n $n; done
  for org in acme globex; do printf -- '---\napiVersion: loopstrata.org/v1alpha1\nkind: Org\nmetadata: { name: %s }\nspec: { roles: [customer] }\n' $org; done
} | argo
for org in acme globex; do
  for _ in $(seq 60); do kubectl get rolebinding loopstrata -n $org >/dev/null 2>&1 && break; sleep 1; done
  [ $org = acme ] && { a="m1, m2, m3"; b=m2; } || { a=m1; b=; }
  {
    for name in a b; do
      cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: Agent
metadata: { name: $name, namespace: $org }
spec:
  archetype: service
  image: "registry.example.com/agent@sha256:0000000000000000000000000000000000000000000000000000000000000000"
  port: 8080
  resources: { cpu: "1", memory: 1Gi }
---
YAML
    done
    cat <<YAML
apiVersion: loopstrata.org/v1alpha1
kind: AccessPolicy
metadata: { name: default, namespace: $org }
spec: { agents: { a: { models: [$a] }, b: { models: [$b] } } }
YAML
  } | argo
done

# step <name> [pod]: runs one step in a pod, and prints what it found.
failed=
step() {
  local name=$1 phase=
  kubectl -n lt-run delete pod "$name" --ignore-not-found >/dev/null
  kubectl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $name, namespace: lt-run }
spec:
  serviceAccountName: runner
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      imagePullPolicy: Never
      args: ["-test.run=TestJoint"]
      env:
        - { name: AGENTGATEWAY_TRY, value: $name }
        - { name: CUT_POD, value: "${2:-}" }
        - { name: KEYCLOAK_ADMIN_PASSWORD, valueFrom: { secretKeyRef: { name: run, key: keycloak-admin } } }
        - { name: CLIENT_SECRET, valueFrom: { secretKeyRef: { name: run, key: client-secret } } }
YAML
  kubectl -n lt-run wait --for=jsonpath='{.status.phase}'=Running "pod/$name" --timeout=60s >/dev/null 2>&1 || true
  kubectl -n lt-run logs -f "pod/$name" || true
  for _ in $(seq 30); do
    phase=$(kubectl -n lt-run get pod "$name" -o jsonpath='{.status.phase}')
    [ "$phase" = Succeeded ] || [ "$phase" = Failed ] && break
    sleep 1
  done
  echo "step $name: $phase"
  [ "$phase" = Succeeded ] || failed="$failed $name"
}

# crash kills both replicas' programs at once, when the gateways' loop has sent a deploy. One copy of the gateway is cut off, so that deploy
# can't be live yet. It gets its network back 40 s later: by then, the dead leader's Lease has expired.
crash() {
  for _ in $(seq 2000); do
    if kubectl -n loopstrata-system get configmap live--agw -o jsonpath='{.data.record}' | grep -q '"sent":true'; then
      docker exec "$NODE" pkill -KILL -x program
      sleep 40
      give_back
      return
    fi
    sleep 0.1
  done
}

versions
for s in ${STEPS:-rights remove restart left}; do
  if [ "$s" = restart ]; then
    cut_off
    crash &
    step joint-restart
    wait
  else
    step "joint-$s"
  fi
done
if [ -z "${STEPS:-}" ]; then
  cut_off
  step joint-cut "$victim"
  give_back
  step joint-heal
fi
echo "What the controller logged as an error, or as forbidden, since its last start. Without Substrate, which isn't here:"
kubectl -n loopstrata-system logs -l app=controller --tail=-1 --prefix=false | grep -E '"level":"ERROR"|forbidden' | grep -v "Substrate's API gave no answer" | cut -c1-400 | sort | uniq -c | head -20 || true
[ -z "$failed" ] || { echo "failed:$failed"; exit 1; }
