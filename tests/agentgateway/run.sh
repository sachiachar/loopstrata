#!/usr/bin/env bash
# Runs the driver for agentgateway against a real agentgateway, on a kind cluster on this computer. README.md here says what it tries.
# It needs Docker, kind, helm, kubectl and Go. It makes the cluster lt-62-agw, and deletes it at the end. KEEP=1 keeps it.
set -euo pipefail
cd "$(dirname "$0")/../.."
CLUSTER=${CLUSTER:-lt-62-agw}
. tests/agentgateway/cluster.sh
make_cluster

# Made up for this run, and never printed.
openssl rand -hex 16 | tr -d '\n' > "$WORK/model-key"
for ns in lt-run acme globex loopstrata-system loopstrata-gateways; do kubectl create namespace $ns >/dev/null; done
# Kubernetes makes each namespace's service account a moment later, and refuses a pod before that.
for ns in lt-run acme globex; do for _ in $(seq 30); do kubectl -n $ns get serviceaccount default >/dev/null 2>&1 && break; sleep 1; done; done
for ns in lt-run loopstrata-system; do kubectl -n $ns create secret generic model-key --from-file=key="$WORK/model-key" >/dev/null; done
kubectl -n loopstrata-system create serviceaccount controller >/dev/null
{ standin lt-run issuer standin-issuer; standin lt-run model standin-model; standin acme orders standin-mcp; standin acme stock standin-mcp; standin acme slow standin-hangs; standin acme books standin-api; standin globex orders standin-mcp; } | kubectl apply -f - >/dev/null

make_gateway
kubectl apply -f policies/controller-rights.yaml -f policies/controller.yaml -f policies/controller-agentgateway.yaml -f policies/controller-openapi.yaml >/dev/null
kubectl wait --for=condition=Ready pod --all -n lt-run --timeout=120s >/dev/null
kubectl wait --for=condition=Ready pod --all -n acme --timeout=120s >/dev/null
kubectl wait --for=condition=Ready pod --all -n globex --timeout=120s >/dev/null
gateway_ready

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
      env: [{ name: AGENTGATEWAY_TRY, value: $1 }, { name: SMALL_IMAGE, value: "$SMALL" }, { name: CUT_POD, value: "${2:-}" }, { name: MODEL_KEY, valueFrom: { secretKeyRef: { name: model-key, key: key } } }, { name: EXTERNAL_KEY, valueFrom: { secretKeyRef: { name: external-key, key: key, optional: true } } }]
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

versions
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
step move

cut_off
step cut "$victim"
give_back
step heal
