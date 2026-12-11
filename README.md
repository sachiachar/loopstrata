# agent-layer

A thin layer over [Agent Substrate](https://github.com/agent-substrate/substrate) that runs the
common kinds of AI agent from one file each. You describe an agent in `agent.yaml`: what kind it
is (its **archetype**), what it's written in (its **runtime**), and its settings. The layer turns
that into Substrate templates, actors, snapshots and egress policies.

Every agent gets the same guarantees, whatever its framework:
- it acts only as the signed-in user, with identity tokens, and holds no model or API keys;
- it reaches its model only through the AI Gateway and its tools only through the MCP Gateway
  (Akamai AI and API Manager);
- it can reach only the hosts its egress profile names;
- each request is one Langfuse trace.

**Status: design.** Nothing is built yet. It grows out of the 30-minute demo,
whose redesign runs agents on Substrate. [ARCHITECTURE.md](ARCHITECTURE.md) shows how the layer and
Substrate work together; [COMPATIBILITY.md](COMPATIBILITY.md) lists what it needs and which versions.

## Why a layer

Substrate runs sandboxes: it schedules, isolates, suspends, resumes and snapshots them, and
controls where they may connect. It doesn't know what an agent is. Something has to decide which
actor a user's request goes to, when to start or suspend one, how to deploy a new version safely,
and how a framework agent acts as the user. Google's [AX](https://github.com/google/ax) is one
such layer. It's built for tasks (one goal, run to completion), its API has no authentication yet,
and it pins Substrate 1.0.0. This layer is smaller, keeps no database (git holds the intent and
Substrate the live state), and covers agents that serve requests as well as tasks.

kagent, an open-source agent platform, already runs agents on Substrate, with much of this design
built ([LANDSCAPE.md](LANDSCAPE.md)). So the plan starts by trying it, and agent-layer's own part
may shrink to what no project has: Orgs and their Knowledge ([CONTROLLER.md](CONTROLLER.md)).

## Archetypes: how an agent runs

| Archetype | Lifecycle | Reached by | Examples |
|---|---|---|---|
| `service` | Always on, keeps no state between requests, shared by all users | A2A (`/message:send`) through `agent-proxy` | supportagent, retailagent |
| `session` | One sandbox per user conversation; keeps state; suspended when idle, woken by the next message | The same, with the session choosing the sandbox | An analyst with a notebook, a shopping assistant with a cart |
| `task` | Given a goal, runs to completion and leaves a result | `agentctl run`; the result is read back | A coding agent, a research report |
| `scheduled` | A task started by a schedule or a webhook | A CronJob or `agent-proxy`'s `/trigger` | A nightly order audit, triage of a new ticket |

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

## agent.yaml

```yaml
name: supportagent
archetype: service            # service | session | task | scheduled
runtime: native
image: registry.example.com/agent@sha256:...   # the runtime's base image plus this agent's code
port: 8080                    # where the agent listens inside the sandbox
limits: { cpu: "1", memory: 1Gi }
egress: [acme-agent]          # egress profiles: the hosts its sandbox may reach
tools: [orders.get_order_status, ragflow.ragflow_retrieval]   # what it needs; the tool policy grants
idle: never                   # session and task: suspend after this long without traffic
settings:                     # free-form, given to the agent as AGENT_SETTINGS (JSON, ≤ 30 KiB)
  model: claude-haiku-4-5
  instructions: prompt.md
```

The file says what the agent needs; it grants nothing. Hosts come from egress profiles, and tool
rights from the platform's tool policy, both owned by the security owner. A `task` adds `goal:` and `result: /workspace/out`; a `scheduled` agent adds
`schedule: "0 2 * * *"` or `trigger: webhook`. See [examples/](examples/).

## Egress profiles

An egress profile is a named list of hosts in git, owned by the security owner (CODEOWNERS). An
agent names profiles; it can't list hosts itself, so reaching a new host is a reviewed change to a
profile. Hosts are written with the platform's settings (`${mcp_gateway_host}`), so the same
profile works on every platform. A rule can add a credential outside the sandbox: the agent's own
Casdoor client credential is added this way.

```yaml
name: acme-agent
rules:
  - https: { hosts: ["${ai_gateway_host}", "${mcp_gateway_host}"] }
  - https: { hosts: ["${idp_host}"] }
    credential: { header: Authorization, prefix: "Basic ", secret: agent-${agent}/basic }
  - https: { hosts: ["${langfuse_host}"] }
```

`agentctl` turns an agent's profiles into one Substrate egress policy per sandbox (see
[ARCHITECTURE.md](ARCHITECTURE.md#from-egress-profile-to-egress-policy)). Everything else is
refused, including other pods in the cluster. Most agents need only `acme-agent`: everything they
do goes through the two gateways.

## Tools and the code sandbox

Tools are reached only through the MCP Gateway, which checks the user's token, the agent and the
role on every call. Who may use what is written once, in the platform's tool policy
(`policies/tools.yaml`). `agent.yaml`'s `tools:` lists what the agent needs. `agentctl deploy` stops
when the policy doesn't grant all of it, instead of the agent failing on a user's first question.

Running generated code is one such tool, `code.run`:

1. The agent calls `code.run` with the code, through the shim and the MCP Gateway, as the user.
2. The gateway checks that this agent and role were granted `code.run`, and forwards the call.
3. The code sandbox names a sandbox after the user, the agent and the session, runs the code
   isolated (no files, environment or processes of the agent's), and returns its output.

So the agent's egress profile doesn't name the sandbox: it's behind the MCP Gateway like every
tool. What the **generated code** may reach is the sandbox's own allow-list, separate from the
agent's, and set in the tool policy:

```yaml
tools:
  code.run: { roles: [analyst], write: false, sandbox: { hosts: [], keep: session, timeout: 30s } }
agents:
  analyst: { tools: [orders.get_order_status, code.run] }
```

The code sandbox can run on either backend; the agent's side doesn't change:

| Backend | Limits | Fits |
|---|---|---|
| `spin-code-sandbox` on Akamai Functions | 30 s a run, under 96 MB of memory, Python or TypeScript | Short calculations over data the agent passes in |
| A Substrate actor per user and session, gVisor (planned) | The `limits:` given; files kept while suspended | Long jobs, libraries such as pandas, files across turns |

An agent that is itself a coding `task` (a harness) needs no code tool: it already runs in its own
sandbox, and its egress profiles say what it may reach, for example `git-github` for the clone.

## The pieces

| Piece | Does |
|---|---|
| `agentctl` | `deploy`, `status`, `run`, `rollback`, `remove`. Reads `agent.yaml` and calls Substrate's API (`ateapi`) with the CI job's GitHub OIDC token. It runs in a GitHub workflow on a self-hosted runner, never from a laptop |
| `agent-proxy` | The only way in to agents. It checks the user's token, picks or starts the right sandbox, and connects to it through Substrate's router |
| Identity shim | Inside every sandbox: the token exchange and forwarding to the gateways |
| Runtime images | One per runtime: the wrapper, the shim, OpenTelemetry export |
| `idle-reaper` | Suspends `session` and `task` sandboxes after `idle:`; Substrate doesn't do this by itself |

Argo CD installs all of them, with Substrate. Only Argo CD, `agentctl` and `agent-proxy` (session
sandboxes only) change the cluster, the last two through `ateapi`.

## Plan

0. **Spike: kagent on Substrate**, locally on kind, free. It passes when:
   - a kagent Agent (Go ADK) answers through kagent's A2A gateway as a signed-in Casdoor user;
   - its model calls reach the AI Gateway and its tool calls the MCP Gateway, which accept them
     as that user. If they need a token for their own audience, an exchange step in front of
     them (Rossoctl's AuthBridge pattern) does it;
   - no model or API key is in the sandbox: credentials come from its EgressPolicy;
   - a suspended session resumes with its conversation;
   - kagent's Substrate fork (`v1.1.0-rc.1`) passes the cluster checks in COMPATIBILITY.md on
     LKE 1.37.

   If it passes, agents are kagent's, and agent-layer is the [Org and Knowledge controller](CONTROLLER.md).
   If not, agent-layer builds its own Agent part, as below.
1. **v1:** `service` with `native`: `agentctl deploy` and `rollback`, `agent-proxy`, one egress profile.
   This is what the 30-minute demo needs.
2. **v2:** `task` with `harness`, and `session` with the identity shim and `idle-reaper`.
3. **v3:** one framework runtime (Pydantic AI or ADK), then `scheduled`.
