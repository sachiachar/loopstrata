#!/usr/bin/env bash
# Runs the driver for agentgateway against a real agentgateway, on a kind cluster on this computer. README.md here says what it tries.
# It needs Docker, kind, helm, kubectl and Go. It makes the cluster lt-62-agw, and deletes it at the end. KEEP=1 keeps it.
set -euo pipefail
cd "$(dirname "$0")/../.."
ROOT=$PWD

CLUSTER=${CLUSTER:-lt-62-agw}
AGENTGATEWAY=v1.8.1
GATEWAY_API=v1.7.0
IMAGE=loopstrata-agentgateway-try:run
NODE=$CLUSTER-control-plane
WORK=$(mktemp -d)
export KUBECONFIG=$WORK/kubeconfig HELM_CACHE_HOME=$WORK/helm HELM_CONFIG_HOME=$WORK/helm HELM_DATA_HOME=$WORK/helm
end() {
  [ -n "${KEEP:-}" ] && { echo "kept: KUBECONFIG=$KUBECONFIG"; return; }
  kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  docker rmi "$IMAGE" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap end EXIT

kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" >/dev/null 2>&1
kubectl apply --server-side --force-conflicts -f "https://github.com/kubernetes-sigs/gateway-api/releases/download/$GATEWAY_API/standard-install.yaml" >/dev/null
helm upgrade -i agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --create-namespace --namespace agentgateway-system --version $AGENTGATEWAY >/dev/null
helm upgrade -i agentgateway oci://cr.agentgateway.dev/charts/agentgateway --namespace agentgateway-system --version $AGENTGATEWAY --wait >/dev/null

# The test's own binary is the runner and the stand-ins.
(cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go test -c -o "$WORK/image/try.test" ./drivers/gateways/agentgateway/try)
printf 'FROM scratch\nCOPY try.test /try.test\nENTRYPOINT ["/try.test", "-test.v", "-test.timeout=40m"]\n' > "$WORK/image/Dockerfile"
docker build -q -t "$IMAGE" "$WORK/image" >/dev/null
kind load docker-image "$IMAGE" --name "$CLUSTER" >/dev/null

# Made up for this run, and never printed.
openssl rand -hex 16 | tr -d '\n' > "$WORK/model-key"
standin() { # standin <namespace> <name> <role> [env]
  cat <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $2, namespace: $1, labels: { app: $2 } }
spec:
  containers:
    - name: s
      image: $IMAGE
      imagePullPolicy: Never
      args: ["-test.run=TestStandIn"]
      env: [{ name: AGENTGATEWAY_TRY, value: $3 }, { name: ORG, value: $1 }, { name: MODEL_KEY, valueFrom: { secretKeyRef: { name: model-key, key: key, optional: true } } }]
      readinessProbe: { tcpSocket: { port: 9000 }, periodSeconds: 1 }
---
apiVersion: v1
kind: Service
metadata: { name: $2, namespace: $1 }
spec: { selector: { app: $2 }, ports: [{ port: 9000 }] }
---
YAML
}
for ns in lt-run acme globex loopstrata-system loopstrata-gateways; do kubectl create namespace $ns >/dev/null; done
for ns in lt-run loopstrata-system; do kubectl -n $ns create secret generic model-key --from-file=key="$WORK/model-key" >/dev/null; done
kubectl -n loopstrata-system create serviceaccount controller >/dev/null
{ standin lt-run issuer standin-issuer; standin lt-run model standin-model; standin acme orders standin-mcp; standin globex orders standin-mcp; } | kubectl apply -f - >/dev/null

# What an operator sets up, as the skill driver-agentgateway says: a Gateway with two copies, the policy loopstrata-deny, the controller's rights.
kubectl apply -f - >/dev/null <<'YAML'
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayParameters
metadata: { name: two, namespace: loopstrata-gateways }
spec: { deployment: { spec: { replicas: 2 } }, service: { spec: { type: ClusterIP } } }
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: { name: gateway, namespace: loopstrata-gateways }
spec:
  gatewayClassName: agentgateway
  infrastructure: { parametersRef: { group: agentgateway.dev, kind: AgentgatewayParameters, name: two } }
  listeners: [{ name: http, protocol: HTTP, port: 80, allowedRoutes: { namespaces: { from: Same } } }]
