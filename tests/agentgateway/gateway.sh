# shellcheck shell=bash
# The gateway and the stand-ins, for cluster.sh here and for tests/two-customers/run.sh. They source it.
# It needs `kubectl`, a command or a function, and IMAGE: the test's own binary as an image. PULL is that image's pull policy.
AGENTGATEWAY=v1.8.1
GATEWAY_API=v1.7.0
# The image of , as `crane digest` gave it on 26 Dec 2026. The small gateways need it with its digest.
SMALL=cr.agentgateway.dev/agentgateway@sha256:d6298255637ec9712b02287d7eb097dc419dd2093b0946567714b51838b9b695

standin() { # standin <namespace> <name> <role> [env]
  cat <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $2, namespace: $1, labels: { app: $2 } }
spec:
  containers:
    - name: s
      image: $IMAGE
      imagePullPolicy: ${PULL:-Never}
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
