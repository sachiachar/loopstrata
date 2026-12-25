# `agent-proxy`, in Go

This is the start of the proxy that [AGENT-PROXY.md](../../docs/AGENT-PROXY.md) describes: the only way in to an agent. **Only its view of the cluster and its checks of tokens and roles are built.** There is no program yet, and nothing answers a request. [Issue 180](https://github.com/sachiachar/loopstrata/issues/180) has the parts, in their order.

| Here | What |
|---|---|
| [view/](view/) | [What the proxy knows of the cluster](../../docs/AGENT-PROXY.md#its-view-of-the-cluster), and how old that is. `Look` runs a function with the view, which doesn't change meanwhile. With an old view it refuses. `Stopped` says whether a Hold or a deletion stops an agent. `Denied` says [who may not use it](../../docs/AGENT-PROXY.md#who-may-use-an-agent) |
| [view/table.go](view/table.go) | Which version of an object is newer: the rules by which the view never goes back |
| [tokens/](tokens/) | [The checks of a user's token](../../docs/AGENT-PROXY.md#what-it-checks), and the issuers' keys. It knows no identity product: the record `signin-<org>` says how a token looks |
| [policies/agent-proxy-rights.yaml](../../policies/agent-proxy-rights.yaml) | Its rights in Kubernetes. It only reads. The tests run with them |

It's a Go module of its own. From the controller it takes only the generated types of our kinds, and the two packages that they need. A test checks that.

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one. Most tests also need an API server, as [the controller's](../controller/README.md#run-the-tests) do: set `KUBEBUILDER_ASSETS`. Without it, they're skipped. In CI they fail instead. They need no cluster and no Substrate.

```sh
cd src/proxy
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race ./...
```

They take about a minute. One waits for the real 30 seconds after which the proxy must refuse.

The test `TestTokensOfARealKeycloak` is skipped here. [tests/keycloak/run.sh](../../tests/keycloak/README.md) runs it.

**Not tested:**
- An identity provider other than Keycloak.
- Many issuers at once.
- A real network that breaks. The tests cut, delay and silence the connection inside the program. After a real break, Go's HTTP/2 can need some time to notice that a connection is dead. If that takes longer than 30 seconds, the proxy refuses until then.
- Many Orgs and Agents. The largest test has a few.
- An API server that was restored from a backup.