---
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: loopstrata-deny, namespace: loopstrata-gateways }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: gateway }]
  traffic:
    authorization: { action: Allow, policy: { matchExpressions: ["false"] } }
YAML
kubectl apply -f policies/controller.yaml -f policies/controller-agentgateway.yaml >/dev/null
kubectl wait --for=condition=Ready pod --all -n lt-run --timeout=120s >/dev/null
kubectl wait --for=condition=Ready pod --all -n acme --timeout=120s >/dev/null
kubectl wait --for=condition=Ready pod --all -n globex --timeout=120s >/dev/null
for _ in $(seq 60); do
  [ "$(kubectl -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway --field-selector=status.phase=Running -o name | wc -l)" -eq 2 ] && break
  sleep 2
done
kubectl wait --for=condition=Ready pod -l gateway.networking.k8s.io/gateway-name=gateway -n loopstrata-gateways --timeout=120s >/dev/null

# step <name> [env]: runs one step in a pod, as the controller's service account, and prints what it found.
step() {
  local name=try-$1
  kubectl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $name, namespace: loopstrata-system }
spec:
  serviceAccountName: controller
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      imagePullPolicy: Never
      args: ["-test.run=TestWithARealAgentgateway"]
      env: [{ name: AGENTGATEWAY_TRY, value: $1 }, { name: CUT_POD, value: "${2:-}" }, { name: MODEL_KEY, valueFrom: { secretKeyRef: { name: model-key, key: key } } }, { name: EXTERNAL_KEY, valueFrom: { secretKeyRef: { name: external-key, key: key, optional: true } } }]
YAML
  kubectl -n loopstrata-system wait --for=jsonpath='{.status.phase}'=Running pod/$name --timeout=60s >/dev/null || true
  kubectl -n loopstrata-system logs -f pod/$name || true
  for _ in $(seq 30); do
    phase=$(kubectl -n loopstrata-system get pod $name -o jsonpath='{.status.phase}')
    [ "$phase" = Succeeded ] || [ "$phase" = Failed ] && break
    sleep 1
  done
  echo "step $1: $phase"
}

echo "agentgateway $AGENTGATEWAY, Gateway API $GATEWAY_API, Kubernetes $(kubectl get --raw /version | sed -n 's/.*"gitVersion": "\(.*\)".*/\1/p'), $(date -u +%FT%TZ)"
step rights
# EXTERNAL_KEY_FILE: a file with a key for Anthropic's API. The step external then sends four short requests there, with the model claude-haiku-5-5.
if [ -n "${EXTERNAL_KEY_FILE:-}" ]; then
  tr -d '\n' < "$EXTERNAL_KEY_FILE" > "$WORK/external-key"
  kubectl -n loopstrata-system create secret generic external-key --from-file=key="$WORK/external-key" >/dev/null
  rm -f "$WORK/external-key"
  step external
fi
[ -n "${ONLY_EXTERNAL:-}" ] && exit 0
step remove

# One copy is cut off from agentgateway's controller: its packets to the controller's ports, and theirs back, are dropped.
victim=$(kubectl -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway -o jsonpath='{.items[0].metadata.name}')
container=$(docker exec "$NODE" crictl ps -q --label io.kubernetes.pod.name="$victim" | head -1)
pid=$(docker exec "$NODE" crictl inspect -o go-template --template '{{.info.pid}}' "$container")
ports=$(kubectl -n agentgateway-system get svc agentgateway -o jsonpath='{.spec.ports[*].port}')
rules() { for p in $ports; do docker exec "$NODE" nsenter -t "$pid" -n sh -c "iptables $1 OUTPUT -p tcp --dport $p -j DROP; iptables $1 INPUT -p tcp --sport $p -j DROP"; done; }
rules -A
echo "cut off: $victim, from the controller's ports $ports"
step cut "$victim"
rules -D
echo "given back: $(date -u +%T)"
step heal
