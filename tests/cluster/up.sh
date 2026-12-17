#!/usr/bin/env bash
# Makes the whole test cluster: the cluster, its checks, Substrate 1.0.1 and the test image. Run it again if a step fails.
set -euo pipefail
set +x                                      # a trace would print the token
token=${LINODE_TOKEN-}
export -n token
unset LINODE_TOKEN                          # only create.sh needs it
here=$(cd "$(dirname "$0")" && pwd)
for tool in curl jq go git; do command -v $tool >/dev/null || { echo "STOP  $tool is needed, and isn't installed" >&2; exit 1; }; done
"$here/cost.sh"
LINODE_TOKEN=$token "$here/create.sh"
for step in preflight network-check install image; do
    echo "== $step"
    "$here/$step.sh" || { echo "STOP  $step failed. THE CLUSTER STILL COSTS MONEY: fix it and run up.sh again, or run destroy.sh" >&2; exit 1; }
done
echo "Ready. Run the tests: $here/broker-tests.sh and $here/questions.sh. Then $here/destroy.sh"
