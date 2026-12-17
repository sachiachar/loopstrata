#!/usr/bin/env bash
# Builds the test broker's image without Docker, and puts it in a registry inside the cluster. It's the image that tests/broker/Dockerfile makes.
export -n LINODE_TOKEN
. "$(dirname "$0")/lib.sh"
lock
need_cluster
need go
crane=github.com/google/go-containerregistry/cmd/crane@v0.22.1
base=gcr.io/distroless/static-debian12:nonroot
port=${REGISTRY_PORT:-5001}

if [ -z "${REGISTRY_PORT:-}" ]; then        # the tests bring a registry of their own
    k apply -f "$HERE/registry.yaml"
    k -n ate-system rollout status deployment/kind-registry --timeout=5m
    k -n ate-system rollout status daemonset/kind-registry-mirror --timeout=5m
    "$KUBECTL" --kubeconfig "$KUBE" -n ate-system port-forward service/kind-registry 5001:5000 >"$WORK/forward" 2>&1 9>&- &
    started+=($!)
fi
for i in {1..30}; do
    if curl -q -fs "http://localhost:$port/v2/" >/dev/null; then break; fi
    [ "$i" -lt 30 ] || stop "the registry doesn't answer on localhost:$port: $(cat "$WORK/forward" 2>/dev/null)"
    sleep 1
done

mkdir -p "$WORK/root" "$WORK/docker" "$DIR/bin"
(cd "$REPO/tests/broker" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/root/broker" . && CGO_ENABLED=0 go build -trimpath -o "$DIR/bin/broker-test" .)
chmod 755 "$WORK/root/broker"
COPYFILE_DISABLE=1 tar --format ustar --numeric-owner -C "$WORK/root" -cf "$WORK/layer.tar" broker
[ -x "$DIR/bin/crane" ] || GOBIN="$DIR/bin" CGO_ENABLED=0 go install "$crane"
# An empty folder, so that your own registries' passwords stay out of this.
export DOCKER_CONFIG=$WORK/docker
built=$("$DIR/bin/crane" append --platform linux/amd64 --base $base --new_layer "$WORK/layer.tar" --new_tag "localhost:$port/broker-test:base")
image=$("$DIR/bin/crane" mutate --entrypoint /broker --tag "localhost:$port/broker-test:1" "$built")
[[ $image =~ ^localhost:$port/broker-test@sha256:[0-9a-f]{64}$ ]] || stop "crane gave no digest: $image"
remember '.image = $i' --arg i "$image"
say "The image is $image"
