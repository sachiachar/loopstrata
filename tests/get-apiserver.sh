#!/usr/bin/env bash
# For CI: gets a real API server and etcd, for the tests that need them, and says where they are in KUBEBUILDER_ASSETS.
# The hash is the one controller-tools publishes.
set -euo pipefail

version=v1.37.0
sha512=1d1c453633b72c161a5d5a886cde7ac850be1a2ac796a9e1d4ffacacc64868295bdd2d57aa66cd0c158f5ce510f5dfe3fbc61ac21bd3dcfb875bd70658aa663a

curl -fsSL -o "$RUNNER_TEMP/envtest.tgz" "https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-$version/envtest-$version-linux-amd64.tar.gz"
echo "$sha512  $RUNNER_TEMP/envtest.tgz" | sha512sum --check
mkdir "$RUNNER_TEMP/envtest"
tar -xzf "$RUNNER_TEMP/envtest.tgz" -C "$RUNNER_TEMP/envtest" --strip-components=2
echo "KUBEBUILDER_ASSETS=$RUNNER_TEMP/envtest" >> "$GITHUB_ENV"
