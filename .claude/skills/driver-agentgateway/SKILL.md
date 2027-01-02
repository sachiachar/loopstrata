---
name: driver-agentgateway
description: The agentgateway driver, for the model gateway and the tool gateway. Use when working on agentgateway, on how a gateway's rules are rendered, deployed and confirmed on each copy, or on how a gateway checks an agent's token, its grant and the user's role.
---

# agentgateway

Modules **gateways**, parts `models` and `tools`: [agentgateway.py](../../../src/drivers/gateways/agentgateway.py). [Its settings](../../../docs/REFERENCE.md#gateways-agentgateway), [its features](../../../docs/REFERENCE.md#drivers).

## How it does its part

**Built in part,** in Go: [the driver](../../../src/controller/drivers/gateways/agentgateway/agentgateway.go), against agentgateway **1.8.1**. It has the three steps that [issue 33](https://github.com/sachiachar/loopstrata/issues/33) agreed. [The gateways' loop](../../../docs/CONTROLLER.md#what-the-gateways-loop-does-now) calls them. The two [ran together](../../../tests/agentgateway/README.md#the-joint-run) on kind on 25 Dec 2026, for Models only.

| Step | What the driver does |
|---|---|
| **Render** | Makes the rules of one part as Kubernetes objects, in one JSON list. The same input gives the same bytes. The hash covers them and the version of each Secret, but no secret |
| **Deploy** | Lists its own objects in the Gateway's namespace. It first removes those that the configuration doesn't have, and then writes only what differs, 16 at a time. The routes that answer with the hash come last, and only if every other write and removal succeeded. It doesn't wait for the copies. It does wait some seconds for a new [small gateway](#openapi-tools) |
| **Live** | Asks each copy of the gateway, at the pod's own address, which configuration it uses: at every Org's route, over one connection for each copy, and 16 copies at once. It says `all` only when each running copy answered with the new hash |

For each Org that uses the provider, it writes:

| Object | Name | What it does |
|---|---|---|
| A route and a policy | `<provider>.<part>.<org>` | Answers at `/.loopstrata/<part>/<the Org's uid>` with the hash, without a token. Live asks there. The path has the uid, so that nobody can try names to find which Orgs the gateway serves |
| A route and a policy, only while the configuration has no Org | `<provider>.<part>` | Answers at `/.loopstrata/<part>` with the hash. So Live sees that the last Org's rights are gone |
| A route and a policy, for each Model that an agent is granted | `<provider>.models.<org>.<model>` | Path `/models/<org>/<model>`. Only a token of the Org's issuer and the gateway's audience, and only the agents granted that Model |
| A backend for each Model | `<provider>.models.<model>` | The service's address, and the Model's name there, fixed. A Secret of that name holds the key |
| A Secret and a backend, for each Tool's key | `<provider>.tools.<org>.<tool>.key-<hash>` | The Secret holds a copy of the key. No route leads to the backend: it only shows the driver that the Secret is there, since the controller can't list Secrets |
| A backend, a route and a policy, for all of an Org's Tools | `<provider>.tools.<org>.all` | Path `/tools/<org>`: [one MCP address](#one-address-for-an-orgs-tools). The route checks the issuer and the agent. The backend checks, for each operation of each Tool, the agent's grant and a role that may use it |

- **Each rule checks the issuer and the agent together:** `jwt.iss == "<issuer>" && jwt.azp in [...]`. That's why it has `org-issuers`.
- Every object has the labels `loopstrata.org/owner` (the uid of the Org, or of the Model), `loopstrata.org/gateway` (the provider) and `loopstrata.org/part`.
- An object of the driver's name without its labels stays as it is. Deploy says `NotOurs`, and doesn't write that Org's routes.
- An object with the driver's labels and the mark of an earlier owner, such as a Model deleted and made again, is removed. The next deploy writes the new one.
- A Tool's backend must be a Service in the Org's own namespace, unless [it has a key](#a-key-for-a-tools-backend). The gateway resolves the name itself, and sends the backend the user's token.
- The issuer's keys, and a model service that takes a key, need https, or http to a Service in the cluster.
- What it can't enforce is left out, with the reason: see [Not built or checked](#not-built-or-checked). Leaving out takes rights away, and never gives one.
- **There are two hashes.** Each Org's route at `/.loopstrata/` answers with the hash of the whole configuration, and Live asks for that one. Every response of an Org's other routes has the header `x-loopstrata-config`, with the hash of that Org's own part: its objects, and the versions of the keys that its Models use.

**Set up agentgateway first.** The driver makes no Gateway and no pod:
1. Install agentgateway 1.8.1, and make a namespace for the Gateway. The default is `loopstrata-gateways`.
2. Apply [gateway.yaml](../../../src/controller/drivers/gateways/agentgateway/gateway.yaml). It makes the Gateway, with one HTTP listener that takes routes from its own namespace only. [Its settings](#copies-that-come-and-go) let copies come and go without cutting a call.
3. The same file has the policy `loopstrata-deny`, which refuses every call that no route of the driver allows. The driver's `Check` refuses the provider without it. If you change the Gateway's name, change it there too.
4. Apply [controller-agentgateway.yaml](../../../policies/controller-agentgateway.yaml), with the namespace changed if you use another.
5. For Tools with an `openapi` backend, [set up their namespace](#openapi-tools) too. For limits and budgets, [install the counter](#limits-and-the-shared-counter).
6. Keep the Gateway's certificates and agentgateway's own Secrets in another namespace. The controller can get any Secret in this one by name.
7. Don't let Orgs' teams create Services. An `ExternalName` Service in an Org's namespace could send its Tool's calls to another Org.

**To move to another namespace or Gateway,** keep the first Gateway and the controller's rights there. The loop takes the rights away there first, with the settings of the last deploy ([how](../../../docs/CONTROLLER.md#what-the-gateways-loop-does-now)). Remove them when `GatewaysDeployed` is `True`.

## Copies that come and go

A call can take 5 minutes, the longest request. A copy that stops must first finish its open calls. agentgateway's own settings give it 60 s. [gateway.yaml](../../../src/controller/drivers/gateways/agentgateway/gateway.yaml) has these instead:

| Setting | Value | Why |
|---|---|---|
| `shutdown.min` | 15 s | The copy still takes new calls for this long, until no node sends it any. Then it closes its port |
| `shutdown.max` | 330 s | A call can begin 15 s after the signal and take 300 s. agentgateway cuts what's open 5 s before `max`: so 325 s, and 10 s are left |
| `terminationGracePeriodSeconds` | Not set | agentgateway's controller sets it to `shutdown.max`. One that you set can be shorter, and then Kubernetes kills the copy |
| `podDisruptionBudget` | `maxUnavailable: 1` | Work on the nodes takes one copy at a time |
| `topologySpreadConstraints` | Evenly over the nodes, `DoNotSchedule` | A node that fails takes only its share of the copies. With `nodeTaintsPolicy: Honor`, a node that's being emptied doesn't count |
| `rollingUpdate` | `maxUnavailable: 0` | An update starts the new copy first |
| `horizontalPodAutoscaler` | 2 to 10 copies, at `agentgateway_requests_active` 100 each | The number of open requests: a stream counts until its end. CPU says little about calls that wait for a model |
| `replicas` | Not set | The autoscaler sets it. With both, each change of the Gateway would set the number back |
| `image` | The tag and its digest | A tag can move. The DaemonSet `gateway-image` keeps the image on each node, so that a new copy starts at once. Change both together |
| `resources` | 128 MiB, 1 GiB at most | On 27 Dec 2026, a copy used 19 MiB when idle, 115 MiB with 1,000 streams and 215 MiB with 2,000: about 100 KiB for each. Prompts come on top: see `maxBufferSize` |

- **The autoscaler needs a source for its number.** Kubernetes has none for `Pods` metrics. Install Prometheus and [its adapter](https://github.com/kubernetes-sigs/prometheus-adapter), or another that serves `custom.metrics.k8s.io`. [The test's settings](../../../tests/agentgateway/metrics.yaml) show the rule. Without a source, the autoscaler keeps two copies, and adds none.
- **100 is a first value,** and not from a real load. [Issue 164](https://github.com/sachiachar/loopstrata/issues/164) measures more.
- **To move from fixed `replicas` to the autoscaler** can take the Gateway to one copy for a moment: Kubernetes then sets the number to 1, until the autoscaler sets 2. This is Kubernetes' documented behaviour, and wasn't tried. Do it when few people ask.
- **`maxBufferSize` isn't set,** on purpose. agentgateway 1.8.1 keeps a model call of up to 32 MiB in memory, and other calls of up to 2 MiB. A larger one gets 413. On 27 Dec 2026, a prompt of 31 MiB passed, and one of 33 MiB and a tool call of 3 MiB got 413. The setting replaces both limits with one. agentgateway's own description says that the default is 2 MB, and doesn't name the 32. If many large prompts come at once, 1 GiB isn't enough: raise it, or set a lower `maxBufferSize`.
- **A copy that finishes its calls doesn't hold back a deploy.** Once its port is closed, no new call reaches it, and Live leaves it out. Until then, it must have the newest rules as any other copy. Live leaves it out only if Kubernetes told it to stop and it refuses the connection. One that gives no answer still counts.
- **agentgateway's own tests** at 1.8.1 stop a copy with one open request, with HTTP/1.1 and HTTP/2, of 1 s. They don't have a stream (SSE). [Ours](../../../tests/agentgateway/README.md#copies-that-come-and-go) do.

## One address for an Org's Tools

An agent has one `MCP_URL`. So all Tools of an Org are at `/tools/<org>`, as [issue 177](https://github.com/sachiachar/loopstrata/issues/177) agreed. The Org's backend has a target for each Tool. `ToolsAt` gives the address, and `ModelAt` gives a Model's. The controller writes both in `routes-<org>`. [It ran with this driver](../../../tests/two-customers/README.md#results) on 27 Dec 2026: a test agent used both addresses, through the identity broker.

| Question | Answer |
|---|---|
| What does an agent see? | `<tool>_<name>`, with one underscore, also for an Org with one Tool. The name is the operation's name **at the backend**: 1.8.1 can't give another. So a `backendName` shows |
| Which names are left out? | An operation whose `<tool>_<name>` has more than 64 characters, or others than letters, digits, `_` and `-`. A model API refuses a whole request for one such tool |
| Who may call what? | A rule names the Tool, its operations, the issuer, the agents and the roles. Operations that the same agents and roles may use share a rule |
| Which servers does a list ask? | Those of the Tools that the agent is granted. Each target has a `condition` for that. 1.8.1 refuses one if there's only one target, so the driver leaves it out for an Org with one Tool |
| What if a server fails or hangs? | `failureMode: FailOpen` leaves it out of the list, and the other Tools go on |
| How long may a request take? | With the header `Loopstrata-Tool-Call: true`, 5 minutes. Any other, 15 s, and 3 s for each step. The identity broker sets the header, and passes on none of the agent's |
| How is a call refused? | With 400 and -32602, if the agent has another operation of the Tool. If it has none, the condition hides the Tool. A client with a session (MCP 2025-06-18) then gets 500 and -32603, "unknown service". One of 2026-07-28 gets 400 |
| How many Tools? | At most 128 for an Org, and 256 rules together. The first Tools by name are served, and the others are left out with `NotSupported` |

**A server that hangs delays only the agents that are granted its Tool.** On kind, on 26 Dec 2026, each list took 9 s. A client that opens a session first waited 21 s in all: 3 s to open it, 9 s to confirm it, and 9 s for the list.

**1.8.1 doesn't translate between the MCP form of 2026-07-28 and the earlier ones.** A client of one form gets an error at a server that has only the other ([issue 246](https://github.com/sachiachar/loopstrata/issues/246)). A list leaves out the Tools of such a server. `server/discover` fails with -32601 if one of the agent's servers has only an earlier form. A client then falls back to that form, and doesn't get the Tools of servers with only the new one. So give an Org MCP servers with a form in common. Tried on 26 Dec 2026, in standalone mode.

**A change of one Tool writes the object that all of the Org's Tools use.** So Deploy keeps this order ([tooldeploy.go](../../../src/controller/drivers/gateways/agentgateway/tooldeploy.go)):
1. Take out of the backend each right that the configuration doesn't have, and each Tool whose server changed. If other agents or roles get an operation, only those keep it now whom the old rule and the new one both allow.
2. Write the new small gateways, and wait for them.
3. Write the new backend.

A Tool that only moves to a new small gateway keeps its place meanwhile. If nothing waits, step 1 writes the new backend at once. If a small gateway can't be written, only its Tool is taken out.

## A key for a Tool's backend

An `mcp` Tool with a `credential` and `actsAs: agent` can be at a public host. The gateway sends the key in place of the user's token. [CONTROLLER.md](../../../docs/CONTROLLER.md#the-key-of-a-tool) says who makes the Secret, and where.

| In the backend `<provider>.tools.<org>.all` | For a Tool with a key | For any other |
|---|---|---|
| The target's `policies.auth` | `secretRef`, and `location.header` with the Tool's header and prefix | `passthrough`: the user's token |
| The target's `policies.tls`, with https | `{}`: the system's CAs, and the host's name | The same |

- **Each target has its own `auth`, and the backend has none.** So a target without a key can't fall back on the token of the user.
- **The Secret's name has a hash** of the Tool's uid, the host, the header's key and the Secret's version. So a new key never goes to the old host, and an old key never to the new one.
- **The order of a deploy:** the new Secret, then the Org's backend, and last the removal of the old Secret. If a Secret can't be written, only its Tool is left out, and the deploy is tried again.
- **A vendor also gets some headers that aren't secret:** `traceparent` with a random id, `User-Agent: loopstrata-broker`, `Loopstrata-Tool-Call`, and those of MCP. Read in the code of 1.8.1: it passes a request's headers on to each target, and its Kubernetes kinds have no setting for one target to remove some.
- **agentgateway can also send a key in the address or a cookie, several keys, or an exchanged OAuth token.** The API has no field for these, so the driver doesn't use them.
- **A public name can lead to an address inside the cluster.** The gateway then opens TLS there, and sends nothing unless the certificate is right for the name.
- **Run on 1 Jan 2027** on LKE, [with a server outside the cluster](../../../tests/agentgateway/README.md#a-tool-with-a-key). It got the key, and `User-Agent`, `Loopstrata-Tool-Call` and MCP's headers as the caller sent them. A server with a wrong certificate got a connection and no request. The key's Secret was in the Org's namespace then, and the driver is the same since. That day, an agent also used Exa's MCP server with a key, with the identity broker in front. The calls took 0.8 and 0.9 s. It worked again after the Secret moved to the controller's namespace. **Not seen:** which headers Exa got.

## OpenAPI Tools

agentgateway 1.8.1 reads an OpenAPI document only from a file, and its Kubernetes kinds can't name one. So each Tool with an `openapi` backend gets a small gateway of its own: the same image, in standalone mode, behind the first gateway.

```
agent --> first gateway --------------> small gateway -------------> the Tool's API,
          the token, the agent's        one for each Tool and        a Service in the
          grant, the user's role        document, in a namespace     Org's own namespace
          (as for every Tool)           without Secrets
```

**To switch it on,** set `openapi` in the provider's `config` ([its fields](../../../docs/REFERENCE.md#gateways-agentgateway)). Without it, the driver leaves each `openapi` Tool out with `NotSupported`, and says that the setting is missing.
1. Install [controller-openapi.yaml](../../../policies/controller-openapi.yaml), with the other policies. It makes the namespace `loopstrata-gateways-openapi`, gives the controller its rights there, and [limits what it may start](../../../docs/CONTROLLER.md#what-the-admission-policies-refuse). Give no Org's team rights there.
2. If you use another namespace, or a copy of the image in your own registry, change the file. The policies hold where the namespace has the label `loopstrata.org/small-gateways: "true"`. `Check` refuses one without it.
3. Give the namespace a quota. Each small gateway asks for 32 MiB and 10 millicores. While documents change, the old and the new ones run together.
4. Set `image` to the first gateway's version, with its digest. Another image starts every small gateway again.
5. Close the first gateway's statistics port, 15020, with a NetworkPolicy. By default, any pod can read it.

`Check` sees the label, and not whether the policies are installed. If you change what the driver writes for a small gateway, change the policies too: the tests in `cluster/` try the driver's own objects against them.

**How it works:**
- **A small gateway never changes.** Its name is a hash of all that's in it. A new document gets a new small gateway, since a running agentgateway keeps its old document when it can't load a new one.
- **Its file has only what was approved:** each approved operation at its approved method and path, and the API's host from the approval. A rule refuses arguments that the document doesn't have. It passes on only an allow-list of headers.
- **Deploy** writes the new small gateways, waits 6 s at most for them to start, and then sends them the calls. It removes the old ones last. A right that's taken away doesn't wait for this.
- **Live** asks every small gateway for its name, through each copy of the first gateway. The first gateway has a route for that, `/.loopstrata/small/<name>`, which leads to port 3001. Live names each Tool in `Left`, with `NotLive`, until its small gateway answers through every copy, and agentgateway has taken the whole policy of the Tool. The other Tools and Orgs go on.
- **`toolsPerOrg`** limits the `openapi` Tools of one Org. Of more, the first by name are served, and the others are left out with `NotSupported`. So a new Tool can push out one with a later name.
- **To switch it off,** first take the Tools out of the AccessPolicies. Without the setting, the driver doesn't know the namespace any more, and removes nothing there.

**Left out, with a reason:** an API over TLS, or outside the Org's own namespace; a document that isn't OpenAPI 3.0; an operation with a cookie parameter, or a parameter given as `content`; a body that isn't `application/json` with a schema or `application/octet-stream`; a document that's too large for a ConfigMap with its rules.

## Watch out for

These come from [the runs on 17 and 18 Dec 2026](../../../tests/agentgateway/README.md#results): the first with rules made by hand, the second with the driver's own rules.

- **A rule on the agent's name alone isn't enough.** Several issuers in one gateway only make a token valid: none is tied to a rule. A client that Acme's realm named `agent-globex--a` passed such a rule.
- **A route whose policy is gone isn't "not live".** It could let anybody through. Live then gives an error, and names nothing. The next deploy writes the policy again. The loop sends none by itself for this.
- **Kubernetes' status isn't proof.** One copy, cut off from agentgateway's controller for a minute, allowed a removed right for 857 seconds. All that time the policy said `Accepted`, the Gateway `Programmed` and the pod `Ready`. Only that copy's own answer showed it. So never confirm from status.
- **After an Org's first deploy, a copy can answer 401 for a moment.** In the joint run, a valid token was refused first, and allowed at a later try. agentgateway's controller fetches an issuer's keys only once a policy names them, and hadn't got them yet. So Live names each Model and Tool whose policy isn't `Valid` in `Left`. All of an Org's Tools have one policy, so it names each of them: with `KeysMissing` if the policy's status names the `jwks`, and else with `NotLive`. The other Orgs go on. It passed on LKE on 26 Dec, in eight first starts ([the results](../../../tests/agentgateway/README.md#first-starts)). Once agentgateway has the keys, it keeps them while the issuer doesn't answer: read in its code, not tried.
- **Open calls go on.** A model's stream and a tool call that were open when a right was taken away ran to their end. New calls were refused at once.
- **Never use `Deny`.** agentgateway's docs say a `Deny` whose expression fails allows the call. The driver uses `Allow` only. A missing claim makes an expression fail, and the call is refused.
- **Only `Strict` for tokens.** The modes `Optional` and `Permissive` let a call without a token through.
- **A tool call that's refused answers 400,** with the JSON-RPC error -32602, and not 403. A tool that isn't allowed is left out of the list.
- **A route can reach a copy before its policy.** agentgateway doesn't say in which order a copy gets the objects. The policy `loopstrata-deny` then refuses the calls.
- **A limit on a claim that a token lacks counts nothing.** It needs a default, such as `default(jwt.x, "nobody")`. [More on limits](#limits-and-the-shared-counter).
- **The model's name is fixed in its backend.** Without it, an agent granted one model of a service could ask that service for another.
- **So is the path.** Without `path` in the backend, agentgateway 1.8.1 sent the call's own path, such as `/models/acme/m1/v1/chat/completions`, to the model service.
- **And so is the format.** An AI backend takes each call as OpenAI's completions unless `policies.ai.routes` names another type for the path's end. Without it, a call to Anthropic's API in Anthropic's format got an answer in OpenAI's, on 18 Dec. A call in OpenAI's format at `/v1/chat/completions` is still translated.
- **agentgateway's controller writes each object's status,** also when a policy's route goes. So a delete with the `resourceVersion` that a list gave can fail. Deploy reads the object again, and removes it only if it's still the driver's. It does the same for a write.
- **A deploy can take longer than the 20 s that the loop gives it.** So removals come first, and policies whose rules change come before those that only get another hash. The loop sends the same configuration again, and that deploy goes on where the last one stopped. Keep this order: with writes first, 21 routes of an Org that left were still there after one deploy with 16,000 objects.
- **Never put an Org's own hash in the routes that Live asks.** If an Org leaves, or a Model that Orgs share changes, no other Org's own hash changes. A copy that's cut off would then pass for one that has the new configuration.
- **Write each field that the API server would fill in.** The driver compares a whole `spec` with the one on the cluster. A field that it leaves out looks like a change each time: it sent updates that changed nothing, and the log named them. On a cluster with the Gateway API 1.7.0, that was `group` and `kind` in `parentRefs`, and `weight` in `backendRefs`. In a policy with limits, `group` and `kind` of the counter's `backendRef` are filled in too. When you write a new field, look for `default` in its CRD, and add it to `filled` in [cluster_test.go](../../../src/controller/drivers/gateways/agentgateway/cluster/cluster_test.go). Objects in the small gateways' namespace are compared in another way, and need nothing.
- **A change of one Org writes that Org's objects, and one small policy for each Org:** the one with the hash. On 26 Dec 2026, on a laptop with a real API server and stand-ins for agentgateway's kinds, a deploy without one Org took 0.4 s with 4,000 objects, and 1.6 s with 16,000. Most of that is the list.
- **A copy cut off from the controller for a minute** needed about 115 s after its network came back to get the new rules, on 18 Dec. On 17 Dec, one needed 796 s.
- **The gateway calls a backend in the HTTP version of its own client.** With HTTP/2 without TLS from the client, 1.8.1 sent HTTP/2 to a model service that spoke only HTTP/1.1, and answered 503. Seen on 27 Dec 2026. The identity broker uses HTTP/1.1 there.
- The admin port, 15000, listens on the pod's loopback only. The driver doesn't use it.
- **Without a time limit, 1.8.1 ends a tool call after 10 s.** The driver sets 5 minutes, the longest request of `agent-proxy`: in the rule for tool calls of each Org's route, and in the file of each small gateway. The limit holds until the answer begins. It has two fields. `backendRequest` limits each step at the Tool, and agentgateway can take three: open a session, confirm it, call. `request` limits all of them together. A call to a Model has no limit of 10 s: one of 14 s passed on 26 Dec 2026, in standalone mode. The driver sets none there.
- **So a Tool that hangs keeps its call open for up to 5 minutes.** The agent needs [limits of its own](../../../docs/AGENT-GUIDE.md#time-limits). A list has [a shorter limit](#one-address-for-an-orgs-tools).
- **In standalone mode, 1.8.1 starts with a plain OpenAPI 3.1.0 document,** and stops with others of 3.1. The driver refuses all of 3.1 itself.
- **A wrong expression in `transformations` passes on every header,** and says nothing. So a test must look at what the API gets.
- **A rule for MCP tools can't see a call's arguments.** 1.8.1 sends each query parameter that the model gives, also one that the document doesn't have. The rule that refuses it is on the route, and reads the body.
- **An MCP server's words go to the agent unless something replaces them.** That's each tool's description, and the server's `instructions` in the answers to `initialize` and `server/discover`. The driver writes `guardrails` in the backend's policy `mcp`, each a CEL expression on the answer. agentgateway evaluates them itself. If one can't be evaluated, the client gets an error, and not the server's words. Read in the code of 1.8.1, and the replacing tested on 26 Dec 2026.
- **Those expressions run once, on the answer for all of an Org's Tools.** They see the names that the agent sees, such as `orders_get_order`, after the rules took out what the user may not use. Each gets what the one before made, and can read the token. So an agent reads the descriptions only of Tools that it was granted. Tried on 26 Dec 2026 with 1.8.1 in standalone mode, with three Tools and two agents. JSON's form of a string is also CEL's, so the driver writes the words as JSON. Quotes, a new line, `<` and an emoji passed.
- **1.8.1 doesn't translate between forms of MCP.** A client of 2025-06-18 at a server of 2026-07-28 only got the server's error, -32022. The other way round, it got 400. With `sessionRouting: Stateless`, a server with sessions gets a new session for each request, and its end.
- **Without a wait after a new pod is ready,** 4 to 6 of 900 calls failed at a switch to a new small gateway. Deploy now waits 1.5 s.
- **A small gateway that answers isn't enough.** The first gateway can still fail to reach it. Live asked the pod itself until 26 Dec 2026, and calls failed after it said `all`. agentgateway's logs showed four causes:
  - *Its node doesn't know the new Service yet:* `Connection refused`, for up to 0.3 s after each first start.
  - *It has an old address.* A Tool that's taken away and comes back has a small gateway with the same name, at another address. agentgateway 1.8.1 keeps an answer of DNS for as long as DNS says, and CoreDNS keeps it too: 30 s each on LKE. Calls to the old address got no answer for up to 25 s.
  - *The network drops the packets of one copy* to the new pod for some seconds: `deadline has elapsed`. We saw it with Calico, and don't know why.
  - *It has no keys yet.* agentgateway's controller fetches an issuer's keys only once a policy names them. Until then, the copies have the policy without a key, and each valid token gets 401: `token uses the unknown key`. The policy's status says `PartiallyValid`. A Model and an `mcp` Tool have this one too.

  Live now asks through each copy, and also waits until the status of the Tool's policy says `Valid`. In twenty first starts on 26 Dec, under about 50 calls a second, none of 9,097 calls failed after Live said `all` ([the results](../../../tests/agentgateway/README.md#first-starts)). So never let Live ask a small gateway's pod itself.
- **A Tool that comes back within about a minute can be out of use for as long as DNS keeps its old address.** Its status says `NotLive` until then.

## Limits and the shared counter

**Built, and run on 29 Dec 2026** with agentgateway 1.8.1, Envoy's `ratelimit` at f69b44c and Valkey 9.2.2: [as programs](../../../tests/agentgateway/README.md#limits-over-two-copies), and [on LKE](../../../tests/agentgateway/README.md#limits-on-a-cluster) with the driver alone. On 31 Dec 2026 they ran there [with the controller's loops](../../../tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies). [Decision 0016](../../../docs/decisions/0016-shared-counter-for-limits.md) says why there is a shared counter.

**To switch it on:**
1. Install [counter.yaml](../../../src/controller/drivers/gateways/agentgateway/counter.yaml). It makes the namespace `loopstrata-counter`, two copies of `ratelimit`, one Valkey with a volume, and the NetworkPolicies.
2. Make the Secret `store` in that namespace, with the key `password`. Use letters and digits only: `ratelimit` reads a `:` as the end of a user's name.
3. If the Gateway, the controller or their namespaces have other names, change the NetworkPolicy `ratelimit` and the ReferenceGrant.
4. Set `counter: { namespace: loopstrata-counter }` in the provider's `config`. Without it, a policy with limits or budgets isn't `Enforceable`.
5. Does a NetworkPolicy stop what leaves the Gateway's namespace or the controller's? Then allow both the way to `ratelimit`, port 8081. counter.yaml only allows what comes in to the counter. This wasn't tried.

**A change of `counter` stops calls for a short time.** It's one of the provider's settings, so the loop first takes the rights of all Orgs away, and then gives them again. If `counter` is taken out, an Org whose limits need it stays without rights. On LKE on 31 Dec 2026, `Published` was `True` 33 s after `counter` was put back, and calls passed. 30 s of that is the loop's wait for other changes.

The controller needs no new rights. `Check` asks the counter two questions that count nothing. A limit of 0 must be refused, and a limit of 1 must be allowed. So it finds a counter that's down, one without its store, and one with another domain.

**What's counted:**

| Limit | Of | Counted for |
|---|---|---|
| `user-requests`, `user-tokens` | An agent's `perUser`, or the Org's if it has none | The Org, the agent and the user |
| `agent-tokens` | An agent's `budget.modelTokensPerDay` | The Org and the agent |
| `org-tokens` | The Org's `limits.modelTokensPerDay` | The Org |

The Org and the agent are counted by their uids. So a new one with an old name starts at 0. The user is the token's `sub`. All calls without a user count as one user.

**What goes wrong:**
- **Use `rateLimit.global`, never `local`.** Local limits count in each copy alone.
- **Give every CEL expression of a limit a default:** its entries, `cost` and `limitOverride`. If one fails, agentgateway drops that limit without an error. If all fail, it asks nothing and lets the call through.
- **`ratelimit` lets a call through if it doesn't know the domain,** also when the call brings its own limit in `limitOverride`. This was tried. `Check` refuses such a counter, but nothing stops the calls if somebody changes the domain later.
- **Keep `failureMode` at `FailClosed`,** the default. A call gets 500 if the counter or its store doesn't answer.
- **Tokens are counted after the answer.** Before the call, agentgateway only asks if the limit is passed already. If the report after the answer fails, nothing repeats it.
- **A stream that the caller stops early counts as 0 tokens.** So does an answer without usage. An agent can so use more than its budget. agentgateway's Kubernetes API has no setting for this. A limit for requests does count these calls. The maintainer accepted this gap on 29 Dec 2026.
- **One global limit policy applies to a route.** It can have up to 16 descriptors, so the limits of a user, an agent and an Org go into one policy.
- **An expression has at most 16,384 characters,** and a limit names each agent of the route, with its uid. So a Model with limits takes fewer agents than one without. If they don't fit, the driver leaves that Org's route out.
- **A limit above 4,294,967,295 is refused.** The counter takes no higher number.
- **Raise a limit during the day, and the count stays.** Valkey keeps it over a restart too, but for about the last second.
- **When Valkey's memory is full, it refuses to count,** and so the calls are refused. Don't change `noeviction`: another policy forgets counts.
- **Valkey is one copy.** While it restarts or moves to another node, calls with a limit are refused. On LKE, calls passed again 9 s after its start, and the counts were still there.
- **agentgateway's controller can have rights in named namespaces only.** Then it makes no copies for a Gateway in another namespace. Give it the same role there with a RoleBinding, as [limits.sh](../../../tests/agentgateway/limits.sh) does.
- **The API server gives the same answer, 422, for a resource that isn't valid and for one that an admission policy refuses.** The driver's message names both. `secrets.loopstrata.org` refused a test that wrote a model's key and wasn't the controller.

## Not built or checked

- **Run against the real product** on 18 and 25 Dec 2026, with a stand-in issuer, and on 25 Dec with Keycloak and the controller's loops: [the results](../../../tests/agentgateway/README.md#results). That day also [on LKE](../../../tests/two-customers/README.md#results), with two nodes and the tokens of users. The small gateways ran on 25 Dec too, [without the loops](../../../tests/agentgateway/README.md#openapi-tools), and on 26 Dec [with them, for two Orgs](../../../tests/two-customers/README.md#results). Not with TLS or more than two copies.
- **One address for an Org's Tools ran on kind on 26 Dec 2026,** [with the driver alone](../../../tests/agentgateway/README.md#one-address-for-an-orgs-tools). MCP servers and a small gateway were behind it together. On 27 Dec it ran [with the controller's loops, Keycloak and the identity broker](../../../tests/two-customers/README.md#results), on LKE. Not tried: more than two copies, and load.
- **Live asks each Org's route, and not each rule.** That a copy has the new hash at those routes doesn't prove it has every other object of the deploy. In five rounds on 18 Dec, each copy refused a removed right before it answered with the new hash. That isn't proof of an order.
- **The limits ran on a cluster** with the driver alone, and with the controller's loops. Not tried there: a real model service, a Model with a key, heavy load, more than two copies, and streams.
- **The limits of a policy's `services` have no effect yet.** The driver gives `eval-runner` and `knowledge-base` no route, so they can't call a Model at all.
- **`budget.then` isn't built.** agentgateway can't change the Model when a budget is spent. The driver doesn't have `budget-switch`, so a policy with `then` is refused.
- **The decision log isn't built.** The contract needs it. Whether agentgateway's access log can hold its fields isn't checked: [issue 276](https://github.com/sachiachar/loopstrata/issues/276).
- **The backend gets the caller's token as it came,** for the tool gateway's audience. So a backend could call the gateway as that user and agent. The driver takes only a Service in the Org's own namespace as a backend, until a token for the backend's own audience exists. That needs a decision: [still open](../../../docs/CONTROLLER.md#still-open).
- **An `ExternalName` Service isn't refused.** The driver can't read Services, and the gateway follows the alias. Reading the Service, or naming it in the backend as a reference, needs a decision.
- **A copy that stays behind isn't replaced,** though [issue 55](https://github.com/sachiachar/loopstrata/issues/55) agreed it. It needs rights on the gateway's pods, which need a decision. Until then, use a Hold, as [issue 33](https://github.com/sachiachar/loopstrata/issues/33) says.
- **The last configuration without any Org leaves a route and its policy behind.** Each copy answers with the hash at `/.loopstrata/<part>` then, so Live never has to guess. Their owner mark is `none`, since they're no Org's. When a provider goes, or gets another `namespace`, nothing removes them. They give nobody a right.
- **A model's key is found by its backend's name.** The controller can't list Secrets. If somebody else deletes the backend first, the key stays.
- Left out, with `NotSupported`: an Org whose AccessPolicy needs a feature that the driver lacks, such as approvals, or limits without `counter`; Tools with another backend than `mcp` or `openapi`; a Tool that acts as the agent and has no key; [a key](#a-key-for-a-tools-backend) for an `openapi` backend, or for a Tool that acts as the user; a Model in another format than `openai-chat` or `anthropic-messages`; a path in a model service's address.
- Left out, with `NotSupported`: a Tool whose words don't fit. An Org's Tools have 16 guardrails together, each with at most 16,384 characters. The first Tools by name are served.
- Left out, with `NotSupported`, when too many agents may use it: a Model or a Tool of an Org. The rule for all agents of an Org's Tools is split instead. agentgateway 1.8.1 takes at most 16,384 characters in one rule, and the rule names each agent. With clients of 30 characters, that's about 475 agents. For a Model, only that Org's route goes, and `Left` says `Model <org>/<model>`.
- Left out, with `CannotSignIn`: a model service that takes OAuth.
- Left out, with `HostNotAllowed`: a model service whose Secret doesn't name the gateway's host or the service's own; a model service that takes a key over http outside the cluster; a Tool's backend that isn't a Service in the Org's own namespace, if it has no key; a Tool whose Secret doesn't name the gateway's host or the backend's; a Tool with a key whose backend is outside the cluster and has no https.
- Left out, with `CredentialMissing`: a Tool without a Secret [for its Org](../../../docs/CONTROLLER.md#who-puts-a-key-where), or whose Secret lacks the key.
- Tried once outside the cluster: Anthropic's API, over TLS, in its own format ([the results](../../../tests/agentgateway/README.md#results)). Not tried: TLS to a backend inside the cluster, streaming, a gateway with more than two copies, and the time a deploy takes under load, or with many Orgs and the real agentgateway.
- The API server may add defaults to an object. Deploy then writes it again at each deploy. Not seen on 18 Dec: a second deploy changed none of 19 objects.
- **What the small gateways still lack** ([decision 0014](../../../docs/decisions/0014-openapi-tools.md) has the reasons for the design):
  - Their NetworkPolicy lets them reach the Org's whole namespace, and not only the API: it can't see which pods are behind a Service.
  - Each has one copy. While its pod moves to another node, the Tool doesn't answer.
  - Each stops within 5 s. So when a new document replaces one, or its pod moves, a tool call that's still open is cut. Read in the code, not tried.
  - `Check` looks for the namespace, and whether the controller may list there. It can't see whether the controller may write, or whether a Secret is there.
  - Not tried: many of them at once, a slow API, a long run, and a real agent.
- The driver doesn't limit which hosts the first gateway reaches. A NetworkPolicy on the gateway's pods must. `Check` doesn't look for one.
- **With the gateways' loop.** The joint run showed the first. The others were read in the code on 19 Dec 2026, and not run:
  - Before [issue 312](https://github.com/sachiachar/loopstrata/issues/312), the loop gave a Model of `anthropic` with no `url` an empty address, and this driver left it out with `NotSupported`. Now the loop asks the model service's driver for the address. On 29 Dec 2026, a real gateway on LKE got it that way: the host `api.anthropic.com` and the path `/v1/messages`.
