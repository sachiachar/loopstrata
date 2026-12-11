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

Running generated code isn't an archetype. It's a tool behind the MCP Gateway (a code sandbox),
granted to an agent like any other tool.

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
egress: acme-agent            # a named egress profile: AI and MCP Gateways, Casdoor, Langfuse
idle: never                   # session and task: suspend after this long without traffic
settings:                     # free-form, given to the agent as AGENT_SETTINGS (JSON, ≤ 30 KiB)
  model: claude-haiku-4-5
  instructions: prompt.md
```

Tool rights aren't in this file. They stay in the platform's tool policy, enforced by the MCP
Gateway. A `task` adds `goal:` and `result: /workspace/out`; a `scheduled` agent adds
`schedule: "0 2 * * *"` or `trigger: webhook`. See [examples/](examples/).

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
