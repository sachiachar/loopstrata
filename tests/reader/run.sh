#!/usr/bin/env bash
# Tries the reader's NetworkPolicy, and the reader itself, on a kind cluster on this computer. README.md says what it tries.
# It deletes the cluster at the end, also when a step fails. KEEP=1 keeps it, to look around.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
NAME=${NAME:-lt-64-reader}
CTX=kind-$NAME
WORK=$(mktemp -d)
FAILED=0

for tool in docker kind kubectl go; do
    command -v "$tool" >/dev/null || { echo "needs $tool" >&2; exit 2; }
done
k() { kubectl --context "$CTX" "$@"; }
clean() {
    if [ "${KEEP:-}" != 1 ]; then
        kind delete cluster --name "$NAME" >/dev/null 2>&1 || true
        docker rmi lt-reader:test lt-probe:test lt-nginx:test lt-agnhost:test >/dev/null 2>&1 || true
    fi
    rm -rf "$WORK"
}
trap clean EXIT

# 1. The images. The reader is built from this folder. The others are tagged here, so that the node uses the copies that this script loads.
arch=$(docker version --format '{{.Server.Arch}}')
(cd "$ROOT/src/controller" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "$WORK/reader" ./cmd/reader)
printf 'FROM gcr.io/distroless/static-debian12:nonroot\nCOPY reader /reader\nENTRYPOINT ["/reader"]\n' >"$WORK/Dockerfile"
docker build -q -t lt-reader:test "$WORK" >/dev/null
for pair in curlimages/curl:latest=lt-probe:test nginxinc/nginx-unprivileged:alpine=lt-nginx:test \
    registry.k8s.io/e2e-test-images/agnhost:2.56=lt-agnhost:test; do
    # A build of one platform: kind can't load an image list that has others, as Docker Desktop keeps them.
    printf 'FROM %s\n' "${pair%%=*}" | docker build -q --platform "linux/$arch" -t "${pair##*=}" - >/dev/null
done

# 2. The cluster, with kind's own network plugin. The results below show whether it applies NetworkPolicies.
kind create cluster --name "$NAME" --wait 3m >/dev/null 2>&1
for image in lt-reader:test lt-probe:test lt-nginx:test lt-agnhost:test; do kind load docker-image --name "$NAME" "$image" >/dev/null; done
node=$NAME-control-plane
nodeip=$(k get node "$node" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}')
apiip=$(k get service kubernetes -o jsonpath='{.spec.clusterIP}')
# A stand-in for a metadata service: the node answers on 169.254.169.254, port 80, as a cloud's metadata service does.
docker exec "$node" ip addr add 169.254.169.254/32 dev lo

# 3. The reader, as deployment.yaml has it: its ServiceAccount, Deployment, Service and NetworkPolicy, with the image built above.
k create namespace loopstrata-system >/dev/null
awk 'BEGIN { RS = "\n---\n" } /name: reader, namespace: loopstrata-system/ { print $0; print "---" }' "$ROOT/src/controller/deployment.yaml" |
    sed -e 's|image: registry.example.net/loopstrata/reader@sha256:[0-9a-f]*|image: lt-reader:test|' \
        -e 's|--also-refuse=SET-AT-INSTALLATION|--also-refuse=none|' >"$WORK/reader.yaml"
# kind's API server and node have private addresses only, which the reader refuses already: so `none`.
grep -q -- '--also-refuse=none' "$WORK/reader.yaml" || { echo "deployment.yaml: didn't find the reader's --also-refuse" >&2; exit 1; }
[ "$(grep -c '^kind:' "$WORK/reader.yaml")" = 4 ] || { echo "deployment.yaml: didn't find the reader's four objects" >&2; exit 1; }
k apply -f "$WORK/reader.yaml" >/dev/null

# 4. Two Orgs, a namespace of the platform's own, and the pods that call. No policy selects `controller` and `stranger`: they show what a pod
# reaches without one.
k apply -f - >/dev/null <<'Y'
apiVersion: v1
kind: Namespace
metadata: { name: birch, labels: { loopstrata.org/org: birch } }
---
apiVersion: v1
kind: Namespace
metadata: { name: cedar, labels: { loopstrata.org/org: cedar } }
---
apiVersion: v1
kind: Namespace
metadata: { name: platform-x }
---
apiVersion: v1
kind: Namespace
metadata: { name: lt-node }
---
apiVersion: v1
kind: ConfigMap
metadata: { name: docs, namespace: birch }
data:
  openapi.json: '{"openapi":"3.0.3","servers":[{"url":"http://orders.birch.svc:8080"}],"paths":{"/orders":{"get":{"operationId":"listOrders"}}}}'
  points-to-cedar.json: '{"openapi":"3.0.3","servers":[{"url":"http://orders.cedar.svc:8080"}],"paths":{"/orders":{"get":{"operationId":"listOrders"}}}}'
  points-to-metadata.json: '{"openapi":"3.0.3","servers":[{"url":"https://169.254.169.254.nip.io"}],"paths":{"/x":{"get":{"operationId":"listOrders"}}}}'
