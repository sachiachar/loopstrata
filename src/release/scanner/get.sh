#!/usr/bin/env bash
# Takes the program Trivy out of the image that the Dockerfile here names by its digest: get.sh <where to put it>. It needs Docker.
set -euo pipefail
image=$(sed -n 's/^FROM //p' "$(dirname "$0")/Dockerfile")
[[ "$image" =~ @sha256:[0-9a-f]{64}$ ]] || { echo "::error::no digest: $image"; exit 1; }
docker cp "$(docker create "$image")":/usr/local/bin/trivy "$1"
