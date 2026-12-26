# What run.sh, joint.sh and first.sh share: a kind cluster on this computer, with agentgateway as the skill driver-agentgateway says. They source it.
# It needs Docker, kind, helm, kubectl and Go. The cluster is deleted at the end. KEEP=1 keeps it.
. tests/agentgateway/gateway.sh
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

# make_cluster [kind's config]: the cluster with agentgateway, and the test's own binary as an image: it's the runner and the stand-ins. A script
# whose config leaves kind's own network out has a function `network` that installs another.
make_cluster() {
  kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" ${1:+--config "$1"} >/dev/null 2>&1
  [ -z "${1:-}" ] || network
  kubectl apply --server-side --force-conflicts -f "https://github.com/kubernetes-sigs/gateway-api/releases/download/$GATEWAY_API/standard-install.yaml" >/dev/null
  helm upgrade -i agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --create-namespace --namespace agentgateway-system --version $AGENTGATEWAY >/dev/null
  helm upgrade -i agentgateway oci://cr.agentgateway.dev/charts/agentgateway --namespace agentgateway-system --version $AGENTGATEWAY --wait >/dev/null
  (cd src/controller && CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go test -c -o "$WORK/image/try.test" ./drivers/gateways/agentgateway/try)
  printf 'FROM scratch\nCOPY try.test /try.test\nENTRYPOINT ["/try.test", "-test.v", "-test.timeout=40m"]\n' > "$WORK/image/Dockerfile"
  docker build -q -t "$IMAGE" "$WORK/image" >/dev/null
  kind load docker-image "$IMAGE" --name "$CLUSTER" >/dev/null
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