---
apiVersion: v1
kind: Service
metadata: { name: api, namespace: birch }
spec: { type: ExternalName, externalName: kubernetes.default.svc.cluster.local }
Y
for ns in birch cedar platform-x; do
    name=orders; [ "$ns" = platform-x ] && name=secret
    k apply -f - >/dev/null <<Y
apiVersion: v1
kind: Pod
metadata: { name: $name, namespace: $ns, labels: { app: $name } }
spec:
  containers: [{ name: web, image: lt-nginx:test, ports: [{ containerPort: 8080 }], volumeMounts: [{ name: docs, mountPath: /usr/share/nginx/html/docs }] }]
  volumes: [{ name: docs, configMap: { name: docs, optional: true } }]
---
apiVersion: v1
kind: Service
metadata: { name: $name, namespace: $ns }
spec: { selector: { app: $name }, ports: [{ port: 8080 }] }
Y
done
k apply -f - >/dev/null <<'Y'
apiVersion: v1
kind: Pod
metadata: { name: listener, namespace: lt-node }
spec:
  hostNetwork: true
  containers: [{ name: web, image: lt-agnhost:test, args: [netexec, --http-port=80, --udp-port=-1] }]
---
apiVersion: v1
kind: Pod
metadata: { name: controller, namespace: loopstrata-system, labels: { app: controller } }
spec:
  automountServiceAccountToken: false
  containers: [{ name: probe, image: lt-probe:test, command: [sleep, "3600"] }]
---
apiVersion: v1
kind: Pod
metadata: { name: stranger, namespace: loopstrata-system, labels: { app: stranger } }
spec:
  automountServiceAccountToken: false
  containers: [{ name: probe, image: lt-probe:test, command: [sleep, "3600"] }]
Y
for ns in birch cedar platform-x lt-node; do k wait --for=condition=Ready --timeout=3m pod --all -n "$ns" >/dev/null; done
k wait --for=condition=Ready --timeout=3m pod/controller pod/stranger -n loopstrata-system >/dev/null
if ! k -n loopstrata-system rollout status deployment/reader --timeout=3m >/dev/null; then
    echo "FAIL  the reader's pods aren't ready: the kubelet's probes may not get through its NetworkPolicy" >&2
    k -n loopstrata-system get pods -l app=reader -o wide >&2
    exit 1
fi
reader=$(k -n loopstrata-system get pods -l app=reader -o jsonpath='{.items[0].metadata.name}')
# A shell beside the reader, in its pod: the same network, so the same NetworkPolicy. The reader's image has no shell.
k -n loopstrata-system debug "pod/$reader" --image=lt-probe:test --image-pull-policy=IfNotPresent --profile=restricted --target=reader \
    -c probe -- sleep 3600 >/dev/null 2>&1
for _ in $(seq 60); do
    [ "$(k -n loopstrata-system get pod "$reader" -o jsonpath='{.status.ephemeralContainerStatuses[0].state.running}')" != "" ] && break
    sleep 2
done

