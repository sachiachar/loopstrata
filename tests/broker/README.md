# The test broker

A small program that finds out whether [the identity broker's design](../../docs/IDENTITY-BROKER.md) works on a real Substrate, before the real broker is written. It answers the [four tests](../../docs/IDENTITY-BROKER.md#test-first).

**Never use it for real agents.** It checks who calls, and forwards. It doesn't exchange tokens, see Holds or keep an audit record.

| Command | Does |
|---|---|
| `broker` | Checks Substrate's proof and the sealed id, then forwards `/model` and `/mcp` |
| `upstream` | Plays a model and an MCP server that can be slow |
| `agent` | Runs the tests from inside a sandbox, and says what passed |
| `through` | Sends requests to a sandbox as [`agent-proxy`](../../docs/AGENT-PROXY.md#choosing-a-sandbox) will: through a tunnel at Substrate's router, with its pod's own certificate. It never sends one again |
| `keys`, `seal` | Make the broker's keys, and an id like [`agent-proxy`'s](../../docs/AGENT-PROXY.md#the-requests-id), but in a simpler form and not signed |

## On this computer

You need Go 1.26 or newer. It uses nothing but Go's standard library.

```sh
go test ./...
# With 2,000 streams, and the report. It needs many open files.
ulimit -n 60000; LOAD=2000 go test -count=1 -run OneOfTwo -v .
```

These tests play Substrate's part, as its docs describe it. **So they show that the program works, and not that the design does.** [A cluster](#results) shows that.

## On a cluster

[tests/cluster](../cluster/README.md) makes a throwaway cluster on Akamai Cloud and does all of this with scripts. To do it by hand, you need:
- Kubernetes 1.37 or newer, with Substrate 1.1.0 and its `kubectl-ate`. [Its quickstart](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/get-started/quickstart.md) makes one on your computer with Docker. Install it with
  `--ingress-allowed-spiffe-ids=spiffe://cluster.local/ns/ate-system/sa/atenet-client`, as it says there, so that you can reach the sandboxes.
- A registry that the cluster can read. A cluster that applies network policies, if you want to test that part too.

**1. Build the image,** and push it. Substrate wants its digest.

```sh
docker buildx build --platform linux/amd64,linux/arm64 --push -t registry.example.net/broker-test:1 .
IMAGE=registry.example.net/broker-test@sha256:...          # what the push printed
WORKER_IMAGE=$(kubectl get workerpools -A -o jsonpath='{.items[0].spec.workerImage}')
```

A cluster without a WorkerPool gives no `WORKER_IMAGE`: the installer makes one only for Substrate's demos. Then use `ghcr.io/agent-substrate/substrate/ateworker-gvisor:v1.1.0`, with its digest.

**2. Start the broker, the upstream and the workers.**

```sh
go build -o broker-test . && ./broker-test keys
sed "s|IMAGE|$IMAGE|" deploy/broker.yaml | kubectl apply -f -
kubectl -n broker-test create secret generic broker-key --from-file=broker.key
sed "s|WORKER_IMAGE|$WORKER_IMAGE|" deploy/workers.yaml | kubectl apply -f -
kubectl -n broker-test rollout status deploy/broker
```

**3. Make the two sandboxes,** `one` and `two`.

```sh
kubectl ate create atespace broker-test
sed "s|IMAGE|$IMAGE|" deploy/template.yaml | kubectl ate create actor-template -f -
for a in one two; do
  kubectl ate create actor $a -a broker-test --template agent
  kubectl ate create egress-policy $a -a broker-test -f deploy/egress.yaml
  kubectl ate resume actor $a -a broker-test
done
kubectl ate proxy actor one 8001:80 -a broker-test &
kubectl ate proxy actor two 8002:80 -a broker-test &
```

**4. Run the tests.** Each ends with `PASSED` or `FAILED`.

```sh
ONE=$(./broker-test seal -sandbox broker-test/one); TWO=$(./broker-test seal -sandbox broker-test/two); OLD=$(./broker-test seal -sandbox broker-test/one -ttl -1m)

# The proof, from both sides.
curl -N "localhost:8001/proof?me=broker-test/one&other=broker-test/two&id=$ONE&otherid=$TWO&expired=$OLD"
curl -N "localhost:8002/proof?me=broker-test/two&other=broker-test/one&id=$TWO&otherid=$ONE"

# The streams, with 4 minutes of silence.
curl -N "localhost:8001/streams?id=$ONE&silence=4m"

# The load: 1,000 streams from each sandbox. When it says so, stop a replica in a third window. Without --force it ends in order:
#   kubectl -n broker-test delete pod --force $(kubectl -n broker-test get pod -l app=broker -o name | head -1 | cut -d/ -f2)
curl -N "localhost:8001/load?id=$ONE&streams=1000" & curl -N "localhost:8002/load?id=$TWO&streams=1000"; wait
```

**5. Remove it all.**

```sh
for a in one two; do kubectl ate suspend actor $a -a broker-test; kubectl ate delete actor $a -a broker-test; done
kubectl ate delete actor-template agent -a broker-test; kubectl ate delete atespace broker-test
kubectl delete ns broker-test broker-test-workers; rm broker.key broker.pub broker-test
```

### Through the real gateways

The second test should also go through your model gateway and tool gateway. Offer the upstream there as a model in OpenAI's format and as an MCP server, then give the broker their addresses with `-model` and `-mcp`. A token for both goes in a file,
named with `-gateway-token-file`. Use a token for a test user, and take it from a Secret. Add `&mcp=<path>` and `&model=<name>` to the `/streams` call if your gateways want others.

### The encryption

1. Choose a name in a domain of yours, such as `broker.example.net`. Get a public certificate for it, and let the name lead to the broker's Service inside the cluster.
2. Give the broker `-tls-cert` and `-tls-key`, and the Service the port 443.
3. In `deploy/egress.yaml`, change the first rule from `http` to `https`, with that name only. In `deploy/template.yaml`, change `BROKER_URL`. Make the sandboxes again.
4. Run `/proof` and `/streams` again.

## Results

Write down each run here: the date, the versions, what passed, and the report of what didn't.

| Date | Kubernetes, Substrate, dataplane | Proof | Streams | Load | Encryption |
|---|---|---|---|---|---|
| 17 Dec 2026 | 1.37.4 (LKE), 1.0.1, Envoy | Passed, 19 checks from two sandboxes | Passed, with 4 minutes of silence | Passed, twice. Half of the calls gain 0.6 to 0.8 ms | Not run |
| 27 Dec 2026 | 1.37.4 (LKE), 1.1.0, Envoy | Passed, 19 checks from two sandboxes | Passed, with 4 minutes of silence | Passed, twice. Half of the calls gain 0.7 to 0.8 ms | Not run |

- [The numbers](../cluster/README.md#results) are with the scripts that made this run.
- **A replica that died suddenly left its streams hanging,** without an end or an error. [What follows from that](../../docs/IDENTITY-BROKER.md#when-a-replica-ends).
- Behind the broker was this program's own `upstream`. [The real gateways](#through-the-real-gateways) weren't tried.
