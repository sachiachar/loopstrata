#!/usr/bin/env bash
# Runs the controller with its driver for Langfuse against a real Langfuse, in containers on this computer. README.md here says what it tries.
# It needs Docker, Go, and KUBEBUILDER_ASSETS. It opens 127.0.0.1 only, and removes the containers and their data at the end.
#
# The Org comes first: Langfuse needs its uid when it starts. So the test starts Langfuse itself, once it has made the Org.
set -euo pipefail
cd "$(dirname "$0")/../.."

export PORT=${PORT:-13000}
export LANGFUSE_COMPOSE=$PWD/tests/langfuse/compose.yml COMPOSE_PROJECT_NAME=loopstrata-langfuse-$$
# Made up for this run, and never printed.
STORES=$(openssl rand -hex 16) ENCRYPTION=$(openssl rand -hex 32) ADMIN="Aa1-$(openssl rand -hex 16)"
export STORES ENCRYPTION ADMIN
: "${KUBEBUILDER_ASSETS:?the folder with etcd and kube-apiserver: src/controller/README.md says where to get it}"

trap 'PROJECT_ID=x docker compose -f "$LANGFUSE_COMPOSE" down -v >/dev/null 2>&1 || true' EXIT
# Before the test, so that a slow download doesn't count as a Langfuse that doesn't start.
PROJECT_ID=x docker compose -f "$LANGFUSE_COMPOSE" pull -q

echo "Langfuse 4.101.0, $(date -u +%FT%TZ)"
cd src/controller
go test -count=1 -v -run TestWithARealLangfuse ./drivers/traces/langfuse/try
