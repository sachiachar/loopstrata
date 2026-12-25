# `agent-proxy`, in Go

This is the start of the proxy that [AGENT-PROXY.md](../../docs/AGENT-PROXY.md) describes: the only way in to an agent. **Only its view of the cluster, its checks of tokens and roles, its reading of a message, its way to a sandbox, and its address for the controller are built.** The program runs, but it has no port for users yet. So nothing answers a user's request. [Issue 180](https://github.com/sachiachar/loopstrata/issues/180) has the parts, in their order.

| Here | What |
|---|---|
| [view/](view/) | [What the proxy knows of the cluster](../../docs/AGENT-PROXY.md#its-view-of-the-cluster), and how old that is. `Look` runs a function with the view, which doesn't change meanwhile. With an old view it refuses. `Stopped` says whether a Hold or a deletion stops an agent. `Denied` says [who may not use it](../../docs/AGENT-PROXY.md#who-may-use-an-agent) |
| [view/table.go](view/table.go) | Which version of an object is newer: the rules by which the view never goes back |
| [tokens/](tokens/) | [The checks of a user's token](../../docs/AGENT-PROXY.md#what-it-checks), and the issuers' keys. It knows no identity product: the record `signin-<org>` says how a token looks |
| [message/](message/) | [Reads a user's message, and writes it again](../../docs/AGENT-PROXY.md#the-message). `Read` gives the new text, or `BadMessage` or `TooLarge`. [a2a.go](message/a2a.go) has A2A 1.0's fields |
| [sandboxes/](sandboxes/) | [Chooses a sandbox](../../docs/AGENT-PROXY.md#choosing-a-sandbox), and sends the message once. `Send` gives the reply, or a `Refused` with the answer's name. `Run` asks the sandboxes if they answer, and [ends requests](../../docs/AGENT-PROXY.md#when-a-request-ends-early) that can't end well. `write` is the only function that sends to a sandbox: [the last look](../../docs/AGENT-PROXY.md#the-last-look) is in it |
| [sandboxes/tunnel.go](sandboxes/tunnel.go) | A tunnel through Substrate's router, and the certificates for it |
| [sandboxes/state.go](sandboxes/state.go) | What the controller may rely on: the Holds that nothing passes any more, and where new requests go |
| [state/](state/) | [The address for the controller](../../docs/AGENT-PROXY.md#the-address-for-the-controller). `Caller` knows the controller by its token, and `Handler` answers `GET /state` |
| [cmd/agent-proxy/](cmd/agent-proxy/) | The program: its flags, its two ports so far, and [how it ends](../../docs/AGENT-PROXY.md#replacing-it) |
| [policies/agent-proxy-rights.yaml](../../policies/agent-proxy-rights.yaml) | Its rights in Kubernetes. It only reads. The tests run with them |

It's a Go module of its own. From the controller it takes only the generated types of our kinds, and the two packages that they need. A test checks that.

## Run it

There is no image and no manifest yet. Outside a cluster, it needs a kubeconfig and two files: a certificate with its key, and the authorities that sign the router's certificate.

```sh
cd src/proxy
go run ./cmd/agent-proxy --kubeconfig <file> --certificate <file> --router-authorities <file>
go run ./cmd/agent-proxy --help     # every flag
```

| Port | Answers |
|---|---|
| 8444 | `GET /state`, over TLS, for the controller's service account only |
| 9090 | `/healthz` and `/readyz`. `/readyz` fails while the view is old, and after `SIGTERM` |

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one. Most tests also need an API server, as [the controller's](../controller/README.md#run-the-tests) do: set `KUBEBUILDER_ASSETS`. Without it, they're skipped. In CI they fail instead. They need no cluster and no Substrate.

```sh
cd src/proxy
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race ./...
go test -run '^$' -fuzz FuzzRead -fuzztime 60s ./message   # made-up messages for a minute. CI doesn't run it
```

They take about a minute. One waits for the real 30 seconds after which the proxy must refuse.

The test `TestTokensOfARealKeycloak` is skipped here. [tests/keycloak/run.sh](../../tests/keycloak/README.md) runs it.

Here, a program plays Substrate's router and the agents. [tests/cluster/sandboxes.sh](../../tests/cluster/README.md#agent-proxys-own-code) runs [substrate_test.go](sandboxes/substrate_test.go) with the real ones, and it's skipped otherwise.

**Not tested:**
- The program in a cluster, with certificates that Substrate gives it. The test starts it as a process on the computer.
- A controller that asks for `/state`: a test plays it.
- An identity provider other than Keycloak.
- A message from a real A2A client.
- Many issuers at once.
- A real network that breaks. The tests cut, delay and silence the connection inside the program. After a real break, Go's HTTP/2 can need some time to notice that a connection is dead. If that takes longer than 30 seconds, the proxy refuses until then.
- Many Orgs and Agents. The largest test has a few.
- An API server that was restored from a backup.
