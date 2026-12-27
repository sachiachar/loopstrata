<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Two customers on a real cluster

[run.sh](run.sh) runs the whole platform that is built so far for two customers, with real products, on [the throwaway cluster](../cluster/README.md). In Loopstrata, a customer is an Org. The run shows what one Org's people, agents and traces can't reach of the other's.

| Real | Stand-in, or done by the test |
|---|---|
| Kubernetes on LKE, with two nodes | The model service. It says which model was asked for, and whether the key came |
| The reader, two replicas, with its NetworkPolicy | Each Org's API, with an OpenAPI document. It says which call came, and for which user and agent |
| The controller's program from this source, two replicas, with its own rights and the admission policies | The Orgs' projects and keys in Langfuse. Without a licence, Langfuse has no API for that |
| Keycloak, in its development mode over http | Each Org's MCP server. It speaks 2026-07-28 at one address, and 2025-06-18 with a session at another. It says which tool was called, and for which user and agent |
| [`agent-proxy`](../../src/proxy/README.md) and [the identity broker](../../src/broker/README.md) from this source, two replicas each, with their manifests | The edge in front of `agent-proxy`: the test shows its client certificate |
| agentgateway: one Gateway with two copies, and a small gateway for each OpenAPI Tool | The agent: [a small program](agent/main.go) that does what a message tells it, such as to call a model |
| Langfuse with its stores, one for both Orgs, with a project each | |
| Substrate, with its credential provider | |

The steps `agents`, `roll`, `crash`, `taken` and `hold` go the whole way:

```mermaid
flowchart LR
    test["the test, as a signed-in user"] --> proxy["agent-proxy"] --> agent["test agent,<br/>in a sandbox"] --> broker["identity broker"] --> gateway["agentgateway"] --> to["model or tool,<br/>stand-ins"]
```

The other steps call the gateways themselves, with a user's token that the test exchanges as the broker does. Both Orgs have the users `ada`, a customer, and `ben`, of support: four people.

## Results

