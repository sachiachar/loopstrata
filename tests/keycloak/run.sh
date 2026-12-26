#!/usr/bin/env bash
# Runs the controller with its driver for Keycloak against a real Keycloak, in a container on this computer. README.md here says what it tries.
# It needs Docker, Go, and KUBEBUILDER_ASSETS. It opens 127.0.0.1 only, and removes the container at the end.
set -euo pipefail
cd "$(dirname "$0")/../.."

IMAGE=quay.io/keycloak/keycloak:26.8.4
PORT=${PORT:-18443}
export KEYCLOAK_URL=https://127.0.0.1:$PORT KEYCLOAK_CONTAINER=loopstrata-keycloak-$$
# Made up for this run, and never printed. The signs at the end of the client's show that the driver escapes them.
KEYCLOAK_ADMIN_PASSWORD=$(openssl rand -hex 16)
KEYCLOAK_CLIENT_SECRET="$(openssl rand -hex 16)+ %&:/="
export KEYCLOAK_ADMIN_PASSWORD KEYCLOAK_CLIENT_SECRET
: "${KUBEBUILDER_ASSETS:?the folder with etcd and kube-apiserver: src/controller/README.md says where to get it}"

WORK=$(mktemp -d)
trap 'docker rm -f -v "$KEYCLOAK_CONTAINER" >/dev/null 2>&1 || true; rm -rf "$WORK"' EXIT
# The API takes http for a Service in the cluster only. Only the test trusts this certificate, and the container's user must read its key.
export KEYCLOAK_CERTIFICATE=$WORK/tls.crt
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=loopstrata-test -addext "subjectAltName=IP:127.0.0.1" -keyout "$WORK/tls.key" -out "$WORK/tls.crt" 2>/dev/null
chmod 755 "$WORK" && chmod 644 "$WORK/tls.key"
# Without --rm: the test stops and starts it, and the realms must still be there. Docker takes the password from the environment.
KC_BOOTSTRAP_ADMIN_USERNAME=root KC_BOOTSTRAP_ADMIN_PASSWORD=$KEYCLOAK_ADMIN_PASSWORD KC_CLI_PASSWORD=$KEYCLOAK_ADMIN_PASSWORD \
  docker run -d --name "$KEYCLOAK_CONTAINER" -p "127.0.0.1:$PORT:8443" -v "$WORK:/tls:ro" -e KC_BOOTSTRAP_ADMIN_USERNAME -e KC_BOOTSTRAP_ADMIN_PASSWORD -e KC_CLI_PASSWORD \
  "$IMAGE" start-dev --https-certificate-file=/tls/tls.crt --https-certificate-key-file=/tls/tls.key >/dev/null
answers() { curl -sf -o /dev/null --cacert "$KEYCLOAK_CERTIFICATE" "$KEYCLOAK_URL/realms/master"; }
for _ in $(seq 60); do
  answers && break
  sleep 2
done
answers || { echo "Keycloak doesn't start"; docker logs "$KEYCLOAK_CONTAINER" | tail -20; exit 1; }

# What an operator does once: the controller's client, as the skill driver-keycloak says.
kc() { docker exec -i "$KEYCLOAK_CONTAINER" /opt/keycloak/bin/kcadm.sh "$@"; }
kc config credentials --server http://localhost:8080 --realm master --user root 2>/dev/null
client=$(kc create clients -r master -i -f - <<JSON
{"clientId": "loopstrata-controller", "secret": "$KEYCLOAK_CLIENT_SECRET", "publicClient": false, "serviceAccountsEnabled": true,
 "standardFlowEnabled": false, "directAccessGrantsEnabled": false, "attributes": {"client.use.lightweight.access.token.enabled": "true"}}
JSON
)
kc add-roles -r master --uusername service-account-loopstrata-controller --rolename create-realm
scope=$(kc get client-scopes -r master --fields id,name --format csv --noquotes | sed -n 's/,kc-admin-api$//p')
kc update "clients/$client/default-client-scopes/$scope" -r master

echo "Keycloak ${IMAGE##*:}, $(date -u +%FT%TZ)"
cd src/controller
go test -count=1 -v -run TestWithARealKeycloak ./drivers/identity/keycloak/try
# What agent-proxy checks of a user's token, with realms of its own.
cd ../proxy
go test -count=1 -v -run TestTokensOfARealKeycloak ./tokens
