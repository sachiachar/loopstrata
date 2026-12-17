#!/usr/bin/env bash
# Are network policies applied? It tries: a call must arrive, and must stop arriving once a policy forbids it.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
need_cluster
# shellcheck disable=SC2317,SC2329
clean() { k delete namespace network-check --ignore-not-found --wait=false >/dev/null || true; finish; }
trap clean EXIT

k create namespace network-check --dry-run=client -o yaml | k apply -f - >/dev/null
k apply -f "$HERE/network-check.yaml" >/dev/null
k -n network-check wait --for=condition=Ready pod/server pod/client --timeout=5m >/dev/null
ip=$(k -n network-check get pod server -o jsonpath='{.status.podIP}')
call() { k -n network-check exec client -- /agnhost connect "$ip:8080" --timeout=3s >/dev/null 2>&1; }
call || stop "one pod can't reach another, even without a policy"
k apply -f - >/dev/null <<Y
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: closed, namespace: network-check }
spec: { podSelector: { matchLabels: { app: server } }, policyTypes: [Ingress] }
Y
for _ in 1 2 3 4 5 6 7 8 9 10; do
    if ! call; then say "PASS  network policies are applied"; exit 0; fi
    sleep 2
done
stop "a policy that forbids it doesn't stop a call. Substrate and the broker rely on that"
