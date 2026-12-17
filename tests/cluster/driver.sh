#!/usr/bin/env bash
# Runs the controller's driver for Substrate on the cluster, in a pod with the controller's account, rights and admission policies.
# Substrate must know the controller, and have its credential provider: run install.sh with CONTROLLER=1. image.sh must have run too.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
lock
need_cluster
need go
mkdir -p "$DIR/results" "$WORK/root" "$WORK/docker"
[ -x "$DIR/bin/crane" ] || stop "run image.sh first: it makes the registry, and crane"
k -n ate-system get deployment k8s-credential-provider >/dev/null || stop "Substrate has no credential provider. Run CONTROLLER=1 install.sh"

"$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
started+=($!)
for i in {1..30}; do
    if curl -q -fs http://localhost:5001/v2/ >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer: $(cat "$WORK/forward")"
    sleep 1
done
(cd "$REPO/src/controller" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/root/try" ./drivers/sandboxes/substrate/try)
chmod 755 "$WORK/root/try"
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/root" -cf "$WORK/layer.tar" try
export DOCKER_CONFIG=$WORK/docker           # your own registries' passwords stay out of this
image=$("$DIR/bin/crane" append --platform linux/amd64 --base gcr.io/distroless/static-debian12:nonroot --new_layer "$WORK/layer.tar" --new_tag localhost:5001/driver-try:1)
[[ $image =~ ^localhost:5001/driver-try@sha256:[0-9a-f]{64}$ ]] || stop "crane gave no digest: $image"

k apply -f "$REPO/policies/controller-rights.yaml" -f "$REPO/policies/controller.yaml" -f "$REPO/policies/controller-substrate.yaml" >/dev/null
k -n loopstrata-system create serviceaccount stranger --dry-run=client -o yaml | k apply -f - >/dev/null
# The volume is the one of deployment.yaml, so that this tries it too.
volume=$(k create --dry-run=client -o json -f "$REPO/src/controller/deployment.yaml" | jq -cs '[.[] | (.items // [.])[] | select(.kind == "Deployment")][0].spec.template.spec.volumes')
run() { # run <account> [argument]
    k -n loopstrata-system delete pod "try-$1" --ignore-not-found >/dev/null
    jq -n --arg a "$1" --arg x "${2-}" --arg i "$image" --argjson v "$volume" '{apiVersion: "v1", kind: "Pod", metadata: {name: "try-\($a)", namespace: "loopstrata-system"},
        spec: {serviceAccountName: $a, restartPolicy: "Never", volumes: $v, securityContext: {runAsNonRoot: true, runAsUser: 65532, seccompProfile: {type: "RuntimeDefault"}},
        containers: [{name: "try", image: $i, command: (["/try"] + [$x | select(. != "")]), volumeMounts: [{name: "substrate", mountPath: "/run/substrate", readOnly: true}],
        securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: ["ALL"]}}}]}}' | k apply -f - >/dev/null
    k -n loopstrata-system wait pod "try-$1" --for=jsonpath='{.status.phase}'=Running --timeout=2m >/dev/null 2>&1 || true
    k -n loopstrata-system logs -f "try-$1"
    for i in {1..30}; do
        phase=$(k -n loopstrata-system get pod "try-$1" -o jsonpath='{.status.phase}')
        case $phase in Succeeded | Failed) break ;; esac
        sleep 2
    done
    [ "$phase" = Succeeded ]
}
{
    say "The driver for Substrate, $(date -u +%FT%TZ)"
    k get nodes -o json | jq -r '.items[] | "\(.status.nodeInfo.kubeletVersion), \(.status.nodeInfo.kernelVersion), \(.status.nodeInfo.containerRuntimeVersion)"'
    ok=0
    run stranger stranger || ok=1
    run controller || ok=1
    # What the provider itself says it has loaded. Its page answers on its own loopback only.
    pod=$(k -n ate-system get pods -l app=k8s-credential-provider --field-selector=status.phase=Running --sort-by=.metadata.creationTimestamp -o name | tail -1)
    "$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward "$pod" 4041:4040 >"$WORK/status" 2>&1 9>&- &
    started+=($!)
    for i in {1..20}; do
        if curl -q -fs -o "$WORK/loaded" "http://localhost:4041/statusz?format=json"; then break; fi
        sleep 1
    done
    say "What the provider has loaded:"
    jq -c .policy_grant_details "$WORK/loaded" || ok=1
    # Every entry of these tries must be there with our label, and at least the two of this run.
    jq -e '[.policy_grant_details | to_entries[] | select(.key | startswith("try-")) | .value[] | .match_labels == {"loopstrata.org/credential": "true"}] | length >= 2 and all' "$WORK/loaded" >/dev/null || ok=1
    [ $ok = 0 ] && say "DRIVER PASSED" || say "DRIVER FAILED"
} 2>&1 | tee "$DIR/results/driver-$(date -u +%Y%m%d-%H%M%S).txt"
grep -q "DRIVER PASSED" "$(ls -t "$DIR"/results/driver-* | head -1)"
