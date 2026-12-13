<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Similar open-source projects

What already exists, and what Loopstrata should take from it instead of building. Checked on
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
That's the part Loopstrata adds (see [API.md](API.md)).

## kagent, compared with Loopstrata's design

kagent's `main` runs agents on Substrate: its README says "Substrate runs the agents and manages
their lifecycle, including suspension, resumption, and snapshots", and its code has a Substrate
client, actor templates and actor JWTs. Most of Loopstrata's design already exists there:

| Loopstrata | kagent |
|---|---|
| Agent | Agent (with AgentTemplate) |
| Runtime images, for frameworks and harnesses | Harness: Go ADK, Python ADK, Codex, Claude, or your own |
| Egress profile, credential added outside the sandbox | EgressPolicy, with Secret, external-provider or actor-JWT credentials |
| `agent-proxy` | A2A gateway, `/agents/{namespace}/{name}` |
| `session` archetype | Sessions, persisted in PostgreSQL, sandboxes suspended and resumed |
| Code sandbox | SandboxTemplate |

Where it differs from the rules Loopstrata keeps:

| Rule | kagent today |
|---|---|
| The agent acts as the user, with the user's token **exchanged per audience** (RFC 8693) for each gateway | `tokenPassthrough` forwards the caller's token unchanged to a model or MCP server; or an actor JWT, which is the agent's identity, not the user's. Token exchange is a commented-out field. MCP passthrough works only in the Go runtime |
| No model or API keys in agents | ModelConfig can hold provider keys; it can also point `baseUrl` at the AI Gateway with passthrough |
| Substrate 1.0.1 | Its own fork, `github.com/kagent-dev/substrate v1.1.0-rc.1` |
| A database only for Loops and approvals; conversations are recorded in a bucket | PostgreSQL, for sessions and tasks |
| Stable | Alpha |

## When an agent crashes, and what it remembers

Read in each project's source on 13 Dec 2026; "not checked" means just that.

| | A conversation's history | After a crash | Memory across conversations |
|---|---|---|---|
| **kagent** | [Append-only events](https://github.com/kagent-dev/kagent/blob/main/docs/architecture/persistence-checkpoints-and-forks.md) in PostgreSQL | Reverts the sandbox to its snapshot, keeps saved results, fails the turn under way | Per agent and user, in pgvector; kept 15 days unless set |
| **Dapr Agents** | A Dapr state store | Each model and tool call is a workflow step, retried by policy | Its memory classes include a vector store |
| **Ark** | Its [Memory kind](https://github.com/mckinsey/agents-at-scale-ark/blob/main/docs/content/reference/resources/memory.mdx) points to an HTTP service | Not checked | None in that kind: it's conversation history |
| **AX** | [Only a session's id](https://github.com/google/ax/blob/main/docs/session.md): storage is the agent's business | Not checked | None found |
| **Loopstrata** | Each turn in a bucket, `use.history` | As kagent; a run that only reads is tried again | Per user, shared by the agents granted it: markdown files in a bucket, searched by words ([Memory](API.md#memory)); kept 90 days unless set |

**Dapr's way goes furthest,** since a run continues from its last step. It needs the agent written as a workflow, though, and
here any framework runs unchanged.

## What to do with this

Loopstrata builds its own API ([API.md](API.md)): kagent's Substrate line is a month old and its
open issues touch what the demo shows (sign-in, waking a suspended agent, traces). Compare again
when kagent 1.1.0 is final, runs on a Substrate it didn't install (#3942), and fixes #3785, #3758
and #3854. If kagent's Agent becomes the better runtime then, Loopstrata's Org, Knowledge, Tool,
AccessPolicy and the gateways' drivers can wire to it instead, as none of the projects above has them.

## Evals: METIS

[METIS](https://github.com/govtech-responsibleai/metis) (GovTech Singapore, MIT, `v1.0.0b4`, 4 Dec, ★26)
starts from a product's own requirements, where most tools offer generic metrics: a specification of
features, behaviours and criteria, tested by simulated people and graded from traces.

| | METIS | So Loopstrata |
|---|---|---|
| **Whole conversations** | Grades every turn and tool call, from Langfuse | Uses it as it is: the platform has Langfuse already |
| **Specification** | Its own format, with a wizard to write it | Points to it in git, and adds no format of its own |
| **Exact checks** | No grader compares strings | Keeps `cases` for the gate |
| **Release decisions** | None, on purpose: it reports rates | Decides itself, with `minPass` and `mustPass` |
| **Signed-in users** | One credential for a run | Adds a runner that signs in as test users |
| **Stability** | Beta | Pins one version, behind the Eval kind, so another framework is another eval driver |

## Where Loop comes from

Telecom operators have run networks as closed loops for years, and have standards for it. Read on
13 Dec 2026. TM Forum's own intent and whitepaper pages refused access, so its levels are taken from
Cisco's copy and the loop itself from ETSI.

| Idea | Source | In Loopstrata |
|---|---|---|
| A loop has a goal, the things it acts on and a priority, all mandatory | [ETSI GS ZSM 009-1](https://www.etsi.org/deliver/etsi_gs/ZSM/001_099/00901/01.01.01_60/gs_ZSM00901v010101p.pdf), 8.1.4 | `goal`, `targets`; `scope` and `priority`, which are optional here |
| Loops acting on the same thing are coordinated by priority | The same, 8.2.5.5.3 | One run at a time per `scope` |
| Pause points, where a loop waits for someone | The same, 9.2.4 and Annex A | `stages[].pause` |
| Escalate what a loop can't solve itself | The same, 3.1 and 8.2.3 | `escalate`, to people; not yet to a parent Loop |
| Policy checked on every tool call, a person before consequential writes, an audit record | [A TM Forum Catalyst](https://inform.tmforum.org/research-and-analysis/proofs-of-concept/turning-agentic-ai-into-a-safe-scalable-operational-capability) | Grants, `effect` and `approvals`; `state` |
| Levels L0 to L5: who executes, observes, analyses, decides and sets the goal, people or systems | TM Forum's levels, in [Cisco's paper](https://www.cisco.com/c/en/us/solutions/collateral/networking/auton-ntwk-sp-wp.html) | Left out: they rate an operation, they don't configure one |

## NVIDIA Auto Ontology

[Auto Ontology](https://github.com/NVIDIA/auto-ontology) (Apache-2.0, `v1.4.0`, 9 Dec) drafts business
definitions from databases, has experts certify them, and answers questions with SQL over MCP. Read,
not run.

**It isn't a dependency.** It could become a Tool with an `mcp` backend, but:
- its MCP server accepts only [tokens it issued itself](https://github.com/NVIDIA/auto-ontology/blob/main/docs/mcp.md),
  and its API's sign-on path [doesn't check the audience](https://github.com/NVIDIA/auto-ontology/blob/main/frontend/auth/bearer.ts),
  on purpose. Loopstrata exchanges a token per audience;
- queries appear to run with one stored credential per database. Nothing found limits rows per user.

**Worth taking later:** metrics defined once and certified, which Loop targets could name (there,
certifying is [only a label](https://github.com/NVIDIA/auto-ontology/blob/main/docs/architecture.md);
here it would have to be enforced), and checking that the data covers a question before answering it.
