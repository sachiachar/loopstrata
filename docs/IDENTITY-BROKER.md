<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The identity broker

When an agent calls a model or a tool, the call must carry a token for the right user. The **identity broker** adds it. It's a service of ours in the cluster, with several replicas, outside every sandbox. So an agent never holds a token.

**Status: built, and run on a cluster with the real products and a test agent.** [src/broker/](../src/broker/README.md) has the program, for calls to models and to tools. Its own tests use a real API server, and stand-ins for Substrate, the identity provider and the gateway. On 27 Dec 2026 it [ran with the real ones](../tests/two-customers/README.md#results), and with `agent-proxy` and the controller, which writes [its routes](#what-the-controller-gives-it). It has no audit record, so it refuses the calls of an Org with an `audit`. Before that, a small [test broker](#test-first) passed three of four tests on a cluster. What's said of Substrate was read in its docs and code on 16 Dec 2026, and again on 27 Dec for 1.1.0.

```mermaid
flowchart LR
    proxy["agent-proxy<br/>seals the token"] -- "sealed id" --> agent
    subgraph sandbox["sandbox"]
        agent["agent"]
    end
    agent -- "call, with sealed id" --> egress["Substrate's egress gateway<br/>adds proof of the sandbox"]
    egress --> broker["identity broker<br/>opens the id"]
    broker -- "user's new token" --> gw["model and<br/>tool gateways"]
```

## A call, step by step

```mermaid
sequenceDiagram
    participant U as user
    participant P as agent-proxy
    participant A as agent (sandbox)
    participant E as Substrate's egress gateway
    participant B as broker
    participant I as identity provider
    participant G as gateway
    U->>P: message, with the user's token
    P->>P: seals token, sandbox, agent, trace's id and expiry into an id, and signs it
    P->>A: message, with the id and without the token
    A->>E: model call, with the id
    E->>E: is the broker allowed? adds a token that names the sandbox
    E->>B: the call
    B->>B: opens the id. From the proxy? Same sandbox and agent? Still valid? No Hold?
    B->>I: exchange the user's token, as this agent
    I-->>B: token for this gateway, kept until it expires
    B->>G: the call, with that token
    G->>G: rights, limits, masking
    G-->>A: the answer, as a stream
```

1. **The proxy seals.** It encrypts the user's token, the sandbox's name, the Org's and the Agent's uid, the trace's id and an expiry time with the broker's *public* key. It signs the result with a key of its own. This is the value of `Loopstrata-Request` ([its format](AGENT-PROXY.md#the-requests-id)). The proxy can make ids, but can't open one. Nobody else can make one.
2. **Substrate proves who calls.** Its egress gateway replaces the header `Authorization` with a short-lived token that it gets for the calling sandbox ([`actorJwt`](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/guides/egress-credential-injection.md#actor-jwts)). The agent can't write that token, and can't
   ask for another sandbox's.
3. **The broker checks four things:** the proof is valid, the proxy signed the id, the id was made for that sandbox and its agent and [is valid now](AGENT-PROXY.md#the-requests-id), and no [Hold](API.md#hold) stops the agent. Then it exchanges the user's token, with [the request that the identity driver gives](DRIVERS.md#token-requests).
   **One exception:** an id with [`eval: candidate`](AGENT-PROXY.md#the-requests-id) passes a Hold on the Agent, and not one on the Org. Without it, no new revision could pass its Evals [during a Hold](API.md#hold). Only the proxy can sign such an id, and it's good for the candidate's sandbox only.
4. **The gateways check the call.** The broker decides no rights, so it isn't a second policy to keep in step.

**The broker keeps no list of requests.** All that it needs is in the id, so any replica can serve any call, and a restart loses nothing.

## As whom a call is made

| The call has | The broker calls the gateway as |
|---|---|
| An id made for a user's request | That user, through this agent |
| An id made for a run that nobody asked for. Version 1 has none, and refuses an id without a user's token | The agent itself |
| No id, from the sandbox that runs an Eval's framework | `eval-runner`. METIS can't add a header, and no user is behind its calls to models |
| No id, from any other sandbox | Nobody: it's refused |
| No proof of the sandbox, or a wrong one | Nobody: it's refused |

**One mistake stays possible.** If a `service` passes on the id of another request that it's serving, one user's call is made as the other. The broker can't see this. [The guide](AGENT-GUIDE.md#before-you-release) asks for a test.

## What this gives

- **No user's token enters a sandbox,** its snapshot or its logs. A sealed id is of no use from another sandbox, or after it has expired.
- **No agent can use its own credential.** Only the broker has it. A sandbox can't reach the identity provider or the gateways at all.
- **A Hold stops the next call at once,** also in a request that's under way. Only the Evals of [a new revision](#a-call-step-by-step) go on.
- **An agent's image needs nothing of ours,** and a new version of the broker doesn't touch the sandboxes.

## How it's guarded

It can ask for a token as any agent, so it's as sensitive as a key store. **If somebody breaks into it, they can act as every agent, and as every user with a request under way.** These rules keep that small and unlikely:

- **It's a program of its own,** and not a part of `agent-proxy`. The proxy faces people. If somebody breaks into the proxy, they get the tokens that pass, but no agent's credential.
- **(Not built.) Only Substrate's egress gateway may connect to it,** by network policy. The broker has no deployment yet, and the policy comes with it.
- **It has a namespace of its own,** `loopstrata-broker`. The agents' credentials are there, one Secret for each, and the controller makes them. No person may read them.
- **In Kubernetes it may read only** that namespace, and Holds. It writes nothing there.
- **It asks for tokens for the Org's gateways only,** at the addresses that the controller gives it.
- **If it hasn't seen the newest Holds for 30 seconds, it refuses every call,** as the proxy does.
- **(Not built.) It sends each call to [the audit service](ARCHITECTURE.md#the-audit-record),** if the Org has an `audit`, before it makes the call. If that fails, it refuses the call. The record has the id's `jti`, `issued` and `policy`. What a tool is asked goes with it only with `record: conversations`.
- **It logs refusals** to [the decision log](DRIVERS.md#the-decision-log): which sandbox, and why. Its logs never hold content, a token or an id.
- **Its private key has a successor.** An id names the key it was sealed with, so a new key can start before the old one stops ([the steps](AGENT-PROXY.md#the-requests-id)). The same holds for the proxy's public key, which is set when the broker is installed. Without one, it refuses every id. The broker refuses an id whose key was removed.

## What the controller gives it

A ConfigMap `routes-<org>` for each Org, in the broker's namespace, and a Secret for each agent. [The controller writes both](CONTROLLER.md#what-the-controller-does-for-the-identity-broker). The broker read them [on a real cluster](../tests/two-customers/README.md#results) on 27 Dec 2026. [Decision 0021](decisions/0021-one-address-for-models-and-for-tools.md) says why the addresses come this way. [Its Go types](../src/controller/routes/routes.go) are the format, for the controller and the broker. This is the value of its key `record`. The addresses are made up:

```json
{
  "format": 1,
  "org": "acme", "orgUid": "3f9c21ab-…", "space": "acme-3f9c21ab",
  "issuer": "https://login.example.net/realms/acme", "user": "claims.sub",
  "models": {
    "audience": "agw-models",
    "requests": { "address": "…", "user": { "form": {}, "tokenIn": "subject_token" }, "agent": { "form": {} } },
    "models": { "default": { "call": "chat/completions", "url": "https://gateway.example.net/models/acme/default/v1/chat/completions" } }
  },
  "tools": { "audience": "agw-tools", "requests": {}, "url": "https://gateway.example.net/tools/acme" },
  "agents": { "my-agent": { "uid": "5d20fe91-…", "audience": "agent-acme--my-agent-5d20fe91" } }
}
```

| Field | Is for |
|---|---|
| `space` | The Org's atespace. Substrate's proof names it, and nothing else says which Org calls. If two Orgs have the same, neither is served |
| `issuer`, `user` | The checks of the user's token, before and after the exchange. `user` is an expression, as in [`signin-<org>`](AGENT-PROXY.md#what-the-controller-gives-it) |
| `requests` | [The token requests](DRIVERS.md#token-requests) of the identity driver, for that gateway |
| `models` | Where each Model of the Org is served, and the path below `MODEL_URL` that an agent calls. The gateway's driver says both ([`Addresses`](../src/controller/drivers/gateway.go)). So the broker knows no product |
| `tools` | The one MCP address of all the Org's Tools. The gateway's driver says it. The gateway shows an agent only [what it may use](../.claude/skills/driver-agentgateway/SKILL.md#one-address-for-an-orgs-tools) |
| `audit` | `true` if the Org has an `audit`. The broker then answers `NotRecorded`, until there's an audit service |

- **An address must be `https`,** or `http` to a Service in the cluster. If one part of a record is wrong, the whole record is refused.
- **An agent's Secret** is `<org>--<agent>`. It has the keys `id` and `secret`, the label `loopstrata.org/owner` with the Agent's uid, and the annotation `loopstrata.org/hosts` with the identity provider's host. The broker sends the credential to no other host.

## The order of the checks

An agent calls `MODEL_URL`, which is `https://<broker>/model`, or `MCP_URL`, which is `https://<broker>/mcp`. The broker takes these steps, and stops at the first that fails:

1. **The form.** The path, the method, the headers, and one value for `Authorization` and for `Loopstrata-Request`.
2. **The proof.** Substrate's token says which sandbox calls.
3. **The agent.** The atespace in the proof gives the Org. The sandbox's name gives the agent: it's the part before `--`.
4. **The id.** First its signature, then what's in it. Its sandbox, Org and agent must be those of the proof. Then the user's token in it: the issuer, the agent's audience, and its end. An id counts for no longer than [the longest request](CONTROLLER.md#settings).
5. **A Hold,** and the audit.
6. **The limits.**
7. **The body.** For a model, the broker reads the field `model`, and takes the address of that Model. For a tool, it reads the field `method`.
8. **The token.** The broker exchanges the user's token, or takes one that it kept.
9. **A last look** at the Hold and the agent, since the exchange takes a while. Then it sends the call.

**The broker makes a new request to the gateway.** The agent's path never gets there. A Model's name must be in the Org's routes. If no agent of the Org has the Model, the broker answers `NotGranted` itself. For all others, the gateway decides.

### The exchange

- **A token is kept for a short while,** in memory: for the same Org, Agent, user's token and gateway. It ends with the first of these: the id, the user's token, the new token, and 5 minutes.
- **One exchange at a time** for the same token. Others wait for it. If the gateway refuses a call, the broker asks for no other token.
- **A Hold removes the agent's tokens.** A token that's on its way then isn't kept.
- **The new token is checked:** the issuer, the gateway's audience, the end, and the same user. If one is wrong, the call isn't made. An answer with a refresh token is refused too: that token would outlive the request.

### Headers

| | Which |
|---|---|
| **To the gateway, from the agent** | `Content-Type`, `Accept`, `Mcp-Session-Id`, `Mcp-Protocol-Version`, `Mcp-Method`, `Mcp-Name`, `Last-Event-ID` |
| **To the gateway, from the broker** | `Authorization` with the new token, and `traceparent`. `Loopstrata-Tool-Call: true` if the call uses a tool, so that the gateway gives it more time than a list. agentgateway's driver [does](../.claude/skills/driver-agentgateway/SKILL.md#one-address-for-an-orgs-tools) |
| **To the agent** | `Content-Type`, `Mcp-Session-Id` and `Retry-After` from the gateway, and `Cache-Control: no-store`. The broker's own `LimitReached` has a `Retry-After` too |
| **Refused** | Two values for a header above. `Upgrade`. Another header that begins with `Loopstrata-`. A `traceparent` of another trace than the id's |

All other headers are ignored, and reach nobody. Substrate's egress gateway is an Envoy, and adds some of its own, such as `X-Forwarded-Proto`. So the broker can't refuse a call for those.

### What it answers when it refuses

The body is `{"error": "<name>"}`, and has nothing else. The logs have the reason.

| Name | Status | Means |
|---|---|---|
| `NotSignedIn` | 403 | The proof, the id or the user's token isn't good. The agent doesn't learn which check failed |
| `Held` | 403 | A Hold stops the agent |
| `NotGranted` | 403 | No agent of the Org has this Model |
| `LimitReached` | 429 | One of [the limits](#limits). Try again later |
| `NotReady` | 503 | The broker's view is old, the Org has no such gateway, or the identity provider gave no good token |
| `NotRecorded` | 503 | The call can't be recorded |
| `NoAnswer` | 502 | The gateway didn't answer, or it sent the call elsewhere |
| `BadRequest`, `TooLarge`, `NotFound`, `MethodNotAllowed` | 400, 413, 404, 405 | The call isn't as it must be |

The gateway's own refusals arrive with the gateway's status and body. If an answer breaks off, the broker cuts the connection. So the agent sees an error, and not the end.

## Limits

Each limit counts in one replica. **The numbers are guesses,** and nobody has measured them with real agents.

| What | Default | Why |
|---|---|---|
| Calls under way, for each sandbox | 50 | One agent can't take all places |
| Calls under way in a replica | 2,000 | [The load that we design for](#test-first). With several Orgs, each gets half at most |
| Exchanges in a minute, for each Org | 600 | They cost the identity provider work |
| A body | 4 MiB | The broker must read it before it sends the call. It keeps the body until the answer ends |
| All bodies together | 512 MiB | The memory of the pod. With several Orgs, each gets half at most. A call that doesn't say its length counts as the largest body |
| An id, `Authorization`, all headers | 12 KiB, 8 KiB, 32 KiB | An id has 11.5 KiB at most |
| The time to receive a call | 30 s | A slow sender takes a place |
| The time to connect | 2 s, and 2 s more for TLS | A gateway that died doesn't answer |
| The time for an exchange | 10 s. The answer has 64 KiB at most | The same for an identity provider |
| A call | Until its id expires | Nothing of a request goes on after it |

**There's no other limit for a silent gateway.** A tool can work for minutes [without a word](https://github.com/sachiachar/loopstrata/issues/243). So a call to a gateway that died in the middle takes its place until the id expires, 5 minutes at most.

## Metrics

`/metrics` is on port 9090, beside `/healthz` and `/readyz`. It has the text format of Prometheus, and needs no token. A NetworkPolicy lets in only the node, and namespaces with the label `loopstrata.org/collects-metrics: "true"`. Each name begins with `loopstrata_broker_`:

| Metric | Name | Alert when |
|---|---|---|
| Calls, by Org, agent, gateway, answer and kind of status | `calls_total` | `NotReady` or `NoAnswer` rises |
| Refused calls, by Org, answer and reason. The agent never learns the reason | `refusals_total` | Those without a proof rise |
| Calls under way by Org, and the most that a replica takes | `calls_under_way`, `calls_under_way_limit` | It's near [the limit](#limits). With several Orgs, half of it is one Org's limit |
| How long calls take | `call_duration_seconds` | — |
| Time that the broker adds before it calls the gateway. It includes the time in which the agent sends the body | `added_seconds` | — |
| Exchanges by Org and answer, and how long they take | `exchanges_total`, `exchange_duration_seconds` | `NotReady` rises, or an Org is near its limit |
| The age of the view | `view_age_seconds` | It's more than 20 s for 1 minute |
| Whether it has the keys of Substrate's issuer | `proof_keys_ready` | It's 0 for 1 minute |

- **No metric holds** a user, a token, a trace's id, a sandbox's name or anything of a call's content.
- **An Org and an agent are named only after a good proof.** Otherwise anybody could make metrics without end.
- An answer that the gateway gave counts as `Passed`, also if it's an error. `BrokeOff` is one that began and didn't end well.
- **The alerts are proposals.** Nothing collects the metrics yet: [the hosted platform](https://github.com/sachiachar/loopstrata-platform/issues/21) has to add that.
- The time that the audit service takes isn't there, since that service isn't built.

## Its view of the cluster

It's [the proxy's](AGENT-PROXY.md#its-view-of-the-cluster), with the same code: a watch, and lists every 10 seconds. After 30 seconds without a complete round of lists, the broker refuses every call. It sees Holds, `routes-<org>` and the agents' Secrets.

### Rights

Its service account is `identity-broker`, in its own namespace. It writes nothing. [policies/identity-broker-rights.yaml](../policies/identity-broker-rights.yaml) has its rights, and the tests run with them.

## Replacing it

After `SIGTERM`, `/readyz` fails, and the broker goes on for 15 seconds. Then it takes no new connection. It ends when its last call has ended: after the longest request and 10 seconds, at most. So its pod needs a grace period of 330 seconds. That wasn't tried in a cluster.

## What it trusts

| It trusts | So | What limits it |
|---|---|---|
| Substrate's egress gateway | It sees each id and prompt. It could use an id again until that expires | The id ends after 5 minutes at most. The design accepts this, as for Substrate's router |
| Its own node | The node's memory has the broker's key and every agent's credential | Whoever is root there is close to a cluster admin. [Issue 152](https://github.com/sachiachar/loopstrata/issues/152) |
| `agent-proxy` | Whoever breaks into it can seal each token that passes, for as long as that token lives | No agent's credential is there |
| The identity provider | Its administrator can act as anybody in each Org that uses it | A provider for each Org, with `use` |
| Whoever controls the DNS zone of its public name | They could get a certificate for that name | [A private authority](#three-limits-of-substrate), which has a risk of its own |

## What it costs

- **It's shared.** If no replica answers, every agent's calls fail. So it has at least two, on different nodes.
- **It adds one step to each call,** inside the cluster. With the test broker, [half of the calls gained 0.6 to 0.8 ms](#test-first). That one exchanges no tokens and keeps no record, so the real one takes longer. How long wasn't measured. It isn't the first shared part: all calls pass Substrate's egress gateway already.
- **An id stays valid for a while after its request has ended:** until its expiry, which is [the longest request](CONTROLLER.md#settings) after its start, 5 minutes at most. For a run it's `task.timeout`.
- **An agent must send `Authorization: Bearer none`.** Substrate replaces that header only if it's there. Without it there's no proof, and the call is refused. Most model libraries want a key, so they send it anyway.

## Three limits of Substrate

| It | So |
|---|---|
| Trusts only public certificate authorities, unless told otherwise, when it connects with `https` | The broker needs a certificate from one, for a name that leads to it inside the cluster. Prompts travel there, so plain `http` isn't an option. Since 1.1.0 a setting can name private authorities instead, `--egress-upstream-ca-bundle-configmap`. But it holds for every host and every Org: whoever has the key of such an authority could pass as any host. So a public certificate stays our choice |
| Can send the old uid for a while, after a sandbox is made again under the same name | The broker compares the sandbox's name, and not its uid |
| Lets a sandbox look up only the names in its egress policy | A rule for an address inside the cluster needs the long name too, such as `broker.loopstrata-broker.svc.cluster.local`. With both names it worked on a cluster. With one, it wasn't tried |

## Test first

These come before [step 4](CONTROLLER.md#the-order-to-build-it-in), on a real cluster, with [a test broker](../tests/broker/README.md) that only forwards. [Scripts](../tests/cluster/README.md) make a throwaway cluster for it. **Three of the four passed on 17 Dec 2026,** on LKE with Substrate 1.0.1, and again on 27 Dec 2026 with 1.1.0. The numbers here are from the first day, and [the new ones](../tests/cluster/README.md#results) are close to them. **The encryption hasn't run:** it needs a public host name and a certificate.

| Test | Passes if | If it fails | Result |
|---|---|---|---|
| **The proof.** Two sandboxes call. One sends the other's name, a made-up token, or no header | The broker gets the true name each time, or no proof | Use the client certificate that Substrate's tunnel has for each sandbox. That needs a change in Substrate | **Passed,** 19 of 19 checks from two sandboxes |
| **Streams.** A model's answer and a tool call over MCP, through both gateways, with 4 minutes of silence in between | Nothing is held back or cut off | Set the egress gateway's time limits, or send something to keep the stream open | **Passed with the test's own upstream,** for both. The real gateways weren't tried |
| **Load.** 2,000 open streams on two replicas, then one is stopped | Half of the calls gain less than 10 ms. New calls go on at the other replica | More replicas, or a broker for each Org | **Passed, twice.** Half of the calls gained 0.6 to 0.8 ms. After the replica stopped, 1 of about 4,200 new calls failed. [What its streams did](#when-a-replica-ends) |
| **Encryption.** A public certificate, on an address inside the cluster | The egress gateway accepts it | Name a private authority at the gateway, with [its risk](#three-limits-of-substrate) | Not run |

2,000 is two calls for each of [the 1,000 sandboxes](CONTROLLER.md#how-much-its-designed-for) that we design for. It and the 10 ms are proposals, and not measurements.

### When a replica ends

We stopped one of two replicas while two sandboxes had 1,000 streams each:

| The replica | Its open streams | New calls |
|---|---|---|
| **Dies suddenly** (its pod is deleted without a grace period) | **They hang.** All 982 had neither an end nor an error for more than 3 minutes. Then the test closed them | They go on at the other replica. 1 of 2,107 failed |
| **Ends in order** (its pod is deleted as usual) | They fail at once, with an error. The test broker doesn't wait for its calls | They go on. None of 2,123 failed |

The other replica lost no stream. We expect the same when a node, the egress gateway or a gateway dies suddenly, but didn't try it. **So an agent can't rely on an error.** It needs [time limits of its own](AGENT-GUIDE.md#time-limits). [The broker has some too](#limits), for a gateway or an identity provider that dies.

### What the test broker showed already

On one computer, with 2,000 open streams, half of the calls gained about 0.3 ms. No call failed when one of two replicas was stopped, and the other lost no stream. That says something about the program, and nothing about Substrate. [The cluster](#test-first) showed the rest.

**One fault would have been hard to find later.** At first, about one answer in several thousand was cut off as it began. Go's HTTP/1 server closes a request's body when the answer starts, while the broker may still be reading its end to forward it. The cure is
`EnableFullDuplex` on each request. The real broker reads the whole body before it sends anything, so it doesn't have this fault. Any other proxy of ours in Go that forwards a body as it comes needs the cure. [A test](../tests/broker/broker_test.go) finds the fault in seconds.

## Not designed yet

- **A call for the agent itself,** and one of an Eval's framework. [Version 1](#as-whom-a-call-is-made) refuses an id without a user's token.
- **A Tool with `route: direct`.** The routes have none.
- **A broker for one Org only,** for a customer who wants more distance.
- **A knowledge base that calls the model gateway.** It isn't in a sandbox, so it has no proof from Substrate ([what it needs](CONTROLLER.md#a-knowledge-base-and-the-model-gateway)).
