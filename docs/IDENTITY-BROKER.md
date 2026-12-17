<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The identity broker

When an agent calls a model or a tool, the call must carry a token for the right user. The **identity broker** adds it. It's a service of ours in the cluster, with several replicas, outside every sandbox. So an agent never holds a token.

**Status: design.** It's part of version 1. Nothing is built or was run. What's said of Substrate was read in its docs and code on 16 Dec 2026: 1.0.1 unless it says 1.1.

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
    P->>P: seals token, sandbox's name, trace's id and expiry into an id, and signs it
    P->>A: message, with the id and without the token
    A->>E: model call, with the id
    E->>E: is the broker allowed? adds a token that names the sandbox
    E->>B: the call
    B->>B: opens the id. From the proxy? Same sandbox? Still valid? No Hold?
    B->>I: exchange the user's token, as this agent
    I-->>B: token for this gateway, kept until it expires
    B->>G: the call, with that token
    G->>G: rights, limits, masking
    G-->>A: the answer, as a stream
```

1. **The proxy seals.** It encrypts the user's token, the sandbox's name, the trace's id and an expiry time with the broker's *public* key. It signs the result with a key of its own. This is the value of `Loopstrata-Request` ([its format](AGENT-PROXY.md#the-requests-id)). The proxy can make ids, but can't open one. Nobody else can make one.
2. **Substrate proves who calls.** Its egress gateway replaces the header `Authorization` with a short-lived token that it gets for the calling sandbox ([`actorJwt`](https://github.com/agent-substrate/substrate/blob/v1.0.1/docs/guides/egress-credential-injection.md#actor-jwts)). The agent can't write that token, and can't
   ask for another sandbox's.
3. **The broker checks four things:** the proof is valid, the proxy signed the id, the id was made for that sandbox and hasn't expired, and no [Hold](API.md#hold) stops the agent. Then it exchanges the user's token, with [the request that the identity driver gives](DRIVERS.md#token-requests).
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
- **Only Substrate's egress gateway may connect to it,** by network policy.
- **It has a namespace of its own,** `loopstrata-broker`. The agents' credentials are there, one Secret for each, and the controller makes them. No person may read them.
- **In Kubernetes it may read only** that namespace, and Holds. It writes nothing there.
- **It asks for tokens for the Org's gateways only,** at the addresses that the controller gives it.
- **If it hasn't seen the newest Holds for 30 seconds, it refuses every call,** as the proxy does.
- **It sends each call to [the audit service](ARCHITECTURE.md#the-audit-record),** if the Org has an `audit`, before it makes the call. If that fails, it refuses the call. What a tool is asked goes with it only with `record: conversations`.
- **It logs refusals** to [the decision log](DRIVERS.md#the-decision-log): which sandbox, and why. Its logs never hold content, a token or an id.
- **Its private key has a successor.** An id names the key it was sealed with, so a new key can start before the old one stops ([the steps](AGENT-PROXY.md#the-requests-id)). The same holds for the proxy's public key, which is set when the broker is installed. Without one, it refuses every id. The broker refuses an id whose key was removed.

## What it costs

- **It's shared.** If no replica answers, every agent's calls fail. So it has at least two, on different nodes.
- **It adds one step to each call,** inside the cluster. How long that takes isn't measured. It isn't the first shared part: all calls pass Substrate's egress gateway already.
- **An id stays valid for a while after its request has ended:** until its expiry, which is [the longest request](CONTROLLER.md#settings) after its start, 5 minutes at most. For a run it's `task.timeout`.
- **An agent must send `Authorization: Bearer none`.** Substrate replaces that header only if it's there. Without it there's no proof, and the call is refused. Most model libraries want a key, so they send it anyway.

## Two limits of Substrate 1.0.1

| It | So |
|---|---|
| Trusts only public certificate authorities when it connects with `https` | The broker needs a certificate from one, for a name that leads to it inside the cluster. Prompts travel there, so plain `http` isn't an option. 1.1 can trust a private authority |
| Can send the old uid for a while, after a sandbox is made again under the same name | The broker compares the sandbox's name, and not its uid |

## Test first

These come before [step 4](CONTROLLER.md#the-order-to-build-it-in), on a real cluster, with [a test broker](../tests/broker/README.md) that only forwards. It's written, and has been tested on one computer only, against a stand-in for Substrate. **None of the four has run on a cluster yet.**

| Test | Passes if | If it fails |
|---|---|---|
| **The proof.** Two sandboxes call. One sends the other's name, a made-up token, or no header | The broker gets the true name each time, or no proof | Use the client certificate that Substrate's tunnel has for each sandbox. That needs a change in Substrate |
| **Streams.** A model's answer and a tool call over MCP, through both gateways, with 4 minutes of silence in between | Nothing is held back or cut off | Set the egress gateway's time limits, or send something to keep the stream open |
| **Load.** 2,000 open streams on two replicas, then one is stopped | Half of the calls gain less than 10 ms. New calls go on at the other replica | More replicas, or a broker for each Org |
| **Encryption.** A public certificate, on an address inside the cluster | The egress gateway accepts it | Wait for Substrate 1.1 |

2,000 is two calls for each of [the 1,000 sandboxes](CONTROLLER.md#how-much-its-designed-for) that we design for. It and the 10 ms are proposals, and not measurements.

### What the test broker showed already

On one computer, with 2,000 open streams, half of the calls gained about 0.3 ms. No call failed when one of two replicas was stopped, and the other lost no stream. That says something about the program, and nothing about Substrate.

**One fault would have been hard to find later.** At first, about one answer in several thousand was cut off as it began. Go's HTTP/1 server closes a request's body when the answer starts, while the broker may still be reading its end to forward it. The cure is
`EnableFullDuplex` on each request. The real broker needs it too, and so does any other proxy of ours in Go. [A test](../tests/broker/broker_test.go) finds the fault in seconds.

## Not designed yet

- **A broker for one Org only,** for a customer who wants more distance.
- **A knowledge base that calls the model gateway.** It isn't in a sandbox, so it has no proof from Substrate ([what it needs](CONTROLLER.md#a-knowledge-base-and-the-model-gateway)).