# 5. The tries. Each says what a pod without a policy gets, and what the reader's pod gets.
result() { # what, expected, got
    local mark=PASS
    [ "$2" = "$3" ] || { mark=FAIL; FAILED=1; }
    printf '%s  %-62s expected %-9s got %s\n' "$mark" "$1" "$2" "$3"
}
from() { # pod, container, url: "reached" if anything answered, else "blocked"
    if k -n loopstrata-system exec "$1" -c "$2" -- curl -sk -o /dev/null --connect-timeout 4 --max-time 8 "$3" 2>/dev/null; then echo reached; else echo blocked; fi
}
both() { # what, url, expected from the reader
    result "$1: from a pod without a policy" reached "$(from controller probe "$2")"
    result "$1: from the reader's pod" "$3" "$(from "$reader" probe "$2")"
}
echo "kind $(kind version | cut -d' ' -f2), Kubernetes $(k version -o json | sed -n 's/.*"gitVersion": "\(v[^"]*\)".*/\1/p' | tail -1), node $nodeip, API server $apiip"
result "The kubelet's probes reach the reader: its pods are ready" reached reached # else the script stopped above
dns=blocked
k -n loopstrata-system exec "$reader" -c probe -- nslookup -type=a example.com >/dev/null 2>&1 && dns=reached
result "DNS from the reader's pod, through kube-dns" reached "$dns"
both "A public address, https://example.com" https://example.com/ reached
both "Its own Org's Service, orders.birch" http://orders.birch.svc.cluster.local:8080/ reached
both "Another Org's Service, orders.cedar (only the reader's checks stop it)" http://orders.cedar.svc.cluster.local:8080/ reached
both "A Service in a namespace that isn't an Org's" http://secret.platform-x.svc.cluster.local:8080/ blocked
both "The API server, by its ClusterIP" "https://$apiip/" blocked
both "The API server, on the node" "https://$nodeip:6443/" blocked
both "The kubelet, on the node" "https://$nodeip:10250/" blocked
both "Another port of the node" "http://$nodeip:80/" blocked
both "The metadata address, 169.254.169.254" http://169.254.169.254/ blocked
dnsip=$(k -n kube-system get pods -l k8s-app=kube-dns -o jsonpath='{.items[0].status.podIP}')
both "kube-dns, on a port that isn't DNS (8080, its health)" "http://$dnsip:8080/health" blocked
result "The controller calls the reader" reached "$(from controller probe http://reader.loopstrata-system.svc:8080/healthz)"
result "Another pod in its namespace calls the reader" blocked "$(from stranger probe http://reader.loopstrata-system.svc:8080/healthz)"
mounts() { # namespace, pod: the mounts that the container runtime gave its first container, with "serviceaccount" in them
    local id
    id=$(k -n "$1" get pod "$2" -o jsonpath='{.status.containerStatuses[0].containerID}')
    docker exec "$node" crictl inspect "${id#*://}" | grep -c '"containerPath": "/var/run/secrets/kubernetes.io/serviceaccount"' || true
}
coredns=$(k -n kube-system get pods -l k8s-app=kube-dns -o jsonpath='{.items[0].metadata.name}')
token=none; [ "$(mounts kube-system "$coredns")" -gt 0 ] && token=mounted
result "A service account token in CoreDNS's pod, to show the check sees one" mounted "$token"
token=none; [ "$(mounts loopstrata-system "$reader")" -gt 0 ] && token=mounted
[ -n "$(k -n loopstrata-system get pod "$reader" -o jsonpath='{.spec.volumes}')" ] && token=mounted
result "A service account token in the reader's pod" none "$token"

# 6. The reader itself, asked as the controller asks it.
ask() { # what, org, address, operation, expected answer
    local q got
    q=$(printf '{"org":"%s","address":"%s","operations":["%s"]}' "$2" "$3" "$4")
    got=$(k -n loopstrata-system exec controller -c probe -- curl -s --max-time 30 -H 'Content-Type: application/json' -d "$q" \
        http://reader.loopstrata-system.svc:8080/openapi | tr -d '\n' |
        sed -E 's/,"document":"[^"]*","hash":"[0-9a-f]{64}","server":"[^"]*"//')  # leaves out the trimmed copy, its hash and its server
    result "reader: $1" "$5" "$got"
}
ask "its own Org's document" birch http://orders.birch.svc:8080/docs/openapi.json listOrders '{"found":["listOrders"]}'
ask "another Org's Service" birch http://orders.cedar.svc:8080/docs/openapi.json listOrders \
    '{"refused":"address","why":"name"}'
ask "the API server by name" birch https://kubernetes.default.svc/ x '{"refused":"address","why":"name"}'
ask "an ExternalName alias to the API server" birch http://api.birch.svc:8080/ x '{"refused":"address","why":"alias"}'
ask "a public name for the metadata address" birch https://169.254.169.254.nip.io/ x '{"refused":"address","why":"private"}'
ask "a public name for the API server's ClusterIP" birch "https://$apiip.nip.io/" x '{"refused":"address","why":"private"}'
ask "a document whose server is another Org's" birch http://orders.birch.svc:8080/docs/points-to-cedar.json listOrders \
    '{"refused":"server","why":"name"}'
ask "a document whose server leads to metadata" birch http://orders.birch.svc:8080/docs/points-to-metadata.json listOrders \
    '{"refused":"server","why":"private"}'
ask "a public document" birch https://petstore3.swagger.io/api/v3/openapi.json getPetById '{"found":["getPetById"]}'

if [ "$FAILED" = 0 ]; then echo "all passed"; else echo "some failed" >&2; exit 1; fi
