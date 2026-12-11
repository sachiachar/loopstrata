# The API

agent-layer is a Kubernetes API, `agent-layer.io/v1alpha1`, and one controller that reconciles it.
The resources live in git and Argo CD applies them, so only Argo CD changes the cluster. The
controller turns them into an identity provider's organizations and clients, knowledge bases,
gateway policy, and Substrate sandboxes.

Full examples for one customer, Acme, are in [examples/acme/](examples/acme/). How the kinds relate
is in [DATA-MODEL.md](DATA-MODEL.md), and every field in [REFERENCE.md](REFERENCE.md).

## The kinds at a glance

| Kind | Scope | Written by | Says | Becomes |
|---|---|---|---|---|
| **Platform** | Cluster, one (`default`) | Platform team | Which identity provider, gateways, knowledge base, tracing and runtime this platform uses, and where | Nothing by itself: every other kind reads it |
| **AIGateway** | Cluster | Platform team | A gateway for model calls: its model providers, Firewall for AI, default limits | A deployed gateway, configured from the Models and AccessPolicies |
| **MCPGateway** | Cluster | Platform team | A gateway for tool calls: how it reaches backends, its MCP version | A deployed gateway, configured from the Tools and AccessPolicies |
| **Org** | Cluster | Platform team | A customer: its users' organization and roles | Namespace, the identity provider's organization and roles, Substrate atespace, Langfuse project |
| **EgressProfile** | Cluster | Security owner | Named hosts a sandbox may reach, and credentials added outside it | Egress policies of the sandboxes that use it |
| **Model** | Cluster | Platform team | A model agents may be granted, at which provider, and its fallback | Routes on its AIGateway |
| **Tool** | Org | The API's owner | A capability: a business API's operations, an MCP server, a knowledge base or the code sandbox | Routes on its Org's MCPGateway |
| **Knowledge** | Org | Content owner | Documents agents may search, and where they come from | A knowledge-base dataset, kept in step with its sources, and a Tool to search it |
| **AccessPolicy** | Org, one (`default`) | Security owner | Who may use which tool; which tools and models each agent is granted; rates and budgets | The gateways' checks on every call |
| **Agent** | Org | Agent's team | An agent: its archetype, runtime, image and settings, what it needs, how it's released and reached | An identity client, sandboxes, registration with front ends |

Agents, tools and knowledge belong to an Org: they're in its namespace. Platform, the gateways,
Org, EgressProfile and Model are shared by every Org.

```mermaid
flowchart LR
    platform["Platform"]
    aigw["AIGateway"]
    mcpgw["MCPGateway"]
    org["Org"]
    egress["EgressProfile"]
    model["Model"]
    tool["Tool"]
    knowledge["Knowledge"]
    policy["AccessPolicy"]
    agent["Agent"]

    org --> platform
    platform -- "default" --> aigw
    platform -- "default" --> mcpgw
    org -. "may name its own" .-> mcpgw
    model -- "on" --> aigw
    tool -- "on" --> mcpgw
    policy -- "enforced by" --> aigw
    policy -- "enforced by" --> mcpgw
    knowledge -- "creates" --> tool
    policy -- "grants" --> tool
    policy -- "grants" --> model
    policy -- "to" --> agent
    agent -- "needs" --> tool
    agent -- "needs" --> model
    agent -- "uses" --> egress
    agent -- "in" --> org
    tool -- "in" --> org
```

An arrow means "refers to". Grants flow only from AccessPolicy: an Agent says what it **needs**,
and nothing it writes grants anything.

## Who acts, and as whom

Every call an agent makes acts as one of two principals, and the gateways check which:

| Principal | When | Token |
|---|---|---|
| **The user** | A person asked: a `service` or `session` message, or a task they started | The user's token, exchanged for each gateway's audience (RFC 8693) |
| **The agent itself** | Nobody asked: a scheduled run, or a tool marked `actsAs: agent` (knowledge search) | The agent's own client credentials |

