#!/usr/bin/env bash
# Runs agent-proxy's own way to a sandbox (src/proxy/sandboxes) with the real Substrate: its test runs in a pod, with an API server of its own.
# If Substrate's router doesn't let agent-proxy's account in, it restarts the router twice: to let the pod in, and to set its flags back.
# With a real agent-proxy on the cluster, it does neither, and stops. If the router lets that account in already, it can run beside the real one.
#   ENVTEST=<folder with kube-apiserver and etcd for linux/amd64> [NODE=<the pod's node>] sandboxes.sh [Replies|Tunnels|Hold|Death]...
export -n LINODE_TOKEN
. "$(dirname "$0")/actors.sh"
. "$HERE/router.sh"
need go
[ -x "${ENVTEST:-}/kube-apiserver" ] && [ -x "$ENVTEST/etcd" ] || stop "ENVTEST must have kube-apiserver and etcd for linux/amd64: README.md says where they are"
[ $# -gt 0 ] || set -- Replies Tunnels Hold Death
for t in "$@"; do case $t in Replies | Tunnels | Hold | Death) ;; *) stop "no test called $t" ;; esac; done

# The image: the test broker's, and the test with what it reads. The folders are as in the repository.
root=$WORK/root/test
mkdir -p "$root/bin" "$root/src/proxy/sandboxes"
cp "$ENVTEST/kube-apiserver" "$ENVTEST/etcd" "$root/bin/"
cp -R "$REPO/crds" "$root/crds"
(cd "$REPO/src/proxy" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -trimpath -o "$root/sandboxes.test" ./sandboxes)
chmod -R a+rX "$WORK/root"
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/root" -cf "$WORK/layer.tar" test
"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 &
started+=($!)
for _ in {1..30}; do if "$DIR/bin/crane" catalog localhost:5001 >/dev/null 2>&1; then break; fi; sleep 1; done
tested=$("$DIR/bin/crane" append --platform linux/amd64 --base "$image" --new_layer "$WORK/layer.tar" --new_tag localhost:5001/sandboxes-test:1)
[[ $tested =~ @sha256:[0-9a-f]{64}$ ]] || stop "crane gave no digest: $tested"

allow
k -n loopstrata-proxy patch deployment test-client --patch-file /dev/stdin >/dev/null <<Y
spec:
  strategy: { type: Recreate, rollingUpdate: null }
  template:
    spec:
      nodeSelector: { $([ -z "${NODE:-}" ] || echo "kubernetes.io/hostname: $NODE") }
      containers:
        - name: client
          image: $tested
          workingDir: /test/src/proxy/sandboxes
          env:
            - { name: KUBEBUILDER_ASSETS, value: /test/bin }
            - { name: SUBSTRATE_ROUTER, value: "atenet-router.ate-system.svc:8444" }
          resources: { requests: { cpu: 200m, memory: 700Mi }, limits: { memory: 2Gi } }
          volumeMounts: [{ name: tmp, mountPath: /tmp }]
      volumes: [{ name: tmp, emptyDir: {} }]
Y
k -n loopstrata-proxy rollout status deployment/test-client --timeout=5m >/dev/null

# Agents listen on a port of 1024 or more.
template proxy-agent "" "s|args: \[agent\]|args: [agent, -listen=:8080]|; s|port: 80 |port: 8080 |"
golden proxy-agent || true
SANDBOX_TEMPLATE=proxy-agent sandbox proxy-one proxy-two
record proxy-sandboxes
failed=0
for t in "$@"; do
    [ "$t" != Death ] || SANDBOX_TEMPLATE=proxy-agent sandbox proxy-one proxy-two
    killed=
    while IFS= read -r line; do
        case $line in
        "KILL "*) id=${line#KILL } killed=1; kill_worker proxy-one ;;
        *"SAW "*) note "      ${line#*SAW }" ;;
        "--- "* | *_test.go:*) note "      $line" ;;
        PASS) note "PASS  $t" ; passed=1 ;;
        *) say "      $line" ;;
        esac
    done < <(k -n loopstrata-proxy exec deployment/test-client -- /test/sandboxes.test -test.v -test.timeout 8m -test.run "^TestSubstrate$t\$" 2>&1)
    [ -n "${passed:-}" ] || { note "FAIL  $t"; failed=1; }
    passed=
    if [ -n "$killed" ]; then
        SANDBOX_TEMPLATE=proxy-agent sandbox proxy-two
        n=$(through test-client proxy-two -port 8080 -path "/arrived?id=$id" -limit 60s | jq -r '.body | fromjson | .arrived' 2>/dev/null || echo unknown)
        note "      the message whose worker died arrived $n time(s)"
        [ "$n" = 1 ] || failed=1
    fi
done
exit $failed
