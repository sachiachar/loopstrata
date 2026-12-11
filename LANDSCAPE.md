# Similar open-source projects

What already exists, and what agent-layer should take from it instead of building. Checked on
11 Dec 2026 from each project's repository, releases and docs; none of them was run.

## The projects

| Project | What it is | Latest | Agent | Knowledge | Org / tenant | Sandbox | Acts as the user |
|---|---|---|---|---|---|---|---|
| [kagent](https://github.com/kagent-dev/kagent) (CNCF Sandbox, Apache-2.0, ★4.7k) | Agent platform on Kubernetes. Kinds: Agent, AgentTemplate, Harness, SandboxTemplate, EgressPolicy, ModelConfig, ModelProviderConfig, RemoteMCPServer. A2A gateway, web UI, CLI, PostgreSQL for sessions and tasks | `v1.1.0-alpha1` (7 Dec) | ✅ | Memory only | Namespace | **Agent Substrate** | Passes the caller's token through unchanged |
| [Ark](https://github.com/mckinsey/agents-at-scale-ark) (McKinsey, Apache-2.0, ★445) | Agent platform on Kubernetes. Kinds: Agent, Team, Model, Tool, MCPServer, Memory, Query, A2AServer, A2ATask, ExecutionEngine | `v0.2.1` (10 Dec) | ✅ | Memory only | Namespace | — | — |
| [Rossoctl](https://github.com/rossoctl/rossoctl) (IBM, Apache-2.0; GitHub redirects `kagenti/kagenti` here) | Installer and console for agents and coding agents. AuthBridge: an Envoy injected into each pod that checks the caller's token and does RFC 8693 exchange with Keycloak, with SPIFFE identities | `v0.8.0` (5 Oct) | Via its operator | — | — | — | **✅ per audience** |
| [agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox) (Kubernetes SIG Apps) | A Sandbox kind: isolated, stateful single-container workloads | `v1.0.14` (10 Dec) | — | — | — | ✅ | — |
| [OpenKruise Agents](https://github.com/openkruise/agents) | Sandbox lifecycle, with Kubernetes and E2B-style APIs | — | — | — | — | ✅ | — |
| [AX](https://github.com/google/ax) (Google) | Task, Workspace, Gateway, Model; state in PostgreSQL, not Kubernetes resources; no API authentication yet | `v0.4.0` (7 Dec) | Tasks | — | Atespace | Substrate 1.0.0 | — |
| [agentgateway](https://github.com/agentgateway/agentgateway) (Linux Foundation) | Proxy for MCP and A2A | `v1.8.1` (1 Dec) | — | — | — | — | At the gateway |
| [Dapr Agents](https://github.com/dapr/dapr-agents) | A framework with durable workflows: a possible runtime, not a platform | `v1.2.0` (4 Dec) | — | — | — | — | — |

Smaller ones: [Clawdlinux's agentic operator](https://clawdlinux.org/products/operator) has a Tenant
kind (only the vendor's page describes it), and
[gbaeke's agent-operator](https://baeke.info/2026/11/23/an-ai-agent-on-kubernetes-from-one-yaml-file)
keeps an agent's knowledge as a ConfigMap of markdown files.

**None ties a retrieval knowledge base, or an identity provider's organization, to its agents.**
That's the part agent-layer adds (see [CONTROLLER.md](CONTROLLER.md)).

## kagent, compared with agent-layer's design

kagent's `main` runs agents on Substrate: its README says "Substrate runs the agents and manages
their lifecycle, including suspension, resumption, and snapshots", and its code has a Substrate
client, actor templates and actor JWTs. Most of agent-layer's design already exists there:

| agent-layer | kagent |
|---|---|
| `agent.yaml` | Agent (with AgentTemplate) |
| Runtime (`native`, frameworks, `harness`) | Harness: Go ADK, Python ADK, Codex, Claude, or your own |
| Egress profile, credential added outside the sandbox | EgressPolicy, with Secret, external-provider or actor-JWT credentials |
| `agent-proxy` | A2A gateway, `/agents/{namespace}/{name}` |
| `session` archetype | Sessions, persisted in PostgreSQL, sandboxes suspended and resumed |
| Code sandbox | SandboxTemplate |

Where it differs from the rules agent-layer keeps:

| Rule | kagent today |
|---|---|
| The agent acts as the user, with the user's token **exchanged per audience** (RFC 8693) for each gateway | `tokenPassthrough` forwards the caller's token unchanged to a model or MCP server; or an actor JWT, which is the agent's identity, not the user's. Token exchange is a commented-out field. MCP passthrough works only in the Go runtime |
| No model or API keys in agents | ModelConfig can hold provider keys; it can also point `baseUrl` at the AI Gateway with passthrough |
| Substrate 1.0.1 | Its own fork, `github.com/kagent-dev/substrate v1.1.0-rc.1` |
| No database to run | PostgreSQL |
| Stable | Alpha |

## What to do with this

1. **Spike kagent before building agent-layer's Agent part** (see the README's plan).
2. **Build only what none of them has:** Org and Knowledge ([CONTROLLER.md](CONTROLLER.md)), wiring
   the identity provider, the knowledge base, the gateways and tracing to whichever Agent
   implementation is used.
3. **If kagent fails on identity**, put an exchange step in front of the gateways, in the pattern of
   Rossoctl's AuthBridge, or fall back to agent-layer's own Agent design (README, ARCHITECTURE.md).