A third principal, a **platform service** (the eval gate's test users, the knowledge ingester),
calls with its own identity and is granted in AccessPolicy like an agent.

## Platform

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Platform
metadata: { name: default }
spec:
  identity:
    provider: casdoor                         # casdoor | keycloak | entra (one driver each)
    issuer: https://auth.example.net
    credential: { name: providers, key: casdoor-admin }   # Secrets in the controller's namespace
  gateways: { ai: shared-ai, mcp: shared-mcp }   # the default AIGateway and MCPGateway
  knowledge:
    provider: ragflow
    url: https://ragflow.example.net
    credential: { name: providers, key: ragflow-api-key }
  observability:
    provider: langfuse
    url: https://langfuse.example.net
    credential: { name: providers, key: langfuse-admin }
  runtime:
    provider: substrate
    sandboxClass: gvisor
  agents:
    domain: agents.example.net       # agent-proxy: https://<domain>/<org>/<agent>
  frontEnds:
    - name: asksachi
      audience: "agent-{agent}-{org}"         # the audience a front end exchanges users' tokens for
```

`provider` names a driver in the controller (the gateways name theirs in their own kinds). A driver implements three verbs for its part (ensure,
check, remove), so changing identity providers changes the Platform, not the Orgs or Agents.

Status: one condition per provider (`IdentityReachable`, `GatewaysReachable`, ...).

## AIGateway

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: AIGateway
metadata: { name: shared-ai }
spec:
  provider: akamai-ai-api-manager
  url: https://ai-gateway.example.net
  deployment:                                 # the driver's own settings
    project: demoagent-ai-gateway
    environment: main
    credential: { name: gateways, key: deploy-key }
  accepts: { audience: ai-gateway }           # the Platform's identity tokens, for this audience
  providers:                                  # where models are served; their keys stay here
    - name: anthropic
      url: https://api.anthropic.com
      credential: { name: ai-providers, key: anthropic }   # copied into the gateway's variables
    - name: in-house
      url: https://models.internal.example.net/v1
      credential: { name: ai-providers, key: in-house }
  firewall:                                   # Firewall for AI, on every prompt and answer
    prompt: block
    answer: block
  defaults: { perUser: { requestsPerMinute: 20 } }
  tracing: { openTelemetry: true }            # continues the agent's traceparent
```

The controller renders the gateway's configuration from this AIGateway, the Models on it and every
Org's AccessPolicy (which agents may use which models, per-user rates, budgets and their fallback),
then deploys it with the driver.

## MCPGateway

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: MCPGateway
metadata: { name: shared-mcp }
spec:
  provider: akamai-ai-api-manager
  url: https://mcp-gateway.example.net
  deployment:
    project: demoagent-mcp-gateway
    environment: main
    credential: { name: gateways, key: deploy-key }
  accepts: { audience: mcp-gateway }
  protocol: "2026-07-28"                      # MCP version it serves (stateless)
  backends:
    tunnel: { credential: { name: gateways, key: tunnel-token } }   # how it reaches APIs in the cluster
  tracing: { openTelemetry: true }
```

The controller renders its configuration from the Tools of the Orgs that use it and their
AccessPolicies (which roles and agents may call each operation, and whether it acts as the user or
the agent), then deploys it. An Org uses the Platform's default MCPGateway unless it names its own
(`spec.gateways.mcp`), which keeps one customer's tools on a gateway of their own.

### Both gateways

- **Deploys are batched.** Changes within `spec.deployment.batch` (default 60 s) become one
  deploy, because each deploy is a full rollout of the gateway, which takes minutes (not measured
  yet).
- **The deployed version is checked, not assumed.** The rendered configuration's hash is a
  response header on the gateway; `Deployed` turns true only when the live gateway reports it.
- **A driver per product.** `akamai-ai-api-manager` renders the demo's configuration (today's
  `generate.py`) and deploys it to the named project. Another gateway product is another driver;
  the Models, Tools and AccessPolicies don't change.

Status: `Rendered` (with the hash), `Deployed` (the live hash and when), `Reachable`.

## Org

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Org
metadata: { name: acme }
spec:
  displayName: Acme Retail
  roles: [customer, support_staff]
  defaultEgress: [acme-agent]                  # for Agents that name none
  gateways: { mcp: shared-mcp }                # optional; the Platform's defaults otherwise
  limits: { agents: 20, modelTokensPerDay: 50000000 }
```

The controller keeps:
- the namespace `acme`, where its Tools, Knowledge, AccessPolicy and Agents live;
- the identity provider's organization `acme` and its roles. **Users and their roles are managed
  in the identity provider, never here**;
- the Substrate atespace `acme`;
- the Langfuse project `acme`, and its keys as a Secret for agents' traces;
- the namespace's grant in Substrate's credential-provider policy, so its agents' Secrets can be
  added by the egress gateway.

Deleting an Org is refused while it has Agents.

Status: `NamespaceReady`, `IdentityReady`, `AtespaceReady`, `ObservabilityReady`, `Ready`.

## EgressProfile

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: EgressProfile
metadata: { name: acme-agent }
spec:
  rules:
    - https: { hosts: ["${gateways.ai}", "${gateways.mcp}"] }   # the Org's AIGateway and MCPGateway
    - https: { hosts: ["${identity.issuer}"] }
      credential:
        header: Authorization
        prefix: "Basic "
        secret: { name: "{agent}-client", key: basic }   # per agent, created by the controller
    - https: { hosts: ["${observability.url}"] }
```

`${...}` are the Platform's and its gateways' addresses (their hostnames); `{agent}` is the Agent using the profile.
How a profile becomes a sandbox's egress policy, and the checks on it, is in
[ARCHITECTURE.md](ARCHITECTURE.md#from-egress-profile-to-egress-policy). Editing a profile updates
the policy of every running sandbox that uses it.

Status: `Valid`, and `UsedBy` (the Agents using it).

## Model

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Model
metadata: { name: claude-haiku-4-5 }
spec:
  gateway: shared-ai            # optional; the Platform's default AIGateway otherwise
  provider: anthropic           # one of the AIGateway's providers; its key stays there
  upstream: claude-haiku-4-5
  api: openai-chat               # the format agents call it in: openai-chat | anthropic-messages
  fallback: qwen3-14b-awq        # answers when the provider fails, for agents granted both
```

No key is ever in a Model: the AIGateway holds the providers' credentials.

## Tool

A Tool is something agents can do, published on the MCP Gateway as `<tool>.<operation>`.

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Tool
metadata: { name: orders, namespace: acme }
spec:
  description: Acme's orders, returns and refunds.
  backend:
    openapi: { url: http://orders.acme.svc:8080/openapi.json }   # reached through the gateways' tunnel
  actsAs: user                   # the API sees the user's identity and decides whose data it is
  operations:
    get_order_status: {}
    create_return_label: { write: true }
    issue_refund: { write: true }
```

Backends: `openapi` (a business API), `mcp` (an existing MCP server), `knowledge` (created by a
Knowledge, never written by hand) and `codeSandbox`:

```yaml
kind: Tool
metadata: { name: code, namespace: acme }
spec:
  description: Runs Python over data you pass in.
  backend:
    codeSandbox:
      runtime: akamai-functions  # akamai-functions | substrate
      language: python
      hosts: []                  # what the generated code may reach: nothing
      keep: session              # data kept between calls of one conversation
      timeout: 30s
  actsAs: user
  operations: { run: {} }
```

`write: true` marks an operation that changes something. Today that's information only; a per-call
approval for write operations is planned (the demo's Phase 2).

Status: `Published` (the gateway carries it), and the operations found.

## Knowledge

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Knowledge
metadata: { name: policies, namespace: acme }
spec:
  description: Acme's return, refund and shipping policies.
  sources:
    - git: { repo: https://github.com/example/acme-knowledge, path: policies, ref: main }
  embedding: { model: qwen3-embedding-0-6b }
  chunking: { method: naive, tokens: 512 }
  refresh: 1h
```

The controller keeps:
- the dataset in the knowledge base, with this embedding and chunking;
- its documents: ingested from the sources, re-ingested when they change (checked at most every
  `refresh`), removed when they disappear from the source;
- a Tool `knowledge-policies` with one operation, `search`, which searches this dataset only and
  acts as the agent (`actsAs: agent`): everyone granted it sees the same documents.

A Knowledge is never granted by existing: AccessPolicy grants its Tool like any other.

Status: `DatasetReady`, `Ingested` (document count, the source revision), `ToolPublished`, `Ready`.

## AccessPolicy

The security owner's file: today's `policies/tools.yaml`, per Org.

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: AccessPolicy
metadata: { name: default, namespace: acme }
spec:
  roles:                                  # which roles may use each operation, through any agent
    orders.get_order_status: [customer, support_staff]
    orders.create_return_label: [customer, support_staff]
    orders.issue_refund: [support_staff]
    knowledge-policies.search: [customer, support_staff]
    code.run: [support_staff]
  agents:                                 # what each agent is granted
    supportagent:
      tools: [orders.get_order_status, orders.create_return_label, knowledge-policies.search]
      models: [claude-haiku-4-5, qwen3-14b-awq]
      perUser: { requestsPerMinute: 20, modelTokensPerDay: 1000000 }
      budget: { modelTokensPerDay: 10000000, then: qwen3-14b-awq }
  services:                               # platform services and their own grants
    eval-gate: { models: [claude-haiku-4-5] }
```

A call is allowed only when all three agree: the user's role may use the operation, the agent is
granted it, and (for data) the business API agrees it's the user's.

Status: `Published` (the gateways enforce this version), with the version's hash.

## Agent

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Agent
metadata: { name: supportagent, namespace: acme }
spec:
  archetype: service             # service | session | task | scheduled
  runtime: native                # native | pydantic-ai | langgraph | adk | openai-agents | claude-agent-sdk | harness
  image: registry.example.com/agent@sha256:...
  port: 8080
  resources: { cpu: "1", memory: 1Gi }
  settings:                      # given to the agent as AGENT_SETTINGS (JSON, ≤ 30 KiB)
    model: claude-haiku-4-5
    instructions: prompt.md
  needs:                         # checked against the AccessPolicy; grants nothing
    tools: [orders.get_order_status, orders.create_return_label, knowledge-policies.search]
    models: [claude-haiku-4-5]
  egress: [acme-agent]
  release:
    gate: { cases: gate-cases }  # a ConfigMap of eval cases; all must pass
  expose:
    frontEnds: [asksachi]
    card:
      description: Answers questions about your orders, returns and Acme's policies.
```

Per archetype:

| Archetype | Adds | Not allowed |
|---|---|---|
| `service` | — | `idle`, `schedule`, `task` |
| `session` | `idle: 15m` (suspend after), `retain: 168h` (delete suspended sessions after) | `schedule`, `task` |
| `task` | `task: { result: /workspace/out, retain: 24h }` | `expose.frontEnds` other than starting runs |
| `scheduled` | `schedule: { cron: "0 2 * * *", goal: "..." }` or `schedule: { webhook: true }`; runs act as the agent itself | `expose.frontEnds` |

The `harness` runtime is allowed only for `task` and `scheduled`. These rules are checked when the
Agent is applied (CEL in the schema), so a wrong combination never reaches the controller.

### What the controller does with an Agent

1. **Identity:** the identity provider's client `agent-<name>-<org>`, allowed to exchange users'
   tokens for both gateways; its credential in the Secret `<name>-client`. → `IdentityReady`
2. **Grants:** every `needs` entry is granted in the AccessPolicy. Otherwise it stops here with the
   missing grants listed. → `Granted`
3. **Gateways:** the Org's AIGateway and MCPGateway report the configuration that includes this
   Agent's grants as `Deployed`. → `GatewaysReady`
4. **Revision:** a change to `image`, `runtime`, `settings` or `resources` makes a new revision: a
   Substrate template and a warm snapshot. A change to `egress` or `needs` only updates running
   sandboxes in place. → `RevisionReady`
5. **Release** (`service`): a candidate sandbox of the new revision; the gate runs against it; if
   it passes, it takes the traffic and the previous one is deleted. If it fails, the candidate is
   deleted and the previous revision keeps serving. → `GatePassed`
6. **Expose:** registered with the front ends named, reachable at
   `https://<agents domain>/<org>/<agent>`. → `Ready`

To roll back, revert the commit: the previous revision goes through the same steps. Deleting an
Agent deletes its sandboxes, its registration and its Secret, and disables its identity client.

Status also shows the current and candidate revisions, the endpoint, and for `session` and `task`
the number of sandboxes running and suspended.

## What isn't a resource

| | Why | Where it lives |
|---|---|---|
| **Sessions** (one per user conversation) | Many, short-lived, carry a user's identity | Substrate actors, managed by `agent-proxy`; counted in the Agent's status |
| **Runs** of a task | Started by a person with their token, which mustn't be stored in a resource | Substrate actors, started by `agent-proxy`; scheduled runs by the controller |
| **Users and roles** | They belong to the identity provider | The identity provider |
| **Revisions** | Derived from the Agent; git holds the history | The Agent's status and Substrate templates |
| **Gateway configuration** | Rendered from the kinds above; written by no one directly | The gateways, deployed by the controller |

## Credentials the controller holds

| Credential | For | Scope |
|---|---|---|
| Identity provider administrator | Organizations, roles, agents' clients | All organizations: the most privileged thing it holds |
| Knowledge-base API key | Datasets and documents | The platform's tenant |
| Langfuse administrator | Projects and their keys | The Langfuse instance |
| Its service account at `ateapi` | Atespaces, templates, actors, egress policies | Global atespace creation |
| Gateway deploy key | Deploying the AIGateways and MCPGateways | The gateways' projects |
| Model providers' keys, the gateways' tunnel secret | Copied into the gateways' variables on deploy | Read from the Secrets the AIGateway and MCPGateway name |

They live in the controller's namespace, readable only by its service account. Agents never see any
of them: they reach models and tools only through the gateways, with identity tokens.

## Built with

Python and [kopf](https://github.com/nolar/kopf), reusing the demo's code for Casdoor
(`identity.py`), RAGFlow and the gateways' configuration (`generate.py`). The CRDs are written as OpenAPI schemas with
CEL rules, so the archetype checks need no webhook. If the controller outgrows Python, Go with
controller-runtime matches Substrate's own code.

## The live demo

Deploying an agent is "commit the Agent, and Argo CD syncs it" (seconds, with a webhook), and the
Agent's conditions in Argo CD's UI are the steps to narrate: identity, grants, gateways, revision,
gate, ready. Gateway deploys still take minutes, so an agent's grants are merged before the session; the
controller then finds the gateways already `Deployed`.
