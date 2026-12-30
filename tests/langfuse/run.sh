#!/usr/bin/env bash
# Runs the controller with its driver for Langfuse against a real Langfuse. README.md here says what it tries.
#   run.sh             Langfuse in containers on this computer. It needs Docker, and about 4 GB for the images
#   run.sh --cluster   Langfuse in a namespace of the throwaway test cluster of tests/cluster. It needs kubectl, and that cluster's
#                      kubeconfig, which up.sh keeps. It never uses KUBECONFIG, so that no other cluster gets Langfuse by mistake
# Both need Go and KUBEBUILDER_ASSETS: the API server and the controller run on this computer. Langfuse is reached on 127.0.0.1 only.
# At the end, the script removes Langfuse and its data: the containers, or the namespace.
#
# The Org comes first: Langfuse needs its uid when it starts. So the test starts Langfuse itself, with control.sh, once it has made the Org.
set -euo pipefail
cd "$(dirname "$0")/../.."

export PORT=${PORT:-13000} # and the next one, for the gateway
export LANGFUSE_CONTROL=$PWD/tests/langfuse/control.sh LANGFUSE_WHERE=compose
case ${1-} in --cluster) LANGFUSE_WHERE=cluster ;; '') ;; *) echo "run.sh [--cluster]" >&2; exit 2 ;; esac
# Made up for this run, and never printed.
STORES=$(openssl rand -hex 16) ENCRYPTION=$(openssl rand -hex 32) ADMIN="Aa1-$(openssl rand -hex 16)"
export STORES ENCRYPTION ADMIN
: "${KUBEBUILDER_ASSETS:?the folder with etcd and kube-apiserver: src/controller/README.md says where to get it}"

if [ "$LANGFUSE_WHERE" = compose ]; then
    export COMPOSE_PROJECT_NAME=loopstrata-langfuse-$$ COMPOSE_FILE=$PWD/tests/langfuse/compose.yml
    trap 'PROJECT_ID=x docker compose down -v >/dev/null 2>&1 || true' EXIT
    # Before the test, so that a slow download doesn't count as a Langfuse that doesn't start.
    PROJECT_ID=x docker compose pull -q
else
    # The file of tests/cluster/lib.sh, and no other.
    export KUBECONFIG=${LOOPSTRATA_CLUSTER_DIR:-$HOME/.loopstrata-test-cluster}/kubeconfig
    [ -f "$KUBECONFIG" ] || { echo "no test cluster: $KUBECONFIG is missing. tests/cluster/README.md says how to make one" >&2; exit 1; }
    export LANGFUSE_NAMESPACE=trial-langfuse-$$ LANGFUSE_FORWARD
    LANGFUSE_FORWARD=$(mktemp)
    k() { "${KUBECTL:-kubectl}" --request-timeout=60s "$@"; }
    k get namespace default >/dev/null || { echo "the test cluster doesn't answer" >&2; exit 1; }
    clean_up() { # nothing here may stop it: the namespace must go
        set +e
        if [ -s "$LANGFUSE_FORWARD" ]; then kill "$(cat "$LANGFUSE_FORWARD")" 2>/dev/null; fi
        if [ -s "$LANGFUSE_FORWARD.gateway" ]; then kill "$(cat "$LANGFUSE_FORWARD.gateway")" 2>/dev/null; fi
        rm -f "$LANGFUSE_FORWARD" "$LANGFUSE_FORWARD.gateway"
        k delete namespace "$LANGFUSE_NAMESPACE" --wait=false >/dev/null 2>&1 || echo "DELETE THE NAMESPACE $LANGFUSE_NAMESPACE in the test cluster" >&2
    }
    trap clean_up EXIT
    k create namespace "$LANGFUSE_NAMESPACE" >/dev/null
    k label namespace "$LANGFUSE_NAMESPACE" loopstrata.org/test=langfuse >/dev/null
    printf 'STORES=%s\nENCRYPTION=%s\nADMIN=%s\nNEXTAUTH_URL=http://127.0.0.1:%s\n' "$STORES" "$ENCRYPTION" "$ADMIN" "$PORT" |
        k --namespace "$LANGFUSE_NAMESPACE" create secret generic values --from-env-file=/dev/stdin >/dev/null
    # The stores start, and the images come, while Go builds the test.
    k --namespace "$LANGFUSE_NAMESPACE" apply -f tests/langfuse/cluster.yaml >/dev/null
fi

echo "Langfuse 4.101.0, in $LANGFUSE_WHERE, $(date -u +%FT%TZ)"
cd src/controller
go test -count=1 -v -timeout 30m -run TestWithARealLangfuse ./drivers/traces/langfuse/try
