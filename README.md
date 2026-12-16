<p align="center"><img src="src/console/static/logo.svg" width="200" alt="Loopstrata's logo: a loop made of four layers"></p>

# Loopstrata

**Run business processes with AI agents, securely, on any platform.**

A Kubernetes API and controller, over [Agent
Substrate](https://github.com/agent-substrate/substrate), for running the common kinds of AI agent
for several customers. You describe a customer (**Org**), what its agents may do (**Tools**,
**Knowledge**, an **AccessPolicy**) and its **Agents** as resources in git, and the business
processes those agents run as **Loops**. Argo CD applies them, and the controller turns them into an
identity provider's organizations and clients, knowledge bases, the gateways'
configuration, and Substrate sandboxes.

It isn't tied to those products. The **Platform** names each one the same way, and a driver speaks to it:
another vendor's identity provider, gateway or knowledge base is another driver, with no change to the API.

Every agent gets the same guarantees, whatever its framework:
- it acts only as the signed-in user (or, when nobody asked, as itself), with identity tokens, and
  holds no model or API keys;
- it reaches its model only through the model gateway and its tools only through the tool gateway (a code
  sandbox that checks the same rights may be reached [directly](docs/API.md#skipping-the-gateway));
- it can reach only the platform's own addresses and the hosts its egress profiles add;
- each request is one trace, if the platform has somewhere to send it.

**Status: design.** The schema and its checks exist, and a [console](src/console/README.md) that runs against a simulated
platform. The controller isn't built yet. It grows out of a 30-minute demo whose redesign
runs agents on Substrate.

Start with:
- [docs/API.md](docs/API.md): the kinds, what each becomes and who writes it, with an example in [examples/acme/](examples/acme/);
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): how the controller, Substrate and the platform work together;
- [docs/CONTROLLER.md](docs/CONTROLLER.md): the design of the controller's first version;
- [docs/DRIVERS.md](docs/DRIVERS.md): how another vendor's product plugs in.

**[All the documents](docs/README.md)**

## Why "Loopstrata"

**Loop + strata: the layers that loops run on.**

- **Loop** is what the platform is for. A business process is rarely one question to one agent. It's work that
  repeats: agents act, the result is measured against a goal, and it goes round again until the goal is met or
  a person must decide. That's the [Loop](docs/API.md#loop) kind.
- **Strata** are layers of rock, each resting on the one below. That's how the platform is built:

| Layer | Holds |
|---|---|
| Loops | The business process: its goal, its stages, and where people decide |
| Agents | What does the work, whatever its framework |
| Rights and gateways | Who may do what, checked on every call to a model or tool |
| [Agent Substrate](https://github.com/agent-substrate/substrate) | Isolated sandboxes, and the network rules around them |

Each layer relies on the one below, so a Loop gets its agents' limits without doing anything: no process can do more
than its agents are allowed to. The name also nods to Substrate, the layer underneath. It names no vendor, because the
products in each layer can be replaced.

## Why a layer

Substrate runs sandboxes: it schedules, isolates, suspends, resumes and snapshots them, and
controls where they may connect. It doesn't know what an agent, a customer or a knowledge base is.
Something has to decide which sandbox a user's request goes to, when to start or suspend one, how
to release a new version safely, how a framework agent acts as the user, and how the identity
provider, the knowledge base and the gateways learn about a new agent, or when a process that agents
run must stop and ask a person. Google's
[AX](https://github.com/google/ax) and kagent are such layers for agents alone; none of the
projects in [LANDSCAPE.md](docs/LANDSCAPE.md) ties in customers' identity or knowledge. kagent is worth
comparing again once it's stable.

## The least that runs an agent

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Platform
metadata: { name: default }
spec:
  providers:
    login: { driver: casdoor, url: "https://login.example.com", credential: { name: casdoor } }
    gateway: { driver: akamai-ai-api-manager, url: "https://ai.example.com", credential: { name: gateway }, config: { project: ai } }
    anthropic: { driver: anthropic, credential: { name: anthropic } }
  use: { identity: login, models: gateway }
---
apiVersion: loopstrata.org/v1alpha1
kind: Model
metadata: { name: claude-haiku-4-5 }
spec: { provider: anthropic }
---
apiVersion: loopstrata.org/v1alpha1
kind: Org
metadata: { name: acme }
spec: { roles: [user] }
---
apiVersion: loopstrata.org/v1alpha1
kind: AccessPolicy
metadata: { name: default, namespace: acme }
spec: { agents: { my-agent: { models: [claude-haiku-4-5] } } }
---
apiVersion: loopstrata.org/v1alpha1
kind: Agent
metadata: { name: my-agent, namespace: acme }
spec:
  image: registry.example.com/my-agent@sha256:...
  needs: { models: [claude-haiku-4-5] }
```

Tools, knowledge, tracing, evals and Loops are added when you need them. A second agent needs only its
own Agent and a line in the AccessPolicy.

## Archetypes: how an agent runs

| Archetype | Lifecycle | Reached by | Fits |
|---|---|---|---|
| `service` | Always on, keeps no state between requests, shared by all users | A2A (`/message:send`) through `agent-proxy` | Questions answered from tools and knowledge |
| `session` | One sandbox per user conversation; keeps state; suspended when idle, woken by the next message; after a crash, brought back with the conversation | The same, with the session choosing the sandbox | Conversations that build up files or other state |
| `task` | Given a goal, runs to completion and leaves a result | Started through `agent-proxy` by a person, or by a schedule or webhook, and then acting as the agent itself; the result is read back | Long jobs with a result to read, regular checks, reacting to events |

A **Loop** puts `task` agents in order as one business process: it repeats them until a measured goal
is met, and stops for people where they must decide ([API.md](docs/API.md#loop)).
[Agent, harness and Loop](docs/API.md#agent-harness-and-loop) says how the three differ.

Running generated code isn't an archetype. It's a tool, `code.run`, behind the MCP Gateway (see
[Tools and the code sandbox](#tools-and-the-code-sandbox)).

## Frameworks

Any image that meets a small contract runs ([the guide for agent developers](docs/AGENT-GUIDE.md)), so there's no list of
supported frameworks in the API. Runtime images meet it for the common ones:

| Runtime image | What it adds |
|---|---|
| None needed | An agent that already speaks A2A, such as [the guide's example](docs/AGENT-GUIDE.md#a-complete-agent) |
| Pydantic AI, LangGraph, ADK, OpenAI Agents, Claude Agent SDK | A wrapper turning an A2A message or a task's goal into the framework's run call, and its result into a reply |
| Harnesses (Claude Code, Gemini CLI, Codex) | For `task` only: the goal becomes the prompt, `/workspace/out` the result |

No image holds a key or a user's token. The [identity broker](docs/IDENTITY-BROKER.md), a service outside the sandboxes, adds the token to each call:
- With each message, the agent gets an id for the request. The user's token is sealed in it, and only the broker can open it.
- The agent calls models and tools at the broker's address, with that id and a placeholder key.
- The broker forwards the call to the gateway with a token exchanged for that gateway's audience (RFC 8693), plus `traceparent`.

So an agent has one thing to do: pass the request's id on. A runtime image does it for its framework.

## The API in short

| Kind | Who writes it | Says |
|---|---|---|
| Platform | Platform admin | Every product the platform uses, and which one for what |
| Org | Platform admin | A customer: its users' roles, limits, and any provider of its own |
| EgressProfile, AccessPolicy | Security owner | Which hosts sandboxes may reach; who may use which tool, model and agent; what a person must approve |
| Model, Tool, Knowledge, Memory | Platform admin, API owners, content owners | What agents could use, and what they may remember about a user |
| Agent | Agent's team | An agent: archetype, image, settings, what it needs |
| Eval | Agent's team | A test of agents: fixed cases, or conversations graded by a model |
| Hold | Whoever may stop things | An emergency stop for an Agent, a Loop or the Org: the one resource that isn't in git |
| Loop | Process owner | A business process: its goal and targets, its agents in order, when a person decides |

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Agent
metadata: { name: my-agent, namespace: acme }
spec:
  archetype: service
  image: registry.example.com/agent@sha256:...
  needs:                        # checked against the AccessPolicy; grants nothing
    tools: [orders.get_order_status, knowledge-policies.search]
    models: [claude-haiku-4-5]
  evals: [{ name: my-agent-cases, blocks: true }]   # must pass before a revision gets traffic
```

An Agent says what it **needs**; it grants nothing. Extra hosts come from EgressProfiles and rights
from the AccessPolicy, both the security owner's. So do the operations a person must approve when
an agent runs unattended. Every kind is in [API.md](docs/API.md).

## Tools and the code sandbox

Tools are reached through the MCP Gateway, which checks the user's token, the agent and the
role on every call. A Tool says what a capability is (a business API's operations, an MCP server,
a Knowledge's search, a Memory, the code sandbox); the AccessPolicy says who may use it. The controller
stops an Agent whose `needs` aren't granted, instead of it failing on a user's first question.

Running generated code is one such tool, `code.run`:

1. The agent calls `code.run` with the code, through the identity broker and the MCP Gateway, as the user.
2. The gateway checks that this agent and role were granted `code.run`, and forwards the call.
3. The code sandbox names a sandbox after the user, the agent and the session, runs the code
   isolated (no files, environment or processes of the agent's), and returns its output.

So the agent's egress profile doesn't name the sandbox: it's behind the MCP Gateway like every
tool. What the **generated code** may reach is the sandbox's own allow-list, separate from the
agent's, set on the Tool:

```yaml
kind: Tool
metadata: { name: code, namespace: acme }
spec:
  backend:
    codeSandbox: { language: python, hosts: [], keep: session, timeout: 30s }
  actsAs: user
  operations: { run: { effect: read } }
```

To save the hop through the gateway, set `route: direct`: the code sandbox then does the gateway's checks itself
([API.md](docs/API.md#skipping-the-gateway)).

Where it runs is the provider in the Platform's `use.code`; the Tool and the agent don't change:

| Driver | Limits | Fits |
|---|---|---|
| `akamai-functions`: Akamai's Agent Sandbox (`spin-code-sandbox`), on Akamai Functions | 30 s a run, under 96 MB of memory, Python or TypeScript | Short calculations over data the agent passes in, at the edge |
| `substrate`: a sandbox (gVisor) per user, agent and conversation, in your own cluster | 15 minutes a run; the CPU and memory you give it; files kept between calls | Long jobs, libraries such as pandas, files across turns |

An agent that is itself a coding `task` (a harness) needs no code tool: it already runs in its own
sandbox, and its egress profiles say what it may reach, for example `git-github` for the clone.

## Evals

An agent is tested by **Evals** every time it changes ([API.md](docs/API.md#eval)):
- **`cases`:** fixed questions with exact checks, asked as test users. No model judges the answers, so
  they're the gate: a revision that fails never gets traffic.
- **`conversations`:** a framework plays customers over several turns and grades each whole conversation
  from its traces against written behaviours. The first is
  [METIS](https://github.com/govtech-responsibleai/metis), open source, from Singapore's GovTech. It
  reports, on each release and on a schedule, until its results have proved steady enough to block on.

## The pieces

| Piece | Does |
|---|---|
| The controller | Reconciles every kind: the identity provider, the knowledge base, the gateways (renders and deploys their configuration), Substrate (templates, sandboxes, egress policies), releases once the Evals that block pass, suspends idle `session` and `task` sandboxes, and runs the Loops |
| `agent-proxy` | The only way in to agents. It checks the user's token, picks or starts the right sandbox (sessions, runs), and connects to it through Substrate's router. People's decisions on Loops and approvals come through it too |
| Identity broker | Outside the sandboxes: the token exchange, and forwarding to the gateways ([IDENTITY-BROKER.md](docs/IDENTITY-BROKER.md)) |
| History | A bucket with each turn of a conversation and each run, so a crash doesn't lose them. Not needed for `service` agents |
| Audit service | Keeps a record of what agents did, made outside them, and shows it only to a person with the role and a reason. Only needed if an Org has an [`audit`](docs/API.md#audit) |
| Memory service | Lets agents recall, remember and forget things about the user asking, kept as markdown files in a bucket. Only needed with a Memory |
| Code service | Runs generated code in Substrate sandboxes. Only needed if `use.code` is a `substrate` provider |
| State | A PostgreSQL database for Loops' runs and people's decisions. Not needed without Loops or approvals |
| Drivers | One per product: they speak to it, and say what it can enforce ([DRIVERS.md](docs/DRIVERS.md)) |
| Runtime images | One per framework: the wrapper and OpenTelemetry export |
| Console | Optional: defines agents through git, and shows their state. Agents run without it ([CONSOLE.md](docs/CONSOLE.md)) |

Argo CD installs all of them, with Substrate, and applies the resources from git. Apart from a Hold, only Argo CD, the
controller, `agent-proxy` (sessions and runs only) and the code service (its own sandboxes only) change the cluster, the last three through
Substrate's API (`ateapi`).

## Plan

Next is v1: the controller, with what the 30-minute demo needs. [ROADMAP.md](ROADMAP.md) has the versions after it.

## Taking part

[CONTRIBUTING.md](CONTRIBUTING.md) says how to help and how to run the checks, [AGENTS.md](AGENTS.md) guides coding agents, and [GOVERNANCE.md](GOVERNANCE.md) how
decisions are made. Please follow the [code of conduct](CODE_OF_CONDUCT.md), and report vulnerabilities
[privately](SECURITY.md). If you're trying Loopstrata, add yourself to [ADOPTERS.md](ADOPTERS.md).

## Licence

[Apache License 2.0](LICENSE).
