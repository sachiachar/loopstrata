#!/usr/bin/env bash
# First starts of OpenAPI Tools, MCP Tools and Models with a real agentgateway, on a kind cluster on this computer: does a call fail once the driver's Live says
# `all`? README.md here has the results. The cluster is like the one on LKE where calls failed: two workers, Calico, and its settings for DNS.
# It needs Docker, kind, helm, kubectl and Go. It makes the cluster lt-224-first, and deletes it at the end. KEEP=1 keeps it.
# ROUNDS="new again" does other starts: `new` is a Tool that wasn't there before, `again` the same Tool as before, and `late` a new one while the
# issuer's keys come late. `model`, `model-late`, `mcp` and `mcp-late` are the first Model or MCP Tool of an Org whose keys agentgateway doesn't have.
set -euo pipefail
cd "$(dirname "$0")/../.."
CLUSTER=${CLUSTER:-lt-224-first}
CALICO=v3.33.1
ROUNDS=${ROUNDS:-new again late again new again late again new again late again new again late again new again new again model mcp model-late mcp-late model mcp model-late mcp-late}
. tests/agentgateway/cluster.sh

network() {
  kubectl apply --server-side -f "https://raw.githubusercontent.com/projectcalico/calico/$CALICO/manifests/calico.yaml" >/dev/null
  # A Service's name is right for 30 s, and kept for 30 s. kind's own settings keep no name of the cluster.
  kubectl -n kube-system get configmap coredns -o jsonpath='{.data.Corefile}' |
    sed -E 's/^( *)ttl [0-9]+/\1ttl 30/; /^ *cache 30 \{/,/^ *\}/c\
    cache 30
' > "$WORK/Corefile"
  grep -q '^ *cache 30$' "$WORK/Corefile" && grep -q 'ttl 30' "$WORK/Corefile" || { echo "DNS isn't as on LKE" >&2; exit 1; }
  kubectl -n kube-system create configmap coredns --from-file="$WORK/Corefile" --dry-run=client -o yaml | kubectl -n kube-system replace -f - >/dev/null
  kubectl -n kube-system rollout restart deployment/coredns >/dev/null
  kubectl wait --for=condition=Ready node --all --timeout=300s >/dev/null
  kubectl -n kube-system rollout status daemonset/calico-node --timeout=300s >/dev/null
  kubectl -n kube-system rollout status deployment/coredns --timeout=300s >/dev/null
}

cat > "$WORK/kind.yaml" <<'YAML'
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking: { disableDefaultCNI: true, podSubnet: 192.168.0.0/16 }
nodes: [{ role: control-plane }, { role: worker }, { role: worker }]
YAML
make_cluster "$WORK/kind.yaml"

for ns in lt-run acme globex loopstrata-gateways; do kubectl create namespace $ns >/dev/null; done
kubectl apply -f policies/controller-rights.yaml -f policies/controller.yaml -f policies/controller-agentgateway.yaml -f policies/controller-openapi.yaml >/dev/null
# Made up for this run, and never printed.
openssl rand -hex 16 | tr -d '\n' > "$WORK/model-key"
for ns in lt-run loopstrata-system; do kubectl -n $ns create secret generic model-key --from-file=key="$WORK/model-key" >/dev/null; done
{ standin lt-run issuer standin-issuer; standin lt-run model standin-model; standin acme orders standin-api; standin acme mcp standin-mcp; standin globex mcp standin-mcp; } | kubectl apply -f - >/dev/null
make_gateway
kubectl wait --for=condition=Ready pod --all -n lt-run --timeout=120s >/dev/null
for ns in acme globex; do kubectl wait --for=condition=Ready pod --all -n $ns --timeout=120s >/dev/null; done
gateway_ready
# The small gateways run the first gateway's image, by its digest.
small=$(kubectl -n loopstrata-gateways get pods -l gateway.networking.k8s.io/gateway-name=gateway -o jsonpath='{.items[0].status.containerStatuses[0].imageID}')

versions
kubectl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: try-first, namespace: loopstrata-system }
spec:
  serviceAccountName: controller
  restartPolicy: Never
  containers:
    - name: t
      image: $IMAGE
      imagePullPolicy: Never
      args: ["-test.run=TestWithARealAgentgateway"]
      env: [{ name: AGENTGATEWAY_TRY, value: first }, { name: ROUNDS, value: "$ROUNDS" }, { name: SMALL_IMAGE, value: "$small" }, { name: MODEL_KEY, valueFrom: { secretKeyRef: { name: model-key, key: key } } }]
YAML
kubectl -n loopstrata-system wait --for=jsonpath='{.status.phase}'=Running pod/try-first --timeout=60s >/dev/null || true
kubectl -n loopstrata-system logs -f pod/try-first || true
for _ in $(seq 30); do
  phase=$(kubectl -n loopstrata-system get pod try-first -o jsonpath='{.status.phase}')
  [ "$phase" = Succeeded ] || [ "$phase" = Failed ] && break
  sleep 1
done
echo "first starts: $phase"
[ "$phase" = Succeeded ]
