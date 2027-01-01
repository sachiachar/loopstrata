<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The driver with a real agentgateway

[The driver for agentgateway](../../src/controller/drivers/gateways/agentgateway/agentgateway.go) is tested in three ways:

| Test | Real | Stand-in |
|---|---|---|
| [Its own tests](../../src/controller/drivers/gateways/agentgateway/) | The API server, with the admission policies and the controller's own rights | agentgateway's kinds and those of the Gateway API, which take any spec. The copies of the gateway |
| [A run on a cluster](#run-it), on a computer | agentgateway, Kubernetes, the controller's rights and the admission policies | The issuer of tokens, the model service and the MCP servers |
| [The joint run](#the-joint-run) on a cluster, on a computer | The same, and the controller as it is, with its loops, and Keycloak | The model service. The test writes each Agent's identity client. The run was before the loop that does this |

The first shows what the controller may do, and what the driver writes and removes. Only the other two show what agentgateway enforces. Only the third shows that the rights come from the AccessPolicies.

## Results

**17 Dec 2026, with rules made by hand.** Before the driver was written, the same rules were made by a script, and tried with agentgateway 1.8.1 and Keycloak 26.8.3 on kind, with Kubernetes 1.37.0 and one node. There were two Orgs, a realm each, and one Gateway with two copies.

| Tried | Result |
|---|---|
| One Org's agent calls the other Org's model and tools | 403 |
| A rule that checks the agent's name only, and a client of that name in another Org's realm | It passed: 200. With the issuer and the agent together, 403 |
| A forged issuer or agent, another key id, `alg: none`, the realm `master`, no token, a token for the other gateway, the user's token before the exchange | 401 |
| A user without the role | The tool isn't in the list, and a call answers 400 |
| A right is taken away, all copies healthy | Both copies had the new rules within 1.2 s, six times |
| The same, with one copy cut off from agentgateway's controller for about a minute | That copy allowed the removed right for 857 s, and its header showed the old version. Kubernetes showed no fault |
| A call that's open when its right is taken away | It runs to its end. New calls are refused |
| A rule on a claim that the token lacks | Refused |

**18 Dec 2026, the driver's own rules: passed.** [run.sh](run.sh) ran agentgateway 1.8.1 (both Helm charts, image `cr.agentgateway.dev/controller:v1.8.1`), the Gateway API 1.7.0 and Kubernetes 1.37.0, on kind 0.33.0 with one node. There were two Orgs, an issuer each, and one Gateway with two copies. The driver ran in a pod as the controller's service account, with [controller-agentgateway.yaml](../../policies/controller-agentgateway.yaml) and [controller.yaml](../../policies/controller.yaml). Version 1.8.1 was the newest chart in agentgateway's registry that day.

| Tried | Result |
|---|---|
| `Check`, with the Gateway, the policy `loopstrata-deny` and only the controller's rights | Passed |
| The first deploy: two Orgs, both parts, 19 objects | The real API server took all of them. `Live` said `all` after 0.2 s, and version `v1.8.1` for each copy |
| The same deploy again | No object changed |
| Each Org's agent calls its own model and tools | 200. The model service got the key, and the path `/v1/chat/completions` |
| An agent asks the same service for another model | The service got the Model's own name |
| One Org's agent calls the other Org's model or tools | 401 |
| A client named `agent-globex--a` in Acme's issuer, at Globex's routes | 401. At Acme's model, which it isn't granted: 403 |
| An agent granted nothing | 403 |
| No token, a changed agent with the signature kept, Globex's issuer signed with Acme's key, another key under Acme's key id, `alg: none`, the tool gateway's audience, an expired token | 401 |
| A token without the claim `azp` | 403 |
| A path that no route has | 404 |
| The route with the hash, without a token | 200, with the hash |
| A user without the role | The tool list is empty. A call answers 400, with the JSON-RPC error -32602 |
| Refund and the model taken away from Acme's agent, five times, with calls every 20 ms at each copy | Deploy took 0.17 to 0.30 s. Each time, both copies refused before `Live` said `all`: the last call allowed began 0.07 to 0.18 s before Live's question. Globex's rights stayed |
| Refund taken away from Globex's agent, with one copy cut off from agentgateway's controller | `Live` said `some` for all of 60 s. The healthy copy had the new hash after 0.2 s. The cut-off copy ran refund in each of 115 tries |
| The copy's network given back | `Live` said `all` 116 s later, and both copies refused refund. In an earlier run on the same day: 114 s |

**The run found two faults, which are fixed:**
- Without a path in the backend, agentgateway sent the call's own path, `/models/<org>/<model>/v1/chat/completions`, to the model service. The backend now has the path of the Model's format.
- agentgateway's controller writes the status of a policy when its route goes. Deploy then removed the policy with an old `resourceVersion`, and failed. Now it reads the object again, and removes it only if it's still the driver's.

**Run again later on 18 Dec, after the review's fixes:** the probe path with the Org's uid, the hash written last, and the new limits on addresses. Each step passed, with the same results. After a removal, both copies refused 0.09 s before Live's question that said `all`, in each of five rounds. With one copy cut off, Live said `some` for 60 s, and the copy ran refund in each of 116 tries. With the network given back, Live said `all` 114 s later.

**A model service outside the cluster, 18 Dec.** The step `external` added a Model of Acme at `https://api.anthropic.com`, in the format `anthropic-messages`, with the model `claude-haiku-5-5` and a real key. Its first run found a fault, which is fixed.

| Tried | Result |
|---|---|
| Deploy, with the key copied to the gateway | `Live` said `all`. The key wasn't in the configuration, the hash, an answer or the log |
| Acme's agent asks, in Anthropic's format, for `claude-opus-5-5` | 200, an answer in Anthropic's format, from `claude-haiku-5-5`: the gateway fixed the model |
| The same, in OpenAI's format, at `/v1/chat/completions` | 200, an answer in OpenAI's format. agentgateway translates it |
| Globex's agent at Acme's route | 401 |
| Acme's agent b, granted nothing | 403 |
| No token | 401 |

**The fault:** an AI backend of agentgateway 1.8.1 takes each call as OpenAI's completions, unless `policies.ai.routes` names another type for the path's end. A call in Anthropic's format got an answer in OpenAI's. Each model backend now has the route of its own format: `/v1/chat/completions` → `Completions`, or `/v1/messages` → `Messages`. After the fix, the steps `rights` and `external` ran again, and passed. The steps `remove`, `cut` and `heal` didn't run again after it.

Not tried on 18 Dec: Keycloak (a stand-in issuer signed the tokens), TLS to a backend inside the cluster, streaming from Anthropic, a tool that acts as the agent, OpenAPI tools, a copy that has the new hash but an old rule elsewhere, more than two copies, load, changed keys of an issuer, and the identity broker in front. The open calls of 17 Dec weren't tried again.

**Run again on 25 Dec 2026,** with the setup that it now shares with the joint run: each step passed. With the network given back to the copy that was cut off, Live said `all` 117 s later.

**Run again on 26 Dec 2026,** after the change for [issue 243](https://github.com/sachiachar/loopstrata/issues/243): each step passed. The step `rights` has a new check. A tool call that takes 14 s gets its answer, at each copy. Before the change, agentgateway ended a tool call after 10 s. That was seen outside a cluster, and not in this run. With the network given back to the copy that was cut off, Live said `all` 110 s later.

### One address for an Org's Tools

**26 Dec 2026, for [issue 177](https://github.com/sachiachar/loopstrata/issues/177): passed.** [run.sh](run.sh) ran agentgateway 1.8.1, the Gateway API 1.7.0 and Kubernetes 1.37.0 on kind, with two copies and two Orgs. The driver ran alone, without the controller's loops. A stand-in issued the tokens. Acme had MCP servers and an API with a small gateway behind one address. One of the MCP servers never answered.

| Tried | Result |
|---|---|
| The first deploy, 22 objects | `Live` said `all` after 16.3 s. That includes the start of the small gateway |
| The same deploy again | No object changed |
| Agents with different grants list the tools | Each list had only what the agent was granted |
| Two Tools with an operation `get_order` | Each call reached its own server |
| A call of an operation that the agent isn't granted | Refused, with the JSON-RPC error -32602. With no grant of the Tool at all, some clients get 500 and the error -32603 |
| A user without the role | An empty list. A call answers 400 |
| An agent granted nothing | 403 |
| One Org's agent, or a client with the other Org's agent's name, at the other Org's address | 401 |
| A path below the Org's address | 404 |
| A tool call that takes 14 s | It got its answer |
| A server that hangs, and an agent that is granted its Tool | Opening a session and listing took 21 s. The list had the other Tool |
| The same, and an agent that isn't granted it | The list took less than 1 s |
| Refund and the model taken away, five times, with calls at each copy | Both copies refused before `Live` said `all`. The last call allowed began 0.08 to 0.16 s before Live's question |
| One Tool gets a new document while another right goes, with calls all the time | 0 of 973 calls of that Tool failed, and 0 of 822 of another Tool. Deploy took 6.7 s |
| Refund taken away, with one copy cut off | `Live` said `some` for 60 s. The cut-off copy ran refund in 108 of 108 tries |
| The copy's network given back | `Live` said `all` 115 s later, and each copy refused refund |

Not tried here: the controller's loops, Keycloak and the identity broker with this address. [The run with two customers](../two-customers/README.md#results) had them on 27 Dec. Nobody tried more than two copies, or load.

## The joint run

[joint.sh](joint.sh) runs the controller's program, unchanged, with a real agentgateway and a real Keycloak. Two replicas run with the controller's own rights and the admission policies. The rights come from two Orgs' AccessPolicies.

**It passed on 25 Dec 2026,** with agentgateway 1.8.1, Keycloak 26.8.3 in its development mode over http, the Gateway API 1.7.0 and Kubernetes 1.37.0, on kind with one node. There was one Gateway with two copies.

All six steps ran again later that day, after the change for [issue 183](https://github.com/sachiachar/loopstrata/issues/183), on `main` at commit `e1f540d`. They passed. The table has the results of that run.

They ran once more that day, after the change for [issue 185](https://github.com/sachiachar/loopstrata/issues/185), with `main` at commit `ba9c713`. They passed. The row about audiences has the results of that run. The healthy copies' last allowed call began 0.2 to 0.3 s after each change.

| Step | Tried | Result |
|---|---|---|
| `rights` | An agent whose Agent has no identity client in status | 404: it gets no route |
| | The time from the identity clients in status until both Orgs' agents are allowed | 32 s: a change that only adds rights waits 30 s for others |
| | Both AccessPolicies' `Published`, and the Platform's `GatewaysDeployed` | `True` |
| | Each Org's agent at its own Model | 200 |
| | Each Org's agent at the other Org's route | 401 |
| | A client named `agent-globex--a` in Acme's realm, at Globex's route, and at Acme's | 401, and 403 |
| | An agent at a Model of its Org that isn't granted to it | 403 |
| | A token for the model gateway's audience, `agw-models` | 200 |
| | A token for `agw-tools`, for the provider's name alone, `agw`, and for `loopstrata-models`, at the model gateway | 401 |
| | 70 s without a change | None of 19 objects at the gateway was written |
| `remove` | A Model taken away from Acme's agent, five times, with calls at both copies all the time | The last call allowed began 0.2 to 0.4 s after the change. Before issue 183, it was 61 to 66 s. `Published` became `True` 0.3 to 0.4 s after that call. `GatewaysDeployed` stopped saying `True` 0.3 to 0.5 s after the change. No other call of Acme or Globex was refused |
| `restart` | One copy cut off, a deploy sent, and both replicas killed with SIGKILL. The copy gets its network back 40 s later | A new leader took over and continued the same deploy. `Published` was `True` 180 s after the kill. No copy allowed the removed Model after that, and an agent without the grant was never allowed |
| `left` | Globex grants a Model of the driver `anthropic`, with no `url` | Globex's policy: `False`, `NotSupported`, with the Model's name. Acme's change in the same deploy went live. Since [issue 312](https://github.com/sachiachar/loopstrata/issues/312), such a Model has an address. The step now uses a service with a path in its address, and didn't run again |
| `cut` | A Model taken away, with one copy cut off from agentgateway's controller | The healthy copy's last call allowed began 0.3 s after the change. The other copy still allowed it after 150 s. All that time, Acme's `Published` was `Unknown`, `Deploying` |
| | Then another Model taken away, while that deploy was still open | The healthy copy's last call allowed began 0.2 s after the change. The other copy still allowed it after 20 s |
| `heal` | The copy's network given back | `Published` and `GatewaysDeployed` were `True` 5 s later, and both copies refused |

Except for Substrate, which isn't there, the controller logged no error since its last start, and nothing that its rights forbid.

**What the run found:**
- **A removed right worked for about a minute more,** and `GatewaysDeployed` said `True` for half of it. [Issue 183](https://github.com/sachiachar/loopstrata/issues/183) corrected both.
- **The gateway refused the audience that the schema names.** It took a fixed name of Keycloak's driver. [Issue 185](https://github.com/sachiachar/loopstrata/issues/185) corrected that: [the audience of a gateway](../../docs/CONTROLLER.md#the-audience-of-a-gateway).
- **A valid token can get 401 for a moment,** at a copy that just got its Org's first rules. [Issue 252](https://github.com/sachiachar/loopstrata/issues/252) corrected the status, which said `Published` too early: [the results](#first-starts).

**Not tried:** Tools, roles and limits. At the time, the loop gave a gateway only `openapi` Tools, and the driver served only `mcp` Tools ([issue 84](https://github.com/sachiachar/loopstrata/issues/84), [issue 142](https://github.com/sachiachar/loopstrata/issues/142)). Also a user's token after an exchange, since the tokens were the agents' own, TLS, Substrate, Langfuse, more than two Orgs or copies, load, and a cluster with several nodes. [The run with two customers](../two-customers/README.md) tried users' tokens, Substrate, Langfuse and two nodes. Without Substrate, no Org is `Ready`. The gateways' loop doesn't need that.

## OpenAPI Tools

[Each `openapi` Tool gets a small gateway](../../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools) behind the first one. **The driver's small gateways ran on 25 Dec 2026** with agentgateway 1.8.1, on a throwaway cluster with 2 nodes, Kubernetes 1.37.1 and Calico. A small program stood in for the API, and another for the issuer. The test called the driver itself: neither the controller's loops nor an agent took part. It isn't one of the scripts here.

| Tried | Result |
|---|---|
| `Check`, with only the rights that the skill lists | Passed. It refuses a namespace that isn't there, and one where the controller has no rights |
| A new document, with calls all the time | With a wait of 1.5 s for the nodes, no call failed. Without it, 4 to 6 of 900 did |
| Somebody deletes a small gateway's Deployment | `Live` named the Tool after 0.2 s. After the same deploy again, it was back in 1.6 s. The other Tool worked all the time |
| Somebody deletes its Service | `Live` named the Tool at once |
| The controller can't reach a small gateway | `Live` named the Tool after 4.1 s |
| `toolsPerOrg` goes from 20 to 1, with two Tools | The second Tool was left out, and its small gateway went. The first kept its pod, and none of its 265 calls failed |

**The same day, with [the admission policies](../../policies/controller-openapi.yaml): passed.** The driver ran as the controller's service account, with only the rights in the files of [policies/](../../policies/).
Substrate's policy for Deployments was there too. The new policies and the NetworkPolicy `closed` didn't stop a small gateway.

| Tried | Result |
|---|---|
| Eight new documents, one after the other, with 50 calls a second | None of 3,938 calls failed. In another run, the change began about 1 s after a first start, and 1 of 226 calls failed |
| The Deployments deleted, and the same deploy again | `Live` named neither Tool any more 1.4 s after the deploy. A call at that moment still failed |
| The controller gives a small gateway another image | Refused by the policy |
| It deletes the NetworkPolicy `closed` | Refused by the policy |
| A cluster admin creates a Secret there | Refused by the policy |
| A pod there without a policy of its own calls the API, and a small gateway | No connection |
| Calls just after a Tool's first start | **Some failed for a moment,** though `Live` said `all`. In 15 first starts, the last failed call began 0.02 to 16 s later. In 7 of them, the test looked for 6 s only, and calls still failed then. It was no better without `closed`. [The cause](#first-starts) was found on 26 Dec |

### First starts

**26 Dec 2026: in twenty first starts, none of 9,097 calls failed after `Live` said `all`.** [first.sh](first.sh) made a kind cluster like the one on LKE: two workers, Calico 3.33.1, and CoreDNS with the same times. Kubernetes was 1.37.0. For each first start, the test took the Tool away and brought one back. Once `Live` said `all`, it sent 50 calls a second to both copies of the first gateway in turn.

| Driver | Tool | First starts | Calls that failed after `all` | The last began |
|---|---|---|---|---|
| Before [issue 224](https://github.com/sachiachar/loopstrata/issues/224) | A new one | 2 | 12 and 9 of about 1,400 | 0.23 s after `all` |
| | The same as before | 4 | 9, 452, 761 and 1,162 of about 1,400 | 0.19 to 24.8 s after `all` |
| With a first correction, which didn't wait for the keys | New ones, and the same as before | 20 | 55 of about 1,400 in one start, all with 401. None in the others | 1.4 s after `all` |
| Now | A new one | 6 | None | |
| | The same as before | 10 | None | |
| | A new one, and the issuer gives its keys only after 3 s | 4 | None | |

The six starts with the driver from before ran on a cluster set up by hand, with the same settings. The last twenty had calls for 10 s each, and the starts before them for 30 s. Each row of failed calls began at once.

- **The cause:** `Live` asked each small gateway's pod itself. The first gateway couldn't always reach it yet, or had no keys for the tokens. [The skill](../../.claude/skills/driver-agentgateway/SKILL.md#watch-out-for) has the four reasons.
- **The earlier test brought back the same Tool each time.** So it met the worst of them, an old address in DNS. [The run with two customers](../two-customers/README.md#results) used new Tools only, and saw no failure.
- **Now `Live` asks through each copy of the first gateway,** and also waits until agentgateway has the issuer's keys. Until then, it says `NotLive` for the Tool. It said `all` 1.9 to 14 s after the deploy of a new Tool, and 1.5 to 33 s after that of the same one.
- **It doesn't make a Tool ready sooner.** A Tool that comes back at once can stay out of use for as long as DNS keeps its old address.

**26 Dec 2026: the first Model or MCP Tool of an Org, for [issue 252](https://github.com/sachiachar/loopstrata/issues/252).** In eight first starts, none of 3,848 valid calls failed after `Live` no longer named it. This ran on LKE with Kubernetes 1.37.4 and two nodes, and agentgateway 1.8.1, with the steps of [first.sh](first.sh). Each Tool still had a policy of its own then. Each start had an issuer whose keys agentgateway didn't have. Then the test sent about 50 calls a second for 10 s.

| First | The issuer's keys | Starts | `Live` named nothing after | Until then |
|---|---|---|---|---|
| Model | At once | 2 | 0.3 and 0.4 s | |
| MCP Tool | At once | 2 | 0.2 and 0.3 s | |
| Model | After 3 s | 2 | 3.0 and 3.1 s | `Live` named only this Model, with `KeysMissing`. A valid token got 401 |
| MCP Tool | After 3 s | 2 | 3.1 s, twice | `Live` named only this Tool, with `KeysMissing`. A valid token got 401 |

- **The other Org didn't wait.** While Acme's keys were late, a right was taken away from Globex. That was live after 0.2 to 0.3 s.
- **OpenAPI Tools still start as before.** In one start of a new Tool, and one with late keys, none of 970 calls failed.
- **With one policy for all of an Org's Tools, it passed again on 27 Dec 2026,** on kind with Kubernetes 1.37.0. None of 1,900 valid calls failed in four first starts of MCP Tools, two of them with late keys. `Live` then named each of Acme's three MCP Tools, with `KeysMissing`, and nothing of Globex's. The right taken away from Globex was live after 0.1 s. Three first starts of a Model and three of an OpenAPI Tool passed too.
- **Not tried:** an issuer that stops after agentgateway has its keys, and an issuer that never answers.

**How much slower a call gets,** in ms, for half of the calls and for 99 of 100. This was measured before the driver, with a file made by hand and no token check. Each cell has the range of two rounds, with an MCP client of 2025-06-18 and one of 2026-07-28:

| Load | API alone | Small gateway | Both gateways |
|---|---|---|---|
| 50 calls a second, one after the other | 1.2–1.3 / 11.2–14.0 | 1.9–2.1 / 3.0–4.2 | 2.6–2.7 / 4.0–4.6 |
| 100 calls a second, 20 at once | 0.6 / 1.3 | 1.2–1.4 / 3.5–7.4 | 1.8–2.4 / 5.4–9.5 |

A small gateway used 20 MB and under 1 millicore while idle. With a document of 931 KiB, it used 143 MB for a moment at its start.

**The controller's loops and a real sign-in** came on 26 Dec, in [the run with two customers](../two-customers/README.md#results).

**Not tried:** an agent, many small gateways, TLS to the API, a slow API and a long run.

## Copies that come and go

**27 Dec 2026, for [issue 158](https://github.com/sachiachar/loopstrata/issues/158): no call was cut when a copy stopped, or when the autoscaler took one away.** [scale.sh](scale.sh) ran agentgateway 1.8.1 and the Gateway API 1.7.0 on LKE, with Kubernetes 1.37.4 and two nodes. The driver ran alone. The issuer, the model service and the MCP servers were stand-ins. The copy that was stopped had 50 open calls. Five more began 10 s after the signal.

| A copy is stopped | agentgateway's own settings, 60 s | [gateway.yaml](../../src/controller/drivers/gateways/agentgateway/gateway.yaml), 330 s |
|---|---|---|
| 20 streams (SSE) of 4 minutes, HTTP/1.1 | All were cut, 55 s after the signal | None was cut |
| 20 streams of 4 minutes, HTTP/2, on one connection | All were cut, 55 s after the signal | None was cut |
| 5 answers with no byte for 4 minutes and 50 seconds | All were cut, 55 s after the signal | None was cut |
| 5 tool calls of 4 minutes and 50 seconds | All were cut, 55 s after the signal | None was cut |
| 5 streams of 5 minutes that begin 10 s after the signal | All were refused: the port was closed | None was cut |
| About 60 short calls a second to the Service, over new and open connections, and HTTP/2 | None of 3,576 failed | None of 18,888 failed |
| The copy was gone after | 56 s | 311 s |

**The run found a fault in the driver, which is fixed.** A copy that stops closes its port, and then finishes its calls. `Live` still asked it, and got no answer. With 330 s, in a run before the correction, it didn't say `all` for 295 s, though nothing had changed. Now it leaves out a copy that Kubernetes told to stop and that refuses the connection. In the next run, `Live` missed `all` once, 1 s after the signal. That fits the new copy, which ran before its port was open.

| Memory of one copy | |
|---|---|
| Without open calls | 19 MiB |
| 250, 500, 1,000 and 2,000 open streams, with a piece a second in each | 43, 66, 115 and 215 MiB |
| After the streams | 41 MiB |

| The autoscaler, with a target of 100 open requests for each copy | Result |
|---|---|
| 300 streams at a time, each of 30 s or 2 minutes | A third copy was ready after 24 s |
| Then 30 streams at a time, each of 2 minutes | Two copies again 5 minutes later. That's Kubernetes' own wait |
| Streams that were cut, all this time | None of 960 |
| Short calls to the Service that failed, all this time | None of 36,066 |
| 2,000 streams at one copy, in the step for the memory | 10 copies, the most that the file allows. Later, one copy went each minute at most |

| Size of a call | Result |
|---|---|
| A prompt of 1, 3, 20 and 31 MiB | 200 |
| A prompt of 33 MiB | 413 |
| A tool call of 1 MiB | 200 |
| A tool call of 3 MiB | 413, twice. Once, the gateway closed the connection before the test had sent all of it |

**Not tried:** a real model service, TLS, calls at more than three copies, a node that's emptied or fails, the memory while many large prompts come at once, and the controller's loops with a copy that stops. The small gateways of OpenAPI Tools stop within 5 s, and nobody tried a long call there.

## Limits over two copies

**29 Dec 2026: passed.** [counter_run_test.go](../../src/controller/drivers/gateways/agentgateway/counter_run_test.go) ran two copies of agentgateway 1.8.1, Envoy's `ratelimit` at f69b44c and Valkey 9.2.2, as programs on one computer. The limits are those that the driver writes. `ratelimit` and Valkey have the settings of [counter.yaml](../../src/controller/drivers/gateways/agentgateway/counter.yaml). The issuer and the model service are stand-ins.

| Tried | Result |
|---|---|
| 30 calls of one user over two copies, with a limit of 20 for each minute | 20 passed, and 10 got 429 |
| Another user, another agent, and an agent of the same name in another Org | Each has a count of its own |
| Calls without a user in the token | They count together, as one user |
| Tokens for each user, with whole answers and with streams: 30 for each answer, and a limit of 100 | Four calls passed, and the fifth got 429 |
| An agent's budget and an Org's budget are spent | 429 for all their users. The other agent and the other Org go on |
| Valkey stops, or `ratelimit` stops | 500 from both copies. The driver's `Check` says which one doesn't answer |
| Valkey is killed and starts again | It has the same count as before |
| `ratelimit` has another domain | Every call passes. `Check` refuses this counter |
| A stream that the caller stops early, or an answer without usage | **It counts as 0 tokens.** This is a gap, not a wish |

**Not tried in this test:** anything of Kubernetes. agentgateway read the limits from a file, which the test makes from the driver's objects. The next section has a cluster.

## Limits on a cluster

**29 Dec 2026: passed, with the driver alone.** [limits.sh](limits.sh) ran agentgateway 1.8.1, and `ratelimit` and Valkey from [counter.yaml](../../src/controller/drivers/gateways/agentgateway/counter.yaml), on LKE with Kubernetes 1.37.4 and two nodes. An installation of agentgateway was there already, and the run used its controller. The Gateway had two copies, and the counter a namespace of its own. The issuer and the model service were stand-ins.

| Who reaches the counter | `ratelimit` | Valkey |
|---|---|---|
| A pod with the controller's label, in the controller's namespace | Yes | No |
| Another pod there, or another pod in the Gateway's namespace | No | No |
| A pod with the controller's label, in another namespace | No | No |

| Tried | Result |
|---|---|
| `Check`, with the counter in another namespace | Passed |
| `Live` says `all` after a deploy | The first, without limits: 5.1 s. With limits: 0.2 s. A lower limit: 0.8 s. A higher one: 0.2 s |
| 30 calls of one user over two copies, with a limit of 20 for each minute | 20 passed, and 10 got 429 |
| Another user, and the same agent and user in the other Org | 200 |
| Tokens of a user: 30 for each answer, and a limit of 100 for each day | Four calls passed, and the next two got 429 |
| An agent's budget is spent | 429 for another user of it. An agent without limits and the other Org go on |
| An Org's budget is spent | 429 for its other agent. The other Org goes on |
| A copy of `ratelimit` is replaced while calls run | None of 680 calls failed |
| Valkey stops, or `ratelimit` stops | 500. `Check` says which one doesn't answer |
| Valkey starts again | Calls pass after 9 s. A user without tokens left still gets 429 |
| `ratelimit` starts again | Calls pass after 4 s. That user still gets 429 |

| Time of 100 calls, one after the other | Median | 95th of 100 |
|---|---|---|
| Without limits | 1.7 ms | 2.7 ms |
| With limits | 4.5 ms | 8.3 ms |

**Two earlier tries that day stopped at the installation's own rules,** and the script now fits them. agentgateway's controller had rights in named namespaces only, so it made no copies for the new Gateway. And the admission policy `secrets.loopstrata.org` refused the test's Secret for a model's key, as it should: only the controller may write one. So the Model here has no key.

**Not tried here:** the controller's loops, which [the next section](#limits-from-orgs-and-accesspolicies) has. Not tried in either: a real model service, a Model with a key, heavy load, more than two copies, and namespaces whose NetworkPolicies stop what leaves them. Streams weren't tried here either: the gap in the section before was seen without a cluster.

### Limits from Orgs and AccessPolicies

**31 Dec 2026: passed, with the controller's loops.** This is the step `loops` of [limits.sh](limits.sh), on the same cluster and with the same versions. The loops of the Platform, the Orgs, the Models, the AccessPolicies and the gateways took the limits from two Orgs' resources. Our kinds were in an API server of the test's own. The issuer, the identity provider's driver and the model service were stand-ins.

| Tried | Result |
|---|---|
| The provider has no `counter` | Both AccessPolicies: `Enforceable` is `False`, and the message names `counter`. Calls get 404 |
| The provider gets `counter` | `Published` is `True` after 32 s. The loop waits 30 s for other changes |
| 30 calls of one user, with an Org's limit of 20 for each minute | 20 passed, and 10 got 429. Another user and the other Org go on |
| 100 tokens a day for each user, and 30 for each answer | Four calls passed, and the next two got 429 |
| An agent's `budget` is spent | 429 for another user of it. The Org's other agent and the other Org go on |
| The Org's `modelTokensPerDay` is spent | 429 for its other agent. The other Org goes on |
| The Org gets a higher `modelTokensPerDay` | Calls pass after 33 s. The agent without budget still gets 429 |
| A lower limit in the policy, then a higher one | `Published` after 1.8 s, then after 31 s |
| `counter` is taken out for 100 s | The Orgs lose their rights. The other Org's first call still passed, and the next 24 got 404. The agent without budget got no call through |
| `counter` is put back | `Published` is `True` after 33 s, and the first call of each Org passed. The agent without budget still gets 429 |
| `ratelimit` stops | 500 after 2 s. The Platform's `Reachable` is `False`, and names the counter |
| `ratelimit` starts again | Calls pass after 4 s. A user without tokens left still gets 429 |

**An earlier run that day failed, and showed two faults.** After `counter` was put back, calls got 404 for more than 6 minutes, until the test ended. The driver couldn't see that a configuration without any Org was live, so the loop waited 15 minutes. Meanwhile, `Published` said `True`. Both are corrected.

**Not tried:** a change of the settings while an Org keeps its rights before and after it. How long its calls then stop wasn't measured.

## A Tool with a key

**1 Jan 2027: passed.** [tool-keys.sh](tool-keys.sh) ran agentgateway 1.8.1 with two copies on LKE, beside another installation. An `mcp` Tool was at [a small server](outside/) at Vercel, outside the cluster. That server gives back the headers that it gets. The loops of the Platform, the Orgs, the Tools, the AccessPolicies and the gateways ran, and so did the real reader.

| Tried | Result |
|---|---|
| The reader lists the tools of the server outside | `OperationsFound` is `True` |
| No cluster admin allowed the key's Secret | `CredentialMissing`, and calls get 404 |
| A cluster admin allows it | Both copies send the right key after 35 s |
| What the server outside gets | The key. No piece of the user's token |
| The other Org's Tool names a Secret of the same name, which that Org doesn't have | Calls get 404 |
| A new value in the same Secret | Both copies send it after 59 s |
| Another Secret, in the header `x-api-key` without a prefix | After 36 s. `Authorization` is gone |
| A Secret that doesn't name the server's host | `HostNotAllowed`, and calls get 404 |
| The cluster admin takes the right away | Both copies refuse after 58 s |
| A public name that leads into the cluster | The reader refuses it |
| The driver gets that name all the same, and the server there has a certificate that no authority signed | The call fails with 500. The server got connections, and no request |
| Search for the three keys in logs, ConfigMaps, Events, statuses and the gateway's resources | None found |

**The key's Secret was in the Org's namespace in this run.** Since then, [a Platform admin makes it](../../docs/CONTROLLER.md#who-puts-a-key-where) in the controller's namespace, and nobody allows it. The script now tries that way, and hasn't run on a cluster since.

**Stand-ins:** the identity provider's driver, the issuer of tokens, the server outside, and the caller. Our kinds were in an API server of the test's own. The cluster's admission policy lets only the installed controller put its owner's mark on a Secret, so the test used another label there.

**An earlier run that day failed** before it tried anything: the test's Platform named no gateway for models.

**Not tried in this run:** a real vendor, an agent and the identity broker in front, and an `openapi` Tool with a key. Later that day, an agent on another installation used a real vendor's server with a key, through the broker.

## Run it

You need Docker, [kind](https://kind.sigs.k8s.io/), Helm, kubectl and Go. It takes about 10 minutes. The longest part is the wait for the copy that was cut off:

```sh
tests/agentgateway/run.sh          # KEEP=1 tests/agentgateway/run.sh keeps the cluster
```

[run.sh](run.sh) makes the kind cluster `lt-62-agw` and installs agentgateway as [the skill](../../.claude/skills/driver-agentgateway/SKILL.md) says. It builds [the test](../../src/controller/drivers/gateways/agentgateway/try/try_test.go) into an image, which is both the stand-ins and the runner. It runs five steps, each in a pod, as the controller's service account: `rights`, `remove`, `move`, `cut` and `heal`. Before `cut`, it cuts one copy off from agentgateway's controller. Before `heal`, it gives the network back. It deletes the cluster at the end. The key of the model service is made up for the run, and never printed.

With `EXTERNAL_KEY_FILE=<a file with a key for Anthropic's API>`, it also runs the step `external` after `rights`. That sends four short requests to Anthropic, with `claude-haiku-5-5` and at most 16 tokens each. The key goes into a Secret in the cluster, and isn't printed. `ONLY_EXTERNAL=1` stops after that step. Without the script, `go test` skips the test.

**[The first starts](#first-starts)** need the same programs, and take about 20 minutes, or somewhat more with the starts of Models and MCP Tools. The cluster is `lt-224-first`, and the script deletes it at the end:

```sh
tests/agentgateway/first.sh        # ROUNDS="new again" tests/agentgateway/first.sh does only these two
```

**[Copies that come and go](#copies-that-come-and-go)** needs [the test cluster](../cluster/README.md), Helm and Go, and no Docker. It takes about 40 minutes: the calls and the autoscaler's own waits are long. It installs everything, and removes it at the end:

```sh
tests/agentgateway/scale.sh        # STEPS="drain" tests/agentgateway/scale.sh runs only this step
```

**[Limits on a cluster](#limits-on-a-cluster)** needs [the test cluster](../cluster/README.md), an installation of agentgateway in `agentgateway-system`, and Go. It needs no Docker. Run [image.sh](../cluster/image.sh) first: it makes the registry. It uses four namespaces of its own, `lt-119-…`, and one NetworkPolicy in `agentgateway-system`. It stops if the installation beside it changes, and removes its parts at the end. Its image stays in the cluster's registry:

```sh
OUTSIDE=https://<host> tests/agentgateway/tool-keys.sh   # a Tool with a key. First put outside/ online: run `vercel deploy --prod` there. Delete that project after the run
tests/agentgateway/limits.sh       # tests/agentgateway/limits.sh --remove removes what an earlier run left
```

It has two steps, and `STEPS` chooses one:

| Step | Who gives the driver its limits | Time |
|---|---|---|
| `driver` | The test. [limits_test.go](../../src/controller/drivers/gateways/agentgateway/try/limits_test.go) has it | About 5 minutes |
| `loops` | The controller's loops, from Orgs and AccessPolicies. [limits_loops_test.go](../../src/controller/drivers/gateways/agentgateway/try/limits_loops_test.go) has it | About 8 minutes |

A cluster has one Platform at most, and the test cluster can have one already. So the pod of `loops` has an API server of its own for our kinds, with our admission policies and the controller's rights. The gateway and the counter are the cluster's. The script downloads that API server once, and checks its hash. It doesn't start in the last 30 minutes before midnight UTC, because the counts for a day start again then.

**The joint run** needs the same programs as the first run, and takes about 20 minutes:

```sh
tests/agentgateway/joint.sh        # STEPS="rights remove" tests/agentgateway/joint.sh runs only these steps
```

It makes the kind cluster `lt-171-joint`, and deletes it at the end. The controller asks Anthropic's address whether it answers, without a key. Keep the computer awake: a computer that sleeps makes the times wrong. [cluster.sh](cluster.sh) has what the scripts here share, [gateway.sh](gateway.sh) what [the run on a real cluster](../two-customers/README.md) uses too, and [joint_test.go](../../src/controller/drivers/gateways/agentgateway/try/joint_test.go) the steps.

**[Limits over two copies](#limits-over-two-copies)** needs Go and three programs, and no cluster. It takes about 15 seconds. Put `agentgateway`, `ratelimit` and `valkey-server` in one folder: the first is in [agentgateway's releases](https://github.com/agentgateway/agentgateway/releases/tag/v1.8.1), and the others are built from source. `COUNTER_PROGRAMS` is that folder:

```sh
(cd src/controller && COUNTER_PROGRAMS=<the folder> go test -count=1 -run TestTwoCopiesCountTogether ./drivers/gateways/agentgateway/)
```
