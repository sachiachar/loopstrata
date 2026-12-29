# The identity broker, in Go

This is the program that [IDENTITY-BROKER.md](../../docs/IDENTITY-BROKER.md) describes. It adds the user's token to an agent's calls, outside the agent's sandbox. **It [ran on a cluster](../../tests/two-customers/README.md#results) with the real Substrate, Keycloak and agentgateway, for a test agent.** [The controller writes its routes](../../docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker). It keeps no audit record, so an Org with an `audit` gets `NotRecorded`.

| Here | What |
|---|---|
| [proof/](proof/) | Which sandbox calls: [the check of Substrate's token](../../docs/IDENTITY-BROKER.md#a-call-step-by-step), and its issuer's keys. A call with a known key never waits for the issuer |
| [view/](view/) | [What the broker knows of the cluster](../../docs/IDENTITY-BROKER.md#its-view-of-the-cluster): Holds, each Org's routes and each agent's credential. `Find` gives the agent of a sandbox |
| [exchange/](exchange/) | [The user's token for one gateway](../../docs/IDENTITY-BROKER.md#the-exchange): the checks before and after, and how long it's kept |
| [serve/](serve/) | [The path of a call](../../docs/IDENTITY-BROKER.md#the-order-of-the-checks). `serve.go` has its steps. Also [the headers](../../docs/IDENTITY-BROKER.md#headers), [the limits](../../docs/IDENTITY-BROKER.md#limits), the answers and the decision log |
| [metrics/](metrics/) | [What it counts](../../docs/IDENTITY-BROKER.md#metrics), for the people who run it |
| [cmd/identity-broker/](cmd/identity-broker/) | The program: its flags, its two ports, and [how it ends](../../docs/IDENTITY-BROKER.md#replacing-it) |
| [src/requestid/](../requestid/) | Opens the request's id. `agent-proxy` seals it with the same code |
| [src/controller/routes/](../controller/routes/) | The format of `routes-<org>`, which the controller writes |
| [src/controller/follow/](../controller/follow/) | The watches, the lists and the view's age. `agent-proxy` uses it too |
| [policies/identity-broker-rights.yaml](../../policies/identity-broker-rights.yaml) | Its rights in Kubernetes. It only reads. The tests run with them |

It's a Go module of its own. A test checks which of the controller's packages are in it.

## Run it

### In a cluster

[deployment.yaml](deployment.yaml) has two replicas, the Service and a NetworkPolicy. **Only daily images are published, for tests:** no release has one yet. On 29 Dec 2026, [a cluster pulled one by its digest](https://github.com/sachiachar/loopstrata/issues/99#issuecomment-8171468882), without a pull secret. It started, but it served no request. [The controller's README](../controller/README.md#the-images) says how the images are made, and how to check one. Set the image's digest. Then make the Secret `identity-broker` in the namespace `loopstrata-broker`:

| Key | What |
|---|---|
| `tls.crt`, `tls.key` | The certificate and the key for the broker's name. Substrate's egress gateway must trust its authority: [the limits](../../docs/IDENTITY-BROKER.md#three-limits-of-substrate) |
| `broker.key` | The broker's private key |
| `signing.pub` | The public part of `agent-proxy`'s signing key. [How to make both](../../docs/AGENT-PROXY.md#the-requests-id) |

Give the controller the broker's address with `--identity-broker`. [tests/two-customers/run.sh](../../tests/two-customers/run.sh) does all this for a test, with a private authority.

### Outside a cluster

It needs a kubeconfig, and these files:
- a certificate with its key, for the broker's name;
- the authorities that sign the certificate of Substrate's issuer;
- the broker's private key, and `agent-proxy`'s public one ([how to make them](../../docs/AGENT-PROXY.md#the-requests-id)).

```sh
cd src/broker
go run ./cmd/identity-broker --kubeconfig <file> --certificate <file> --certificate-key <file> \
  --proof-authorities <file> --broker-key <file> --proxy-key <file>
go run ./cmd/identity-broker --help     # every flag
```

| Port | Answers |
|---|---|
| 8443 | Agents, through Substrate's egress gateway: `/model/…` and `/mcp`, over TLS |
| 9090 | `/healthz`, `/readyz` and [`/metrics`](../../docs/IDENTITY-BROKER.md#metrics). `/readyz` fails while the view is old, without the issuer's keys, and after `SIGTERM`. The metrics need no token, so [the NetworkPolicy](deployment.yaml) lets in only the node, and namespaces with the label `loopstrata.org/collects-metrics: "true"` |

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one. Those of `cmd/` also need an API server, as [the controller's](../controller/README.md#run-the-tests) do: set `KUBEBUILDER_ASSETS`. Without it, they're skipped. In CI they fail instead.

```sh
cd src/broker
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race ./...
```

They take about half a minute. They run the whole program, with an API server and stand-ins for the products. At the end, they search its logs for each token and id that they used.

The tests here have no real product. [The run on a cluster](../../tests/two-customers/README.md) has them.

**Not tried:**
- the load that [the limits](../../docs/IDENTITY-BROKER.md#limits) allow, and the time that the broker adds to a call;
- whether Keycloak refuses a user's token that has expired. The broker refuses such a token itself.
