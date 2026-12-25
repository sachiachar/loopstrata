# What run.sh and joint.sh share: a kind cluster on this computer, with agentgateway as the skill driver-agentgateway says. They source it.
# It needs Docker, kind, helm, kubectl and Go. The cluster is deleted at the end. KEEP=1 keeps it.
AGENTGATEWAY=v1.8.1
GATEWAY_API=v1.7.0
IMAGE=loopstrata-agentgateway-try:$CLUSTER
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

# make_cluster: the cluster with agentgateway, and the test's own binary as an image: it's the runner and the stand-ins.
make_cluster() {
  kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" >/dev/null 2>&1
  kubectl apply --server-side --force-conflicts -f "https://github.com/kubernetes-sigs/gateway-api/releases/download/$GATEWAY_API/standard-install.yaml" >/dev/null
  helm upgrade -i agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --create-namespace --namespace agentgateway-system --version $AGENTGATEWAY >/dev/null
  helm upgrade -i agentgateway oci://cr.agentgateway.dev/charts/agentgateway --namespace agentgateway-system --version $AGENTGATEWAY --wait >/dev/null
  (cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go test -c -o "$WORK/image/try.test" ./drivers/gateways/agentgateway/try)
  printf 'FROM scratch\nCOPY try.test /try.test\nENTRYPOINT ["/try.test", "-test.v", "-test.timeout=40m"]\n' > "$WORK/image/Dockerfile"
  docker build -q -t "$IMAGE" "$WORK/image" >/dev/null
  kind load docker-image "$IMAGE" --name "$CLUSTER" >/dev/null
}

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
# make_gateway: what an operator sets up: a Gateway with two copies, and the policy loopstrata-deny.
make_gateway() {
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
}

# gateway_ready waits for both copies.
gateway_ready() {
  for _ in $(seq 60); do
    [ "$(kubectl -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway --field-selector=status.phase=Running -o name | wc -l)" -eq 2 ] && break
    sleep 2
  done
  kubectl wait --for=condition=Ready pod -l gateway.networking.k8s.io/gateway-name=gateway -n loopstrata-gateways --timeout=120s >/dev/null
}

# cut_off cuts one copy off from agentgateway's controller: its packets to the controller's ports, and theirs back, are dropped. give_back ends that.
cut_off() {
  victim=$(kubectl -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway -o jsonpath='{.items[0].metadata.name}')
  local container
  container=$(docker exec "$NODE" crictl ps -q --label io.kubernetes.pod.name="$victim" | head -1)
  pid=$(docker exec "$NODE" crictl inspect -o go-template --template '{{.info.pid}}' "$container")
  ports=$(kubectl -n agentgateway-system get svc agentgateway -o jsonpath='{.spec.ports[*].port}')
  rules -A
  echo "cut off: $victim, from the controller's ports $ports"
}
rules() { for p in $ports; do docker exec "$NODE" nsenter -t "$pid" -n sh -c "iptables $1 OUTPUT -p tcp --dport $p -j DROP; iptables $1 INPUT -p tcp --sport $p -j DROP"; done; }
give_back() { rules -D; echo "given back: $(date -u +%T)"; }

versions() { echo "agentgateway $AGENTGATEWAY, Gateway API $GATEWAY_API, Kubernetes $(kubectl get --raw /version | sed -n 's/.*"gitVersion": "\(.*\)".*/\1/p'), $(date -u +%FT%TZ)"; }
