<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# How Loopstrata works with Substrate

The controller decides what should run, where requests go and who may act; Substrate runs it.
The platform around them (identity, the knowledge base, the gateways, tracing) is configured by the
controller from the same resources, so a new agent or customer needs no change anywhere else.

## The picture

Two things happen: the controller sets everything up from git, and users' requests run through what it
set up.

### Setting up

```mermaid
flowchart LR
    git[("git<br/>the resources")] --> argo["Argo CD"] --> ctl["controller"]

    ctl -- "clients, roles" --> idp["identity provider<br/>(Casdoor)"]
    ctl -- "models, limits" --> aigw["model gateway"]
    ctl -- "tools, rights" --> mcpgw["tool gateway"]
    ctl -- "documents" --> kb["knowledge base<br/>(RAGFlow)"]
    ctl -- "projects" --> traces["trace store<br/>(Langfuse)"]
    ctl -- "templates, sandboxes,<br/>egress policies" --> api["Substrate's API<br/>(ateapi)"]
    ctl -- "runs of Loops" --> state[("state<br/>(PostgreSQL)")]
    ctl -- "runs, and deletion" --> history[("history<br/>(a bucket)")]
    ctl -- "expiry, and deletion" --> memory[("memories<br/>(a bucket)")]
```

Substrate keeps the sandboxes' snapshots in Object Storage. `agent-proxy` also writes to three of these: it
starts sessions and runs through `ateapi`, records their turns in `history`, and people's decisions in `state`.

### Answering a request

```mermaid
flowchart TB
    user(["Signed-in user, through any A2A client"])
    proxy["agent-proxy<br/>checks the token, picks or starts the sandbox"]
    router["Substrate's router"]

    subgraph sandbox["Sandbox (gVisor)"]
        shim["identity shim<br/>exchanges the token"]
        agent["agent<br/>any framework"]
    end

    egress["Substrate's egress gateway<br/>allow-list, adds credentials"]

    idp["identity provider"]
    aigw["model gateway"]
    mcpgw["tool gateway"]
    traces["trace store"]

    models["model providers"]
    tools["business APIs,<br/>MCP servers"]
    kb["knowledge base"]
    memory["memory service"]
    memories[("memories<br/>(a bucket)")]
    code["code sandbox"]

    user --> proxy --> router --> shim
    shim <--> agent
    shim --> egress
    egress --> idp
    egress --> aigw
    egress --> mcpgw
    egress --> traces
    aigw --> models
    mcpgw --> tools
    mcpgw --> kb
    mcpgw --> memory --> memories
    mcpgw --> code
```

The products in brackets under *Setting up* are the ones the design is written against. Each is reached through a driver, so
another can take its place ([DRIVERS.md](DRIVERS.md)); "AI Gateway" and "MCP Gateway" below are the providers
in `use.models` and `use.tools`.

