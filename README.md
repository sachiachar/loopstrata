# agent-layer

A Kubernetes API and controller, over [Agent Substrate](https://github.com/agent-substrate/substrate),
for running the common kinds of AI agent for several customers. You describe a customer (**Org**),
what its agents may do (**Tools**, **Knowledge**, an **AccessPolicy**) and its **Agents** as
resources in git. Argo CD applies them, and the controller turns them into an identity provider's
organizations and clients, knowledge bases, the AI and MCP Gateways' configuration, and Substrate
sandboxes.

Every agent gets the same guarantees, whatever its framework:
- it acts only as the signed-in user (or, when nobody asked, as itself), with identity tokens, and
  holds no model or API keys;
- it reaches its model only through the AI Gateway and its tools only through the MCP Gateway
  (Akamai AI and API Manager);
- it can reach only the hosts its egress profiles name;
- each request is one Langfuse trace.

**Status: design.** Nothing is built yet. It grows out of the 30-minute demo,
whose redesign runs agents on Substrate.

| Read | For |
|---|---|
| [API.md](API.md) | The kinds, what each becomes, who writes it; [examples/acme/](examples/acme/) |
| [DATA-MODEL.md](DATA-MODEL.md) | How the kinds relate, shared types, derived names, how references are checked |
| [REFERENCE.md](REFERENCE.md) | Every field, rule and status, generated from [schema/model.py](schema/model.py) with the CRDs in [crds/](crds/) |
| [ARCHITECTURE.md](ARCHITECTURE.md) | How the controller, Substrate and the platform work together |
| [COMPATIBILITY.md](COMPATIBILITY.md) | What it needs, and which versions |
| [LANDSCAPE.md](LANDSCAPE.md) | Similar open-source projects, kagent among them |

## Why a layer

Substrate runs sandboxes: it schedules, isolates, suspends, resumes and snapshots them, and
controls where they may connect. It doesn't know what an agent, a customer or a knowledge base is.
Something has to decide which sandbox a user's request goes to, when to start or suspend one, how
to release a new version safely, how a framework agent acts as the user, and how the identity
provider, the knowledge base and the gateways learn about a new agent. Google's
[AX](https://github.com/google/ax) and kagent are such layers for agents alone; none of the
projects in [LANDSCAPE.md](LANDSCAPE.md) ties in customers' identity or knowledge. kagent is worth
comparing again once it's stable.

## Archetypes: how an agent runs

| Archetype | Lifecycle | Reached by | Examples |
|---|---|---|---|
| `service` | Always on, keeps no state between requests, shared by all users | A2A (`/message:send`) through `agent-proxy` | supportagent, retailagent |
| `session` | One sandbox per user conversation; keeps state; suspended when idle, woken by the next message | The same, with the session choosing the sandbox | An analyst with a notebook, a shopping assistant with a cart |
| `task` | Given a goal, runs to completion and leaves a result | Started through `agent-proxy` by a person; the result is read back | A coding agent, a research report |
| `scheduled` | A task started by a schedule or a webhook, acting as the agent itself | The controller, or `agent-proxy`'s `/trigger` | A nightly order audit, triage of a new ticket |

Running generated code isn't an archetype. It's a tool, `code.run`, behind the MCP Gateway (see
[Tools and the code sandbox](#tools-and-the-code-sandbox)).

## Runtimes: what it's written in

| Runtime | What the layer adds |
|---|---|
| `native` | Nothing: the agent already speaks A2A and exchanges the user's token itself |
| `pydantic-ai`, `langgraph`, `adk`, `openai-agents`, `claude-agent-sdk` | A wrapper turning an A2A message or a task's goal into the framework's run call, and its result into a reply |
| `harness` (Claude Code, Gemini CLI, Codex) | Tasks only: the goal becomes the prompt, `/workspace/out` the result |

Every runtime image carries the **identity shim**, a small proxy inside the sandbox:
- Inbound, it receives the request and the user's token.
- Outbound, the framework calls `http://127.0.0.1:8090/model` and `/mcp` with a placeholder key,
  and the shim forwards each call to the gateway with a token exchanged for that gateway's
  audience (RFC 8693), plus `traceparent`.

So frameworks run unchanged. In `session` and `task` sandboxes, which belong to one user, the shim
holds that user's token and refuses any other user's. In a shared `service`, a framework runtime
must pass the request's id through so the shim can match calls to users; `native` passes the token
itself.

## The API in short

| Kind | Who writes it | Says |
|---|---|---|
| Platform, AIGateway, MCPGateway | Platform team | Which identity provider, gateways, knowledge base, tracing and runtime, and where |
| Org | Platform team | A customer: its users' organization and roles |
| EgressProfile, AccessPolicy | Security owner | Which hosts sandboxes may reach; who may use which tool and model |
| Model, Tool, Knowledge | Platform team, API owners, content owners | What agents could use |
| Agent | Agent's team | An agent: archetype, runtime, image, settings, what it needs |

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Agent
metadata: { name: supportagent, namespace: acme }
spec:
  archetype: service
  runtime: native
  image: registry.example.com/agent@sha256:...
  needs:                        # checked against the AccessPolicy; grants nothing
    tools: [orders.get_order_status, knowledge-policies.search]
    models: [claude-haiku-4-5]
  egress: [acme-agent]
  release: { gate: { cases: supportagent-gate } }
  expose: { frontEnds: [asksachi] }
```

An Agent says what it **needs**; it grants nothing. Hosts come from EgressProfiles and rights
from the AccessPolicy, both the security owner's. Every kind is in [API.md](API.md).

## Tools and the code sandbox

Tools are reached only through the MCP Gateway, which checks the user's token, the agent and the
role on every call. A Tool says what a capability is (a business API's operations, an MCP server,
a Knowledge's search, the code sandbox); the AccessPolicy says who may use it. The controller
stops an Agent whose `needs` aren't granted, instead of it failing on a user's first question.

Running generated code is one such tool, `code.run`:

1. The agent calls `code.run` with the code, through the shim and the MCP Gateway, as the user.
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
    codeSandbox: { runtime: akamai-functions, language: python, hosts: [], keep: session, timeout: 30s }
  actsAs: user
  operations: { run: {} }
```

The code sandbox can run on either backend; the agent's side doesn't change:

| Backend | Limits | Fits |
|---|---|---|
| `akamai-functions`: spin-code-sandbox on Akamai Functions | 30 s a run, under 96 MB of memory, Python or TypeScript | Short calculations over data the agent passes in |
| `substrate`: a Substrate actor per user and session, gVisor (planned) | The resources given; files kept while suspended | Long jobs, libraries such as pandas, files across turns |

An agent that is itself a coding `task` (a harness) needs no code tool: it already runs in its own
sandbox, and its egress profiles say what it may reach, for example `git-github` for the clone.

## The pieces

| Piece | Does |
|---|---|
| The controller | Reconciles every kind: the identity provider, the knowledge base, the gateways (renders and deploys their configuration), Substrate (templates, sandboxes, egress policies), releases with the gate, and suspends idle `session` and `task` sandboxes |
| `agent-proxy` | The only way in to agents. It checks the user's token, picks or starts the right sandbox (sessions, runs), and connects to it through Substrate's router |
| Identity shim | Inside every sandbox: the token exchange and forwarding to the gateways |
| Runtime images | One per runtime: the wrapper, the shim, OpenTelemetry export |

Argo CD installs all of them, with Substrate, and applies the resources from git. Only Argo CD, the
controller and `agent-proxy` (sessions and runs only) change the cluster, the last two through
Substrate's API (`ateapi`).

## Plan

1. **v1, what the 30-minute demo needs:** Platform, AIGateway, MCPGateway, Org, EgressProfile,
   Model, Tool (OpenAPI), Knowledge, AccessPolicy, and Agent with `service` and `native`: identity,
   grants, gateways, revisions, the gate, `agent-proxy`.
2. **v2:** `session` and `task` (with `harness`), the identity shim, the code sandbox as a Tool.
3. **v3:** one framework runtime (Pydantic AI or ADK), then `scheduled`.
4. **Later:** compare with kagent again once its Substrate line is stable ([LANDSCAPE.md](LANDSCAPE.md)).
