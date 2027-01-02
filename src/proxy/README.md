# `agent-proxy`, in Go

This is the start of the proxy that [AGENT-PROXY.md](../../docs/AGENT-PROXY.md) describes: the only way in to an agent. **Only its view of the cluster, its checks of tokens and roles, its reading of a message, its way to a sandbox, its port for users, its address for the controller, and [the request's id](../../docs/AGENT-PROXY.md#the-requests-id) are built.** It keeps no audit record yet, so an Org with an `audit` gets `NotReady` for each message. [The identity broker](../broker/README.md) opens the id. The two programs [ran together on a cluster](../../tests/two-customers/README.md#results), with a test agent. [Issue 180](https://github.com/sachiachar/loopstrata/issues/180) has the parts, in their order.

| Here | What |
|---|---|
| [view/](view/) | [What the proxy knows of the cluster](../../docs/AGENT-PROXY.md#its-view-of-the-cluster), and how old that is. `Look` runs a function with the view, which doesn't change meanwhile. With an old view it refuses. `Stopped` says whether a Hold or a deletion stops an agent. `Denied` says [who may not use it](../../docs/AGENT-PROXY.md#who-may-use-an-agent) |
| [src/controller/follow/](../controller/follow/) | The watches, the lists and the view's age. The identity broker uses it too. [table.go](../controller/follow/table.go) has the rules by which the view never goes back |
| [tokens/](tokens/) | [The checks of a user's token](../../docs/AGENT-PROXY.md#what-it-checks), and the issuers' keys. It knows no identity product: the record `signin-<org>` says how a token looks |
| [message/](message/) | [Reads a user's message](../../docs/AGENT-PROXY.md#the-message) and [an agent's reply](../../docs/AGENT-PROXY.md#the-reply), and writes each again. `Read` gives a message's new text, or `BadMessage` or `TooLarge`. `Reply` gives a reply's. [a2a.go](message/a2a.go) has A2A 1.0's fields |
| [sandboxes/](sandboxes/) | [Chooses a sandbox](../../docs/AGENT-PROXY.md#choosing-a-sandbox), and sends the message once. `Send` gives the reply, or a `Refused` with the answer's name. `Run` asks the sandboxes if they answer, and [ends requests](../../docs/AGENT-PROXY.md#when-a-request-ends-early) that can't end well. `write` is the only function that sends to a sandbox: [the last look](../../docs/AGENT-PROXY.md#the-last-look) is in it |
| [sandboxes/tunnel.go](sandboxes/tunnel.go) | A tunnel through Substrate's router, and the certificates for it |
| [sandboxes/state.go](sandboxes/state.go) | What the controller may rely on: the Holds that nothing passes any more, and where new requests go |
| [serve/](serve/) | [The path of a user's request](../../docs/AGENT-PROXY.md#the-path-of-a-request): `serve.go` has its steps, and calls the packages above. Also the card, [the limits](../../docs/AGENT-PROXY.md#limits), [the answers](../../docs/AGENT-PROXY.md#what-it-answers-when-it-refuses) and the decision log |
| [metrics/](metrics/) | [What it counts](../../docs/AGENT-PROXY.md#logs-and-metrics), for the people who run it |
| [state/](state/) | [The address for the controller](../../docs/AGENT-PROXY.md#the-address-for-the-controller). `Caller` knows the controller by its token, and `Handler` answers `GET /state` |
| [src/requestid/](../requestid/) | Seals the request's id, and opens it for the broker. A Go module of its own, since both programs use it |
| [cmd/agent-proxy/](cmd/agent-proxy/) | The program: its flags, its three ports, and [how it ends](../../docs/AGENT-PROXY.md#replacing-it) |
| [policies/agent-proxy-rights.yaml](../../policies/agent-proxy-rights.yaml) | Its rights in Kubernetes. It only reads. The tests run with them |

It's a Go module of its own. It uses [src/requestid/](../requestid/). From the controller it takes only the generated types of our kinds, the two packages that they need, and [follow/](../controller/follow/). A test checks that.

## Run it

### In a cluster

[deployment.yaml](deployment.yaml) has two replicas, the Service and a NetworkPolicy. **Only daily images are published, for tests:** no release has one yet. On 29 Dec 2026, [a cluster pulled one by its digest](https://github.com/sachiachar/loopstrata/issues/99#issuecomment-8171468882), without a pull secret. It started, but it served no request. [The controller's README](../controller/README.md#the-images) says how the images are made, and how to check one. Set the image's digest and `--host`. Then make the Secret `agent-proxy` in the namespace `loopstrata-proxy`:

| Key | What |
|---|---|
| `host.crt`, `host.key` | The certificate and the key for the users' host |
| `edge-authority.crt` | The authority that signs the edge's client certificate |
| `broker.pub` | The identity broker's public key |
| `signing.key` | The proxy's own signing key. [How to make both](../../docs/AGENT-PROXY.md#the-requests-id) |
| `context.key` | The key for [conversations' ids](../../docs/AGENT-PROXY.md#the-conversations-id), with how to make it. Keep it: with another one, each agent loses its users' conversations |

Substrate must be there first, since its signer gives the pod a certificate. Its router must also let in the proxy's account: the first lines of the manifest say how. [tests/two-customers/run.sh](../../tests/two-customers/run.sh) does all this for a test.

### Outside a cluster

It needs a kubeconfig, and these files:
- a certificate with its key, for the router and the controller;
- the authorities that sign the router's certificate;
- the certificate and the key for the users' host;
- the authority that signs the edge's client certificate. With `private` instead, the network must let only the edge in;
- the identity broker's public key, and the proxy's own signing key ([how to make them](../../docs/AGENT-PROXY.md#the-requests-id));
- the key for [conversations' ids](../../docs/AGENT-PROXY.md#the-conversations-id).

```sh
cd src/proxy
go run ./cmd/agent-proxy --kubeconfig <file> --certificate <file> --router-authorities <file> \
  --host <name> --host-certificate <file> --host-key <file> --edge-authority <file> \
  --broker-key <file> --signing-key <file> --context-key <file>
go run ./cmd/agent-proxy --help     # every flag
```

| Port | Answers |
|---|---|
| 8443 | Users, through the edge: the card, and messages |
| 8444 | `GET /state`, over TLS, for the controller's service account only |
| 9090 | `/healthz`, `/readyz` and [`/metrics`](../../docs/AGENT-PROXY.md#logs-and-metrics). `/readyz` fails while the view is old, until [each issuer was asked once](../../docs/AGENT-PROXY.md#keys-and-their-rotation), and after `SIGTERM`. The metrics need no token, so [the NetworkPolicy](deployment.yaml) lets in only the node, and namespaces with the label `loopstrata.org/collects-metrics: "true"` |

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one. Most tests also need an API server, as [the controller's](../controller/README.md#run-the-tests) do: set `KUBEBUILDER_ASSETS`. Without it, they're skipped. In CI they fail instead. They need no cluster and no Substrate.

```sh
cd src/proxy
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race ./...
python3 ../../tests/fuzz.py FuzzRead FuzzReply   # random messages and replies, for a minute each. GitHub runs them each night
```

They take about a minute. One waits for the real 30 seconds after which the proxy must refuse.

The test `TestTokensOfARealKeycloak` is skipped here. [tests/keycloak/run.sh](../../tests/keycloak/README.md) runs it.

Here, a program plays Substrate's router and the agents. [tests/cluster/sandboxes.sh](../../tests/cluster/README.md#agent-proxys-own-code) runs [substrate_test.go](sandboxes/substrate_test.go) with the real ones. It's skipped otherwise, but for one test: that the proxy takes the reply of the agent in [tests/broker/](../../tests/broker/README.md).

**Not tested:**
- The id with a real broker: the test opens it. [The run on a cluster](../../tests/two-customers/README.md) has the real one.
- The program in a cluster, and the controller that asks for `/state`. The same run has both.
- An identity provider other than Keycloak.
- A message from a real A2A client.
- Many issuers at once.
- An edge that still uses an open connection to a replica, more than 15 seconds after that was told to stop. The proxy closes idle connections then, and a request sent at that moment could fail.
- A real network that breaks. The tests cut, delay and silence the connection inside the program. After a real break, Go's HTTP/2 can need some time to notice that a connection is dead. If that takes longer than 30 seconds, the proxy refuses until then.
- Many Orgs and Agents. The largest test has a few.
- An API server that was restored from a backup.