**The memory service** answers the calls to a [Memory](API.md#memory)'s Tool. The tool gateway has checked the user's role and the agent's grant, and
passes on who's asking, as for any Tool that acts as the user. The service checks the token again, takes the Org and the user from it, and adds which
agent and conversation wrote a memory. It's the only thing besides the controller that holds the store's key, so no store needs to tell users
apart itself. It accepts connections from the gateway only.

## Who does what

| Concern | Loopstrata | Substrate | Platform |
|---|---|---|---|
| What an agent is | The Agent: archetype, image, settings | — | — |
| Customers, their tools and knowledge | Org, Tool, Knowledge: kept in the identity provider, the knowledge base and the gateways | — | Casdoor, RAGFlow |
| Gateway configuration | Rendered from Models, Tools and AccessPolicies; deployed | — | The gateways enforce it |
| Business processes | The Loop: when a run starts, which stage is next, whether the goal is met, when to ask a person | Runs each stage's sandbox | The gateways check each call, and its approval |
| Sandboxes | Which to create and when | Isolation (gVisor), limits, scheduling on workers | — |
| State across idle time | When to suspend (`idle:`) | Suspend, resume, snapshots in Object Storage | — |
| State after a crash | Recording each turn; bringing the sandbox back, or starting the run again | Saying that it crashed; its last snapshot | The bucket in `use.history` |
| Memory across conversations | The Memory; the memory service, which reaches only the asking user's | — | The gateway checks the rights; the bucket in `use.memory` |
| Getting a request to an agent | Which actor (`agent-proxy`) | Routing by `ate-target-actor`; waking a suspended actor | — |
| Where an agent may connect | The platform's own addresses, and the egress profiles named | Enforcing it; injecting the agent's own client credential | — |
| Acting as the user | The identity shim, with the token requests the identity driver gives it | — | Casdoor issues the tokens |
| Model and tool access | — | — | AI Gateway, Firewall for AI, MCP Gateway, tool rights |
| Whose data it is | — | — | The business API |
| Who may deploy | Review in git (CODEOWNERS on AccessPolicy and EgressProfile); Argo CD applies | `ateapi` admits only the controller, `agent-proxy` and, if there is one, the code service | — |
| Testing agents | Which Evals run when, the verdict, and whether a release goes ahead | Runs METIS in a sandbox | The trace store holds what METIS grades: Langfuse, the only one it reads |
| Traces | The shim adds `traceparent` | Adding the store's key, outside the sandbox | Any store that takes OpenTelemetry |

## How each archetype maps to Substrate

| Archetype | Template | Actors | Suspended | Reached |
|---|---|---|---|---|
| `service` | One per agent version: image, limits, `AGENT_SETTINGS` | `<agent>--v<revision>`, as many as `replicas`; one more while a new version is gated | Never | `agent-proxy` shares requests among the oldest ready version's |
| `session` | Same, plus a warm snapshot tag | `<agent>--s-<hash of user and session>`, created from the tag on the first message | After `idle:` | `agent-proxy` by session id; the router wakes it |
| `task` | Same | `<agent>--t-<run id>`, one per run | When done, or while it waits for an approval; deleted after `retain` | `agent-proxy` starts it for a person, the controller for a Loop's stage or on `schedule.cron`, `agent-proxy`'s `/trigger` for a webhook; they read `/status` and `/result` |

Actors that `agent-proxy` reaches on the agent's port, not 80, go through the router's `CONNECT`
port (8444). Each actor gets an egress policy built from the platform's addresses and the agent's egress profiles (next section).

## From egress profile to egress policy

The controller builds the policy when it creates an actor, and again when a profile changes:

1. **Start** with the platform's own addresses, from the providers its Org uses: the gateways, a code
   sandbox it reaches directly, the identity provider (with the agent's client credential added), the traces' provider and `agent-proxy`.
2. **Collect** the profiles the agent names. Each must be in the Org's `defaultEgress` or granted to the
   agent in the AccessPolicy.
3. **Fill in** `{agent}` with the agent's name, and **check**, and refuse to deploy on any failure:
   - every host is a hostname: no IP addresses, no `localhost`, nothing under `.svc` or
     `.cluster.local` unless the profile is marked `internal: true` by the security owner;
   - no wildcard (`*.example.com`) on a rule that adds a credential, since every matching host
     would receive it;
   - `https` only; plain `http` is allowed only with `internal: true`;
   - every credential's Secret exists in the agents' secrets namespace.
4. **Merge** the rules into one list. The same host in two profiles with different credentials is
   an error.
5. **Translate** each rule into Substrate's `EgressRule`:

   | Profile | Substrate egress policy |
   |---|---|
   | `https: { hosts, ports }` | `https: { hostnames, ports }` (port 443 unless given) |
   | `credential: { header, prefix, secret: <name>/<key> }` | `effects.replace_headers: { header, prefix, credential_uri: ate-secret://k8s.io/default/<secrets namespace>/<name>/<key> }` |
   | `http: { hosts }` (`internal` only) | `http: { hostnames }` |

6. **Apply** it with `CreateActorEgressPolicy` on a new actor, or `UpdateActorEgressPolicy` on
   every running actor of the agent.

Substrate's egress gateway then terminates each HTTPS connection, checks its hostname against the
policy, and adds the credential when the request carries that header. Everything else is
refused. Because it matches names rather than addresses, gateways behind a CDN's shared
addresses can be allowed precisely, which a Kubernetes NetworkPolicy can't do. For the credential
to be read, the Secret's namespace must be granted to the atespace in Substrate's
`k8s-credential-provider-namespace-policy`, limited to Secrets labelled
`loopstrata.org/credential: "true"`.

## Running generated code

```mermaid
sequenceDiagram
    participant A as agent (sandbox)
    participant S as identity shim
    participant M as MCP Gateway
    participant C as code sandbox
    A->>S: code.run(code, input) to 127.0.0.1/mcp
    S->>M: the same call, with the user's token exchanged for the MCP Gateway
    M->>M: user, agent and role granted code.run? (AccessPolicy)
    M->>C: run, as this user and agent, in this session
    C->>C: own sandbox and allow-list
    C-->>M: output
    M-->>S: output
    S-->>A: output
```

With [`route: direct`](API.md#skipping-the-gateway) the shim calls the code sandbox itself:

```mermaid
sequenceDiagram
    participant A as agent (sandbox)
    participant S as identity shim
    participant C as code sandbox
    A->>S: code.run(code, input) to 127.0.0.1/mcp
    S->>C: the same call, with the user's token exchanged for the code sandbox
    C->>C: token valid, and user, agent and role granted code.run? (AccessPolicy)
    C->>C: own sandbox and allow-list, as the Tool says
    C-->>S: output
    S-->>A: output
```

- **The controller gives the code sandbox its part of the AccessPolicy,** and the Tool's settings: hosts, time limit and how long data is kept.
  None of these is taken from the call, which an agent could forge. Nor is whose data it is: that's from the token.
- **The shim learns the route from the controller,** so it lists `code.run` among the gateway's tools.
- **Only agents whose `needs` name the Tool** get the code sandbox's address in their egress policy.
- **Taking a right away** counts as `Published` only once the code sandbox has the new version too.

### On Substrate

With a `substrate` provider in `use.code`, the code sandbox above is the layer's own **code service** and the sandboxes it starts:

- **One sandbox for each Tool, user, agent and conversation,** `code--c-<hash of them>`, in the Org's atespace. The user, the agent and the Org are from the
  token. The conversation's id is from the call, so a wrong one can only reach the same user's other sandboxes with that agent.
  With `keep: none` there's a new one for every call, deleted afterwards.
- **It starts from a warm snapshot** of the code image, is suspended after `idle`, woken by the next call, and deleted after `retain`.
- **It can reach the Tool's `hosts` and nothing else:** not the gateways, the identity provider or `ateapi`. No credential is added for it, and it
  holds no token.
- **A crash loses its files since it was last suspended.** The call fails, saying so, and isn't repeated. The next one starts from the last snapshot.
- **The code service** accepts calls from the tool gateway and, with `route: direct`, from agents' sandboxes. It may create and change only
  actors named `code--c-…`; Substrate's authorization is per atespace, so the service has to keep to that itself.

### On Akamai Functions

The sandbox's own endpoints [don't authenticate callers](https://github.com/spinframework/spin-code-sandbox#deployment-model), and take the hosts and the sandbox's id from the call. So it stays
private, behind a front component of the layer's that checks the caller and fills both in. That's true with either route.

The agent's egress profile never names the code sandbox, and the code never runs in the agent's
sandbox. The data the code works on is what the agent passes in: anything the user may see, since
the agent fetched it with the user's token.

## Releasing a service

```mermaid
sequenceDiagram
    participant D as Agent's team
    participant G as git + Argo CD
    participant C as controller
    participant A as ateapi
    participant E as Evals that block
    D->>G: commit the Agent with a new image
    G->>C: Agent changed
    C->>C: identity, grants, gateways ready?
    C->>A: template and warm snapshot for revision 2, actor my-agent--v2
    C->>A: resume, wait for /readyz
    C->>E: run against my-agent--v2 (named directly)
    alt all pass
        C->>A: delete my-agent--v1, keep its template and snapshot
        Note over C: v2 now takes the traffic (agent-proxy sends to the oldest ready revision)
        C->>E: start the Evals that only report
    else one fails or errors
        C->>A: delete my-agent--v2
        Note over C: v1 never stopped serving, and GatePassed is false, with the failures
    end
```

With `replicas`, the Evals run against one candidate; the others are created once it passes, before
the old ones are deleted.

Releases keep no state outside git, Substrate and the Agent's status. To roll back, revert the commit: a
revision that passed and served returns from its kept snapshot, without its Evals
([API.md](API.md#going-back)). Only Loops and approvals need a database (below).

## Stopping something

`agent-proxy` and the controller both watch [Holds](API.md#hold). The proxy refuses new messages and runs at
once, even if the controller is down; the controller then suspends the sandboxes that are already running.
The gateways aren't involved, so nothing waits for a deploy.

## Running an eval

A `cases` Eval is the demo's `agent/gate.py`: the controller asks each question as its user and checks
the answer in code. (The demo's golden cases also need the agent to report its answer as verified, which
its `/ask` returns and an A2A reply doesn't yet.) A `conversations` Eval is a run of its framework, here METIS, in a sandbox of its own:

```mermaid
sequenceDiagram
    participant C as controller
    participant E as METIS (sandbox, with the shim)
    participant P as agent-proxy
    participant A as agent revision tested
    participant L as Langfuse
    participant G as AI Gateway
    C->>E: start, with the specification and the revision to test
    loop each task and trial
        E->>G: persona model: what does this person say next? (as eval-runner)
        E->>P: message, as the persona's test user
        P->>A: the same, to that revision
        A-->>L: trace of the turn
    end
    E->>L: read the conversations' traces
    E->>G: judge model: does it meet each criterion? (as eval-runner)
    E-->>C: report.json
    C->>C: minPass, mustPass, nothing errored? then the Agent's status
```

- **No model key.** METIS, the first eval driver, wants an OpenAI-compatible address and a fixed key, and the AI Gateway takes
  only identity tokens. The shim closes the gap as it does for framework agents: METIS calls
  `http://127.0.0.1:8090/model` with a placeholder, and the shim adds `eval-runner`'s token.
- **Real users.** METIS's own HTTP runner sends one credential for a whole run. The layer's runner
  signs each persona in as the test user its `metadata.user` names, and speaks A2A. It grows out of the
  demo's METIS runner.
- **Only the layer's code.** A METIS specification names Python classes to load, for the runner and
  each grader. The controller refuses a specification whose runner isn't the layer's or whose graders
  aren't in `metis.library.graders`, so a change to a specification can't run new code.
- **The verdict is the controller's.** METIS's report says it makes no release decisions, and its
  report command succeeds whatever the scores. The controller reads `report.json` and applies
  `minPass` and `mustPass`.
- **A specific revision.** `agent-proxy` lets only `eval-runner` name a revision to talk to, and marks
  the conversation as an eval, so its traces stay out of usage figures.

None of this has run: the demo's specification and runner were checked offline only.

## Running a Loop

```mermaid
sequenceDiagram
    participant C as controller
    participant D as state
    participant M as MCP Gateway
    participant A as ateapi
    participant P as agent-proxy
    participant H as person in escalate.to
    C->>D: new run, once no Loop with its scope is running
    C->>M: measure the targets, as loop-runner
    loop until the targets are met or the budget is spent
        C->>A: stage 1: a run of its agent, acting as itself
        A-->>C: done, with its result
        C->>D: result, and waiting, since the stage has a pause
        H->>P: accept, again or stop, with their own token
        P->>P: role in escalate.to?
        P->>D: decision, by whom and when
        C->>A: stage 2: a run of its agent
        C->>M: measure the targets
    end
    C->>D: done, or ask the people in escalate.to
```

The controller runs the Loop; no model decides what comes next. It writes each step to `state`
before taking it, so after a restart it continues from the last one.

## Approving a call

When a run nobody asked for calls an operation listed in the AccessPolicy's `approvals`:

1. The MCP Gateway refuses the call: an approval is needed.
2. The shim sends the operation and its exact arguments to `agent-proxy`, which records the request
   in `state`. The controller suspends the sandbox while it waits.
3. Someone with a role in `approvals.<operation>.by` sees the operation, arguments and run, and
   approves or refuses through `agent-proxy` with their own token.
4. On approval, the sandbox is woken and `agent-proxy` gives the shim a signed approval, valid for a
   minute, for this agent, operation and hash of the arguments. The shim repeats the call with it.
5. The gateway checks the signature, the expiry, and that the agent and arguments match, then forwards
   the call with the approval's id as an idempotency key. The business API must refuse a repeated key,
   since the gateway keeps no record of approvals already used.

The gateway does the enforcing, so neither an agent nor a Loop can skip it. `state` keeps who decided,
when, and on what. **None of this is built or tested.** Still open: how people are told something is
waiting for them, and how a webhook's caller proves who it is.

## Starting a session

1. A message arrives at `agent-proxy` with the user's token and a session id. The proxy checks the
   token (issuer, audience `agent-<org>--<agent>`, expiry) and that the user's role may use the agent.
2. It computes the actor name from the user and session. If the actor doesn't exist, it creates it
   from the agent's warm snapshot tag, so the agent doesn't start cold (the time isn't measured yet).
3. It records the message in `history`, then forwards it through the router. A suspended actor is woken first. The
   reply is recorded before it's returned.
4. The shim records the user, refuses a token for anyone else, and does the exchanges for the
   agent's calls.
5. The controller suspends the actor after `idle`. Its files are kept for the next message.

## When a sandbox crashes

Substrate marks an actor `CRASHED` when its sandbox dies, its worker is lost or it doesn't wake in time. It won't resume
one: first it must be reverted to its last snapshot, and that's left to whoever runs the actor. Here that's the
controller, which watches for crashed actors, and `agent-proxy` when it finds one before that.

```mermaid
sequenceDiagram
    participant U as user
    participant P as agent-proxy
    participant H as history
    participant S as ateapi
    participant A as session's sandbox
    U->>P: message 12
    P->>H: record message 12
    P->>A: message 12
    Note over A: crashes
    P->>H: record turn 12 as interrupted
    P-->>U: failed: the turn was interrupted, send it again
    P->>S: revert to the last snapshot (after turn 9)
    U->>P: message 13
    P->>H: record message 13
    P->>S: resume
    P->>A: message 13, with turns 10 to 12
    A-->>P: reply
    P->>H: record reply 13
    P-->>U: reply
```

- **Nothing is repeated by itself.** A tool may have acted just before the crash, and a snapshot doesn't undo that. The
  agent is told that turn 12 was interrupted, so it can check before it acts again.
- **The missing turns** travel in the A2A message's `metadata`, under `loopstrata.org/history`. The sandbox says which turn it
  saw last, so it gets only those after it. A runtime image adds them to the framework's own history.
- **Without a snapshot,** because it crashed before it was ever suspended, the sandbox is made anew from the warm snapshot
  and gets the whole conversation.
- **A record is written once.** Creating one that exists fails, so two `agent-proxy` replicas can't both take turn 12.
- **A `task`** isn't reverted. Its sandbox is deleted, and a new attempt starts from the goal if it may
  ([API.md](API.md#when-its-sandbox-crashes)).
- **If `history` can't be reached,** `agent-proxy` refuses messages to `session` agents and new runs, rather than taking what it
  can't record.

**A suspended sandbox must be safe too.** By default Substrate says an actor is suspended once its snapshot is on the node, and
uploads it minutes later; if the node goes first, so does the snapshot. So the layer always suspends synchronously, which
returns only once the snapshot is in Object Storage.

**A worker that's going away** (an upgrade, a drained node) sends `SIGTERM` to the agent and leaves it up to 30 minutes, or far
less on a reclaimed spot node. Substrate doesn't suspend the actor itself. The sandbox tells `agent-proxy`, which lets
a session finish its turn, suspends it, and wakes it elsewhere with the next message. A run is suspended where it is and resumed at
once on another worker. Suspended in time, both keep their memory and lose nothing; otherwise it's a crash like any other.

None of this is built or tested.

## What the agent must provide

| | |
|---|---|
| `GET /healthz` | 200 once the process is up |
| `GET /readyz` | 200 once it can get a token and reach both gateways; Substrate's wake-up probe |
| A2A | `/.well-known/agent-card.json`, `/message:send` (`service`, `session`) |
| `/status`, `/result` | `task`: running, done or failed; the result files |
| `SIGTERM` | Its worker is going away. `service`: finish the requests it has, then exit. `session`, `task`: don't exit, since a process that has can't be suspended; tell `agent-proxy`, and go on ([why](#when-a-sandbox-crashes)) |
| Missed turns | `session`: take those in a message's `loopstrata.org/history`, and say which turn it saw last |
| `AGENT_SETTINGS` | Read its settings from this variable (JSON) |
| `MODEL_URL`, `MCP_URL` | Call these (the shim), never a gateway directly |
| Traces | Sent as OpenTelemetry with its GenAI conventions, to `OTEL_EXPORTER_OTLP_ENDPOINT`. One root span per turn, the conversation as the session, and every MCP call recorded as a tool, knowledge searches included: METIS doesn't read Langfuse's `retriever` observations, so it would judge policy answers without the policy |

The runtime images provide all of this for framework agents.