**Round 4, with a test agent: 27 Dec 2026,** for [issue 181](https://github.com/sachiachar/loopstrata/issues/181). It ran on LKE with Kubernetes 1.37.4, Keycloak 26.8.4, agentgateway 1.8.1, the Gateway API 1.7.0, Langfuse 4.101.0 and Substrate 1.1.0. Our programs were built from the change itself, with [the longest request](../../docs/CONTROLLER.md#settings) set to 1 minute. All steps ran in one go from a clean install. **All passed but `tools`,** whose test didn't know yet that all Tools of an Org share one address. No call was wrongly allowed there. The test was corrected, and `tools` then passed on a second clean install.

| Step | Tried | Result |
|---|---|---|
| `agents` | A user of each Org asks their agent, which calls a model and a tool | The model got the gateway's key. The API got one call, with that user's token for that agent. It took 0.3 s |
| | At `agent-proxy`: no token, a user of the other Org, a token for another audience, and an agent that doesn't exist | 401 |
| | A user without the role. A client without the edge's certificate | 403. No answer |
| | The agent calls an operation that the user's role or the policy doesn't allow | 400, JSON-RPC error -32602 |
| | The agent calls a model that the policy doesn't grant it | 403 |
| | The agent calls with no request id, a made-up one, a changed one, and the id of another agent or Org | 403 |
| | The agent opens connections by itself: to the gateway, Keycloak, the model, both APIs, the Kubernetes API, the cloud's metadata address, the internet and `agent-proxy` | No connection. To an IP address: 403 from Substrate's egress gateway |
| | What the model and the APIs got from all of these | Nothing |
| | The agent sends another user's token by itself | It counts for nothing: the API got the token of the user who asked |
| | The agent uses an id again after its request ended | Accepted until the id expires, as designed. Refused after 65 s |
| | The sandbox is searched for 38 secret values of the installation, for tokens and for private keys | None, in 30 files, the variables and the request's headers |
| `roll` | A new version, while people ask the agent | It answered after 2.9 s. All 556 requests got their reply. One of 45 s, which was under way, did so too |
| `crash` | The worker under the sandbox dies | The agent answered again after 18.5 s, and after 8.0 and 9.4 s in two earlier tries. Until then, requests got 503 |
| | The agent's own program ends | That request got 502. The agent answered again after 56 s. Until then, requests got 503 |
| `taken` | A host is taken away while the agent has a connection to it open | The last new connection came 4.5 s after the change, and the last byte on the open one after 83 s. All 876 requests got their reply |
| `hold` | A Hold, with a request under way and a connection open | New requests were refused at once. The one under way ended after 0.7 s, with `INTERRUPTED`. **The open connection went on:** [nothing suspends a held sandbox yet](../../docs/CONTROLLER.md#what-is-built-of-an-agent) |

The steps of the earlier rounds gave nearly the same as before, now with one address for an Org's Tools. For a right that was taken away, the last call allowed began 0.5 to 0.8 s after the change.

**What round 4 found:**
- **An agent whose program ended never came back.** Substrate says that such a sandbox runs. The controller now asks `agent-proxy`, and makes the sandbox again. The results above are from after that.
- **Most traces of agents were lost.** Substrate's router marked the requests as not to be recorded. `agent-proxy` now sends one more header, and all 20 requests kept their mark.
- **An agent that speaks only the older form of MCP can't use a server that speaks only the new one:** JSON-RPC error -32022. agentgateway doesn't translate.

**Round 3, with MCP Tools: passed on 26 Dec 2026,** for [issue 246](https://github.com/sachiachar/loopstrata/issues/246). The products and their versions were the same. The controller was built from the change itself. These steps ran one after the other or side by side on one setup, not in one go: `rights`, `mcp`, `mcptake`, `mcpgone`, `tools`, `reach`, `bad` and `take`. The steps `traces`, `first`, `remove`, `stop`, `cut` and `heal` didn't run in this round. Each Tool still had an address of its own. With [one address for an Org's Tools](https://github.com/sachiachar/loopstrata/issues/177), these steps didn't run yet.

Each Org has two Tools with the same operations. `stock` is for the form of 2026-07-28, and `stock-old` for the earlier one with a session. The server offers `get_stock`, `order_stock` and `set_price`, and the Tools name only the first two. Each check ran at both copies of the gateway, for both Tools.

| Step | Tried | Result |
|---|---|---|
| `mcp` | Users with the role and an agent with the grant, at `get_stock` and `order_stock` | Each call reached their own Org's server, with that user's token for that agent |
| | `order_stock`: by a customer, through an agent without the grant, and in an Org where no agent has it | 400, JSON-RPC error -32602 |
| | `set_price`, which the server offers and nobody approved | 400, JSON-RPC error -32602 |
| | An agent without any grant | 403 |
| | Each Org's user at the other Org's Tool. No token, the user's own token without the exchange, and a token for the model gateway | 401 |
| | The calls that the two servers got while these were refused | None |
| | The list of tools, for a customer and for support | `get_stock` only, and both. Never `set_price` |
| | Whose words the agent's client gets. The server's try to steer the agent | The Tool's words for `get_stock`, and in place of the server's instructions. The server's for `order_stock`, for which the Tool has none |
| | A client of one form at a server of the other | An error: agentgateway doesn't translate |
| `mcptake` | `order_stock` taken away while calls go on: twice from the agent, and once from the role | The last call allowed began 0.3 to 0.5 s after the change. `Published` became `True` after 1.6 to 1.7 s. None of 3,247 other calls of Acme or Globex failed |
| `mcpgone` | Globex's server deleted | The agent's client gets 500, or no answer within its 5 s. The Tool still said `Published` for about 10 minutes. Then `OperationsFound` was `False`, `NoAnswer`, and `Published` was `Unknown`, `Waiting`. None of 23,489 calls of Acme failed |
| | The server made again | Calls worked again 2 to 3 s after its pod was made, although the Tool didn't say so yet. `OperationsFound` was `True` after 6 s. `Published` was `True` about 20 to 25 s after the pod was made |

**What round 3 found:**
- **The Tool's status says nothing at first when its MCP server is gone.** The controller reads the server's list every 10 minutes, so `Published` can be `True` that long while no call works. While the server doesn't answer, the gateway keeps the Tool. That's why calls work again at once.
- **A server with sessions gets three more requests for each call:** `initialize`, its notification, and `DELETE` at the end. agentgateway keeps no session between two requests.

**Round 2, with OpenAPI Tools: passed on 26 Dec 2026.** Every step ran in one go on the same cluster, also those of round 1. The versions of the products were the same. The controller and the reader were built from `main` at commit `1185e49`: the changes of [issue 228](https://github.com/sachiachar/loopstrata/issues/228) are only to tests and documents.

Each Org has a Tool `orders`. Its document has the operations `get_order`, `refund` and `get_note`, and the Tool names only the first two. Each check ran at both copies of the gateway, with an MCP client of 2025-06-18 and one of 2026-07-28.

| Step | Tried | Result |
|---|---|---|
| `tools` | Users with the role and an agent with the grant, at `get_order` and `refund` | Each call reached their own Org's API, with that user's token for that agent |
| | `refund`: by a customer, through an agent without the grant, and in an Org where no agent has it | 400, JSON-RPC error -32602 |
| | An agent without any grant | 403 |
| | `get_note`, which the document has and the Tool doesn't name | 400, JSON-RPC error -32602 |
| | Each Org's user at the other Org's Tool | 401 |
| | No token, the user's own token without the exchange, and a token for the model gateway | 401 |
| | What the two APIs got while these calls were refused | Nothing |
| | The list of tools, for a customer and for support | `get_order` only, and both |
| `reach` | Pods in five namespaces, at each port of Acme's small gateway. Two were in the first gateway's and the controller's namespaces | No connection |
| | From inside Acme's small gateway: Acme's API | Connected |
| | From there: Globex's API and small gateway, the Kubernetes API, Keycloak, the first gateway, the reader, and an address on the internet | No connection |
| `bad` | A Tool whose document has no `operationId` for its operation | `OperationsFound` is `False`, `NotFound`, and names the operation. `Published` is `Unknown`, `Waiting`. Nobody could call it |
| | A Tool with a document of OpenAPI 3.1 | `Published` is `False`, `NotSupported`. Acme's AccessPolicy, which grants it, says so too |
| | The Tool `orders` of both Orgs, all that time | None of 2,964 calls failed |
| `take` | `refund` taken away while calls go on: four times from the agent, and once from the role | The last call allowed began 0.3 to 0.4 s after the change. `Published` became `True` after 1.5 to 3.6 s. No other call of Acme or Globex failed |
| `first` | Five new Tools of Globex, one after the other, for [issue 224](https://github.com/sachiachar/loopstrata/issues/224) | No call failed in the 40 s after `Published` became `True`. Before that, two of the five Tools said `NotLive` for about 11 s, although calls already worked |

Round 1's steps passed again. In `remove`, the last call allowed began 0.7 to 1.1 s after the change. In `cut`, it was 0.6 s at the healthy copy. In `heal`, `Published` was `True` 197 s after the network came back.

**What round 2 found:**
- **`NotLive` can be wrong for some seconds after a first start.** It says that nobody can use the Tool. The status is corrected when the loop asks again.
- **The delay of issue 224 didn't show here,** when `Published` was `True`. The five Tools were new. [Its main cause](../agentgateway/README.md#first-starts) needs a Tool that comes back. The driver was corrected after this run.

**Round 1, for Models: passed on 25 Dec 2026.** Every step that it had then ran in one go, on LKE with Kubernetes 1.37.4 and two nodes of 4 CPUs and 8 GB. That was enough, also with a pod of another test that reserved 3 CPUs. The products were Keycloak 26.8.3, agentgateway 1.8.1, the Gateway API 1.7.0, Langfuse 4.101.0 and Substrate 1.0.1. The controller was built from `main` at commit `e2058c0`: the changes of [issue 210](https://github.com/sachiachar/loopstrata/issues/210) are only to tests and documents.

| Step | Tried | Result |
|---|---|---|
| `rights` | Each Org's `Ready`, each AccessPolicy's `Published`, and the Platform's `GatewaysDeployed` | `True` |
| | A user of each Org at a Model that the policy grants, through their agent | 200. It took 31 s after the agents' clients were in status: a change that only adds rights waits 30 s for others |
| | Each Org's user at the other Org's route | 401 |
| | A Model that the policy grants to another agent of the Org | 403 |
| | A Model that only the other Org grants | 404 at the user's own Org, and 401 at the other's route |
| | No token, the user's own token without the exchange, and a token for the tool gateway | 401 |
| | A user's token, exchanged by the other Org's agent | Keycloak refuses it: 400 in the agent's realm, 401 in the user's |
| | A token for a gateway that isn't the Org's | Keycloak refuses it: 400 |
| `traces` | A trace of each Org, sent with the key in its Secret `traces` | It was in the Org's own project within 1.5 s, and not in the other's |
| | Both traces, read with each of these keys | 403 |
| `remove` | A Model taken away from Acme's agent, five times, with calls at both copies all the time | The last call allowed began 0.1 to 0.4 s after the change. `Published` became `True` 0.4 to 0.7 s after that call. No other call of Acme or Globex was refused |
| `stop` | One copy of the gateway cut off, a deploy sent, and the controller's leading replica deleted without time to finish. The copy gets its network back about 40 s later | The other replica led after 16 s, and continued the same deploy. `Published` was `True` 171 s after the stop. Until 5 s before that, the copy that was cut off allowed the removed Model. An agent without the grant was never allowed, and Globex lost none of 6620 calls |
| `cut` | A Model taken away, with one copy cut off from agentgateway's controller | The healthy copy's last call allowed began 0.3 s after the change. The other copy still allowed it after 150 s. All that time, Acme's `Published` and the Platform's `GatewaysDeployed` were `Unknown`, `Deploying` |
| `heal` | The copy's network given back | `Published` and `GatewaysDeployed` were `True` 180 s later. The last call that this copy wrongly allowed began 9 s before that. Then both copies refused |

At the end, the script removed all of it, and found the cluster as it was before.

**What the runs found:**
- **An Org gets no key for traces while Substrate gives no answer.** The Org's loop goes step by step, and sandboxes come before traces. In a first run, Substrate didn't know the controller. Each Org's `TracesReady` stayed `Unknown`, and the rights went live all the same.
- **A new pod's first call to Keycloak can stay without an answer.** That happened three times, in the first seconds of a test's pod, and never later. The driver gives up after 4 s. The next try worked, and a loop tries again too. We don't know the cause.
- **Either replica can lead after a stop,** the one that was there or the new one. Both happened.

**Not tried in any round:** an agent for real work, a real edge, a document that changes, an MCP server that somebody else wrote, a Model's real service, TLS inside the cluster, more than two Orgs or copies, load, and a Langfuse for each Org.

## Run it

You need Go, Helm, kubectl, OpenSSL, and [the throwaway cluster](../cluster/README.md), which costs money until it's deleted. Substrate must know the controller:

```sh
CONTROLLER=1 tests/cluster/up.sh         # the cluster, and Substrate with the controller as an owner
tests/two-customers/run.sh --check       # says whether it could run, and changes nothing
tests/two-customers/run.sh               # about an hour
```

| Option | What it does |
|---|---|
| `STEPS="rights traces"` | Runs only these steps, of `rights`, `traces`, `agents`, `roll`, `crash`, `taken`, `hold`, `tools`, `reach`, `bad`, `take`, `first`, `mcp`, `mcptake`, `mcpgone`, `remove`, `stop` and `cut`. All others need `rights` first |
| `KEEP=1` | Leaves everything installed |
| `run.sh --steps` | Runs the steps again on what `KEEP=1` left, with new images of our programs. It leaves everything there |
| `run.sh --remove` | Removes what a run left. It refuses if no namespace has this script's label |

- The script installs cluster-wide parts: the Gateway API, agentgateway, our kinds and the admission policies. It stops if the cluster already has some of them. At the end it removes them, and compares the cluster with what it was before.
- It doesn't make or delete the cluster, and it doesn't install Substrate. It changes two settings of Substrate's network part, and sets them back at the end: which accounts the router lets in, and which authorities the egress gateway trusts.
- Its images go to the registry in the cluster, and stay there. That registry holds 2 GB. When it's full, Kubernetes replaces it, and all images in it are gone. A run that then says `timed out waiting for the condition` can simply start again.
- To cut a copy of the gateway off, it adds a container to that pod. It drops the packets to and from agentgateway's controller, in that pod's own network only.
- Every password and key is made up for the run, and never printed. The results go to `results/` in the folder of `tests/cluster`.

[two_customers_test.go](../../src/controller/drivers/gateways/agentgateway/try/two_customers_test.go) has the steps. [two_agents_test.go](../../src/controller/drivers/gateways/agentgateway/try/two_agents_test.go) has those with agents, [two_tools_test.go](../../src/controller/drivers/gateways/agentgateway/try/two_tools_test.go) those with OpenAPI Tools, and [two_mcp_test.go](../../src/controller/drivers/gateways/agentgateway/try/two_mcp_test.go) those with MCP Tools. `remove`, `cut` and `heal` are those of [the joint run](../agentgateway/README.md#the-joint-run). Without the script, `go test` skips them.
