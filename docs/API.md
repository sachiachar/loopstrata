<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The API

Loopstrata is a Kubernetes API, `loopstrata.org/v1alpha1`, and one controller that reconciles it.
The resources live in git and Argo CD applies them, so only Argo CD changes the cluster, with one
exception: a [Hold](#hold), which can only stop things. [An admission policy](CONTROLLER.md#what-the-admission-policies-refuse) enforces this. The
controller turns them into an identity provider's organizations and clients, knowledge bases,
gateway policy, and Substrate sandboxes. Every outside product is reached through a driver
([DRIVERS.md](DRIVERS.md)), so none of them is part of the API. How the controller works is in [CONTROLLER.md](CONTROLLER.md).

Examples for one customer, Acme, are in [examples/acme/](../examples/acme/), for version 1, and [examples/demo/](../examples/demo/), for what comes later. How the kinds relate
is in [DATA-MODEL.md](DATA-MODEL.md), and every field in [REFERENCE.md](REFERENCE.md).

## The kinds at a glance

| Kind | Scope | Written by | Says | Becomes |
|---|---|---|---|---|
| **Platform** | Cluster, one (`default`) | Platform admin; the security owner [approves](ARCHITECTURE.md#what-a-platform-admin-cant-do-alone) | Every product the platform uses, and which one it uses for what | Deployed gateways, configured from the Models, Tools and AccessPolicies |
| **Org** | Cluster | Platform admin | A customer: its users' roles, limits, and any provider of its own | A namespace, and its place at each provider: an organization or realm, a trace project, a sandbox space |
| **EgressProfile** | Cluster | Security owner | Hosts a sandbox may reach besides the platform's own, and credentials added outside it | Egress policies of the sandboxes that use it |
| **Model** | Cluster | Platform admin | A model, at a provider's API | Routes on the model gateways of the Orgs that use it |
| **Tool** | Org | The API's owner | A capability: a business API's operations, an MCP server, a knowledge base, a memory or the code sandbox | Routes on its Org's tool gateway |
| **Knowledge** | Org | Content owner | Documents agents may search, and where they come from | A knowledge-base dataset, kept in step with its sources, and a Tool to search it |
| **Memory** | Org | Content owner | What agents may remember about each user, how much and for how long | A place in the memory store, and a Tool to recall, remember and forget |
| **AccessPolicy** | Org, one (`default`) | Security owner | Who may use which tool and agent; which tools, models and hosts each agent is granted; rates and budgets; which operations a person must approve | The gateways' checks on every call, and a code sandbox's if it's reached [directly](#skipping-the-gateway) |
| **Agent** | Org | Agent's team | An agent: its archetype, image and settings, what it needs, how it's released and reached | An identity client, sandboxes, an address |
| **Eval** | Org | Agent's team; the security owner for attacks | A test of agents: fixed cases, or conversations graded by a model | Runs against new revisions, as test users, and their results |
| **Hold** | Org | Whoever may stop things, directly and not in git | An emergency stop for an Agent, a Loop or the whole Org, and why | Refused messages, suspended sandboxes, no new runs |
| **Loop** | Org | Process owner | A business process run by agents: its goal, how that's measured, its stages, and when a person decides | Runs of its Agents, and questions to people |

Agents, evals, loops, tools, knowledge and memories belong to an Org: they're in its namespace. Platform, Org,
EgressProfile and Model are cluster-wide.

```mermaid
flowchart TB
    subgraph orgns["In an Org's namespace"]
        loop["Loop"]
        policy["AccessPolicy"]
        agent["Agent"]
        eval["Eval"]
        knowledge["Knowledge"]
        memory["Memory"]
        tool["Tool"]
    end

    subgraph shared["Cluster-wide"]
        egress["EgressProfile"]
        model["Model"]
        org["Org"]
        platform["Platform"]
    end

    loop -- "runs" --> agent
    policy -- "grants rights to" --> agent
    agent -- "tested by" --> eval
    agent -- "needs" --> tool
    knowledge -- "publishes" --> tool
    memory -- "publishes" --> tool
    agent -- "uses" --> egress
    agent -- "needs" --> model
    model -- "served by a provider of" --> platform
    org -- "uses providers of" --> platform
```

This shows the main relationships; [DATA-MODEL.md](DATA-MODEL.md) has them all. Grants flow only from AccessPolicy: an Agent says what it **needs**,
and nothing it writes grants anything. Neither does a Loop.

## Agent, harness and Loop

These three words have one meaning each in this repository. Each one works inside the next:

```mermaid
flowchart LR
    subgraph loop["Loop: a business process"]
        subgraph agent["Agent: one worker, with its own identity and grants"]
            harness["Harness: a program in the agent's image"]
        end
    end
```

| | Harness | Agent | Loop |
|---|---|---|---|
| **What it is** | A finished program that works on a goal with a model and tools, such as Claude Code, Codex or Gemini CLI | A worker that Loopstrata runs: an image, with an identity, grants and a sandbox | A business process: a measured goal, with stages that Agents run in order |
| **A kind in the API?** | No. It's one thing that an Agent's `image` can hold | Yes, [Agent](#agent) | Yes, [Loop](#loop) |
| **Who provides it** | Its vendor | The agent's team | The process owner |
| **Who chooses the next step** | The model | What's in the image: a harness, or the team's own code | The controller, never a model |
| **When it ends** | The model decides that the goal is met | It depends on the [archetype](#agent): only a `task` ends by itself | The targets are met, the budget is spent, or a person stops it |
| **What it may do** | What its Agent may do | What the AccessPolicy grants it | Nothing itself: a Loop grants nothing |
| **Planned for** | v2 | v1 for `service`, v2 for `session` and `task` | v4 |

- **An Agent doesn't need a harness.** Its image can hold code written with a framework, such as Pydantic AI or ADK. A framework is a library to
  write an agent with. A harness is a finished program.
- **A harness fits a `task` Agent only.** It takes a goal and leaves a result.
- **An Agent doesn't need a Loop.** People and schedules can start it too.
- **A harness doesn't decide that a Loop is done.** It can only say that its own work is done. The Loop measures its targets separately.

**Write Loop with a capital letter for the kind only.** Two other things are often called a loop:
- **The agentic loop:** a model thinks, calls a tool, checks the result and repeats. It happens inside an agent. Write "agentic loop" in full.
- **The controller's loops:** code that compares what's wanted with what's there ([CONTROLLER.md](CONTROLLER.md#terms-and-abbreviations)).

## Who acts, and as whom

Every call an agent makes acts as one of two principals, and the gateways check which:

| Principal | When | Token |
|---|---|---|
| **The user** | A person asked: a `service` or `session` message, or a task they started | The user's token, exchanged for the audience of each gateway, or of a code sandbox reached directly (RFC 8693) |
| **The agent itself** | Nobody asked: a scheduled run or a Loop's stage. Also any tool marked `actsAs: agent` (knowledge search) | The agent's own client credentials |

When nobody asked, there's no user for a business API to check, so a run can use only tools marked
`actsAs: agent`, and an `irreversible` operation needs a person's approval
([DATA-MODEL.md](DATA-MODEL.md#rights-approvals-and-pauses)).

A third principal, a **platform service** (the knowledge base; `eval-runner`, whose models play people
and judge in evals; `loop-runner`, which measures Loops' targets), calls with its own identity and is granted in AccessPolicy like an agent.

## The least to start with

One agent that answers with a model needs five resources: the Platform, a Model, an Org, its
AccessPolicy and the Agent. They're in [the README](../README.md#the-least-that-runs-an-agent). Tools,
Knowledge, EgressProfiles, Evals and Loops are added when they're needed, and so are the providers
behind them.

## Platform

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Platform
metadata: { name: default }
spec:
  providers:                              # every product the platform uses, by a name you choose
    login:
      driver: keycloak                    # which driver speaks to it
      url: https://auth.example.net
      credential: { name: login }         # a Secret in the controller's namespace
    ai-gateway:
      driver: agentgateway                # it needs no credential
      url: https://ai-gateway.example.net
      config: { namespace: loopstrata-gateways }   # the driver's own settings
    anthropic: { driver: anthropic, credential: { name: anthropic } }
  use:                                    # which one is used for what
    identity: login
    models: ai-gateway
```

**Every provider has the same shape:** `driver`, `url`, `credential` and `config`, with an `audience`
for gateways ([how it names one in a token](CONTROLLER.md#the-audience-of-a-gateway)). Name a provider by its role (`login`, not `keycloak`): changing products then changes only
its own entry. `driver` is an open name, so a new product needs a new driver, not a new version of this
API. `config` belongs to the driver, which publishes a schema for it.

**`use` says what each is for.** `identity` and `models` are required; leave out the rest until
something needs it:

| Part | Needed for |
|---|---|
| `identity` | Everything |
| `models` | Everything: the gateway for model calls |
| `tools` | Tools, Knowledge and Memories: the gateway for tool calls. It may be the same provider as `models` |
| `knowledge` | Knowledge |
| `code` | Tools with a `codeSandbox` |
| `history` | `session` and `task` Agents: what was said and done, kept outside the sandbox ([below](#history)) |
| `audit` | An Org's [`audit`](#audit): a record of what agents did, made outside them. Not the provider in `history` |
| `memory` | Memories: what agents remember about each user ([below](#memory)) |
| `state` | Loops and approvals |
| `sandboxes` | Nothing extra: Substrate, at its usual address, if none is named |

Where agents send their traces isn't here: [each Org names a store of its own](#traces).

A service that serves models, such as `anthropic` above, is a provider too. Models name it, and the
gateway calls it with its key.

**What a driver can't enforce is refused.** Gateways differ: some can't limit each user, or hold a call
for approval. Each driver says what it can do, and a policy that needs more isn't published, with the
reason in its status. It's never applied in part ([DRIVERS.md](DRIVERS.md#features)).

The Platform lists neither agents nor front ends. Each Agent is a resource in its Org. `agent-proxy`'s
host, where agents are reached, is a setting of its installation, beside its certificate. A front end is
any client that sends the user's token for the agent's audience (`status.audience`) to the agent's
address (`status.endpoint`); which users may use the agent is in the AccessPolicy.

### Signing in to a model provider

A service that serves models is signed in to by the **model gateway**, never by an agent. Its `credential`
is a Secret in the controller's namespace, which the controller copies to the gateway. What's in it depends
on `config.auth`:

| `auth` | The Secret holds | The gateway sends |
|---|---|---|
| `api-key`, if none is given | `api-key` | That key |
| `oauth` | `client-id` and `client-secret`; or, for a service account, `client-id`, `username` and `password` | A token (JWT) it gets with them at `tokenUrl`, and renews |
| `none` | No credential | Nothing: a model server only the gateway can reach |

```yaml
  providers:
    anthropic: { driver: anthropic, credential: { name: anthropic } }
    in-house:
      driver: openai-compatible
      url: https://models.internal.example.net/v1
      credential: { name: in-house }           # the Secret: client-id, client-secret
      config:
        auth: oauth
        tokenUrl: https://login.internal.example.net/oauth/token
        # scope, audience: if the service asks for them
```

`tokenUrl` may be at any identity provider, the platform's own or another. The token is the gateway's, so the
model service sees the platform, not the user: the gateway has already checked the user and the agent. The
user's own token isn't passed on, since it was issued for the gateway and not for the model service.

### History

A sandbox can crash, and what's only in it goes with it. So `agent-proxy` records every turn of a `session`, and
every run of a `task`, in the provider in `use.history`: a bucket, with the `s3` driver.

```yaml
  providers:
    conversations: { driver: s3, url: "https://storage.example.net/conversations", credential: { name: conversations } }
  use: { history: conversations }
```

| Recorded | When |
|---|---|
| A message, or a run's goal and inputs | Before it reaches the sandbox |
| The reply, or the run's result | Before it's given to the user. Or that it was interrupted |

- **It holds what people wrote,** so treat the bucket as customer data. A conversation's history is deleted after the Agent's
  `retain`, a run's after `task.retain`, and all of an agent's with the Agent. If the bucket keeps old versions, its own
  rules must remove those too.
- **An Org can have its own bucket,** in its `use.history`. Those that share one have a folder each.
- **Agents can't reach it.** Only the controller and `agent-proxy` hold its key.
- **Tool calls aren't in it:** they're in the traces, and in the [audit record](#audit) if there is one.
- **It isn't for an audit.** It's deleted soon, and `service` agents have none.

It isn't a [memory](#memory): an agent gets back its own conversation, and nothing from any other. A `service` keeps
nothing between requests and needs no history. [What happens after a crash](ARCHITECTURE.md#when-a-sandbox-crashes).

### The gateways

The controller renders each gateway's configuration and deploys it with its driver: the model gateway's
from the Models, and the AccessPolicies and Agents' `fallback` of the Orgs that use it, the tool gateway's from their Tools and
AccessPolicies. The Akamai driver:
- **batches deploys:** changes within `config.batch` (60 s) become one, because each is a full rollout
  of the gateway, which takes minutes (not measured yet);
- **checks what's live:** the rendered configuration's hash is a response header on the gateway, and
  `GatewaysDeployed` turns true only when the live gateway reports it.

The `agentgateway` driver runs the gateway in the cluster instead. It writes the rules as Kubernetes resources, and asks each copy
of the gateway which hash it has. Unlike the Akamai driver, its gateway can be shared by Orgs with issuers of their own (`org-issuers`). It
enforces limits and daily budgets only if its `config` has `counter`, [a counter that all its copies share](decisions/0016-shared-counter-for-limits.md). It has no approvals, budgets in money or `then` yet, so what needs them is refused. It serves Tools with an `openapi` backend only if its `config` has `openapi`. [Its skill](../.claude/skills/driver-agentgateway/SKILL.md) has the details.

Status: `DriversFound`, `ConfigValid`, `Reachable`, `GatewaysDeployed`, `Ready`, and each provider's own
state in `status.providers`.

## Org

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Org
metadata: { name: acme }
spec:
  displayName: Acme Retail
  roles: [customer, support_staff]             # as the identity provider has them
  limits: { agents: 20, modelTokensPerDay: 50000000, perUser: { requestsPerMinute: 20 } }
  use: { tools: acme-gateway }                 # optional: providers of its own, from the Platform's list
  traces:                                      # optional: where its agents send their traces
    driver: langfuse
    url: https://traces-acme.example.net
    credential: { name: traces-acme }          # a Secret in the controller's namespace
```

The controller keeps:
- the namespace `acme`, where its Tools, Knowledge, AccessPolicy and Agents live;
- its place in the identity provider (an organization, a realm or a tenant, as the driver does it) and
  its roles there. **Users and their roles are managed in the identity provider, never here**;
- its own space in the sandboxes' provider, whose agents may use only its Secrets;
- the key that its agents' traces are sent with, which is added outside the sandbox. The key must
  [only write](CONTROLLER.md#the-key-for-traces), or the store's address must accept new traces only.

**`use`** gives an Org its own identity provider, so its users sign in with the accounts they have, or a
gateway to itself. With its own identity provider behind a shared gateway, the gateway must accept several
issuers, and let each vouch only for its own Org's agents. That's the feature `org-issuers`. Some identity providers give
[each Org an issuer of its own](DRIVERS.md#an-issuer-for-each-org): then every Org needs that feature, or gateways to itself.

**The security owner approves `use`, `traces`, `defaultEgress` and `audit`,** in a new Org and in each change. `use` and `traces` decide where the Org's data goes. `defaultEgress` lets the Org's
agents reach more hosts without a grant. `audit` decides what can be proved later.

### Traces

**Each Org names its own trace store,** in `traces`. It has the shape of a provider: `driver`, `url`, `credential` and `config`. The Platform has none, so two Orgs can't share one by mistake ([decision 0020](decisions/0020-each-org-names-its-trace-store.md)). Without `traces`, agents run, and
their traces go nowhere.

Agents send their traces as OpenTelemetry, with its GenAI conventions, so any store that takes those works:

| What | Works with |
|---|---|
| **Sending traces** | Any store that takes OpenTelemetry over HTTP. The `otlp` driver needs only its address and headers |
| **Several Orgs in one store** | A driver that keeps a project for each Org (`org-projects`). None does yet. With `langfuse` and `otlp`, two Orgs that name the same `credential` are refused. So are two with the same `url`, if one of them has no `credential` |
| **Evals with `cases`** | Any store, or none |
| **Evals with `conversations`** | A store the eval framework can read. METIS reads only Langfuse v4 |

A combination that can't work is reported in the Org's or the Eval's status before anything runs.

**Traces hold an agent's steps, and not what was said** ([the guide](AGENT-GUIDE.md#traces)). [What else can be seen of a running agent](ARCHITECTURE.md#seeing-what-an-agent-does).

### Audit

```yaml
  roles: [customer, support_staff, auditor]
  audit: { record: calls, retain: 8760h, readers: [auditor] }
```

| Field | Says |
|---|---|
| `record` | `calls` (the default): who did what, reads too, and never what was said. `conversations`: also each message, each reply, and what tools were asked. That's personal data |
| `retain` | How long a record is kept: a year if none. A change counts for new records only |
| `readers` | The Org's roles that may read it, each time with a reason |

It works for every archetype, and an agent can't see, change or avoid it. The Platform names the bucket in `use.audit`, or the Org its own. [How it works, and what to think of first](ARCHITECTURE.md#the-audit-record).

An Org that's deleted stays until it's empty: [what holds it](DATA-MODEL.md#changes-and-deletion).

Status: `NamespaceReady`, `IdentityReady`, `SandboxesReady`, `TracesReady`, `AuditReady`, `Ready`.

## EgressProfile

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: EgressProfile
metadata: { name: git-github }
spec:
  rules:
    - https: { hosts: [github.com, api.github.com] }
      credential:                                        # added outside the sandbox
        header: Authorization
        prefix: "Bearer "
        secret: { name: "{agent}-github", key: token }   # in the controller's namespace. {agent} is the Agent using the profile
```

Most agents need no profile. Every sandbox can reach the platform's own addresses (its Org's gateways,
the identity provider, the Org's trace store and `agent-proxy`), and nothing else. A profile adds hosts.
How it becomes a sandbox's egress policy, and the checks on it, is in
[ARCHITECTURE.md](ARCHITECTURE.md#from-egress-profile-to-egress-policy). Editing a profile updates
the policy of every running sandbox that uses it. If it takes something away, the controller also [replaces those sandboxes](CONTROLLER.md#connections-that-stay-open).

**A profile with `internal: true`** can name a Service in the cluster, and use plain `http` to it. It must be a Service of the Org whose agent uses the profile.
Otherwise that agent isn't `Granted`, so no profile opens another Org's Services or the platform's own.

Status: `Valid`, and `usedBy` (how many Agents use it).

## Model

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Model
metadata: { name: claude-haiku-4-5 }
spec:
  provider: anthropic            # one of the Platform's providers; its key stays on the gateway
```

Two more fields have defaults: `upstream`, the model's name at the provider (the Model's own name), and
`api`, the format it's called in (`openai-chat`). `api` is an open name too; one ending in `-embeddings`
is an embedding model.

**`price`** says what a million tokens cost, in the Platform's `currency` (`USD` if none). [A budget in money](#budgets) needs it. Take it from your provider's price list. These numbers are made up:

```yaml
  price: { input: 2, cachedInput: 0.2, output: 8 }
```

For a model that you run yourself, write what it costs you, or `0` if it must count as free. Without a `price` it isn't free but unknown, and a budget in money is refused.

No key is ever in a Model. A Model isn't tied to a gateway either: every Org granted it reaches it
through its own. What happens when the provider fails is the Agent's choice ([`fallback`](#when-a-model-fails)).

## Tool

A Tool is something agents can do, published on the tool gateway. Resources call an operation
`<tool>.<operation>`; models see `<tool>_<operation>`, because model APIs refuse dots in names.

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Tool
metadata: { name: orders, namespace: acme }
spec:
  description: Acme's orders, returns and refunds.
  backend:
    openapi: { url: http://orders.acme.svc:8080/openapi.json }
  actsAs: user                   # the API sees the user's identity and decides whose data it is
  operations:
    get_order_status: { effect: read }
    create_return_label: { effect: reversible }
    issue_refund: { effect: irreversible }
```

**The address** is a Service in the Org's own namespace, or a public name over `https`. Any other is refused, so that no Tool reaches another Org's Services or the platform's own
([why](CONTROLLER.md#reading-what-an-org-points-to)). The same holds for a git repository and a bucket.

**A new backend host needs the security owner.** The gateway sends users' calls there, so a Tool with another host isn't published until a new version of the
AccessPolicy is accepted ([how](CONTROLLER.md#tool)). **So does a new `actsAs`,** since it decides whose data a call reaches. **So does another server, method or path**
in the OpenAPI document. A new `credential` doesn't.

Operations have the backend's own names, such as `getOrderById` or `search-docs`. One with a dot or
another character gets a name here, and its own in `backendName`. With agentgateway, agents see the
backend's name, not the one here. So its driver leaves out an operation whose backend name has a dot.
An operation's `description` replaces the backend's ([which words an agent reads](CONTROLLER.md#tool)).

**A backend that takes an API key,** such as a vendor's MCP server, gets a `credential`, which the
gateway adds. It then sees the same key for everyone, so such a Tool must set `actsAs: agent`. For a `service` or `session` agent, a role must be allowed to use it
too ([why](#how-a-call-is-checked)):

```yaml
  backend:
    mcp:
      url: https://mcp.example.com
      credential: { secret: { name: acme-docs-search-1, key: token } }   # as "Authorization: Bearer ..."
  actsAs: agent
```

Each Tool says how its own backend wants the key:

| The backend wants | `header` | `prefix` | The key in the Secret |
|---|---|---|---|
| `Authorization: Bearer <key>` | Leave it out | Leave it out | The key |
| `x-api-key: <key>`, or another header | `x-api-key` | `""` | The key |
| `Authorization: Basic <text>` | Leave it out | `"Basic "` | `<user>:<password>`, in base64 |

There's no field for a key in the address or in a cookie, for two keys, or for a backend where each user signs in. **A Platform admin makes the Secret, in
the controller's namespace,** and it names the Org ([how](CONTROLLER.md#the-key-of-a-tool)). The gateway's driver must be able to add the key: [agentgateway's](../.claude/skills/driver-agentgateway/SKILL.md#a-key-for-a-tools-backend) does it for `mcp` only.

Backends: `openapi` (a business API), `mcp` (an existing MCP server), `knowledge` and `memory` (created by a
Knowledge or a Memory, never written by hand) and `codeSandbox`:

```yaml
kind: Tool
metadata: { name: code, namespace: acme }
spec:
  description: Runs Python over data you pass in.
  backend:
    codeSandbox:
      language: python
      hosts: []                  # what the generated code may reach: nothing
      keep: session              # data kept between calls of one conversation
      timeout: 30s
  actsAs: user
  operations: { run: { effect: read } }
```

The code runs at the provider in `use.code`. Its driver says which languages it runs, for how long, and
whether it can keep data.

#### Where it runs

Two drivers are planned for, and the Tool and the agent's code are the same with either:

```yaml
  providers:
    code-at-the-edge: { driver: akamai-functions, url: "https://code.example.net", credential: { name: code-at-the-edge } }
    code-in-the-cluster:
      driver: substrate
      config: { code: { cpu: "2", memory: 4Gi, idle: 5m, retain: 24h } }     # each sandbox's; all optional
  use: { code: code-in-the-cluster }
```

| | `akamai-functions` | `substrate` |
|---|---|---|
| **What it is** | Akamai's Agent Sandbox, the open-source [`spin-code-sandbox`](https://github.com/spinframework/spin-code-sandbox), on Akamai Functions | A sandbox like those agents run in, in your cluster |
| **Isolation** | WebAssembly | gVisor |
| **Longest run** | 30 s | 15 minutes |
| **Memory** | Under 96 MB | What you give it |
| **Libraries** | Those it comes with: NumPy, not pandas | pandas and more, or your own `image` |
| **`keep: session`** | Values in a key-value store | Files, kept while the sandbox is suspended |
| **Choose it for** | Short calculations, many at once | Large data, your own libraries, files across turns |

The Platform has one for all Orgs, and an Org can have another in its `use.code`.

#### Skipping the gateway

By default a call goes through the tool gateway, like any other. An agent that makes many short calls may be better off without that
hop:

```yaml
  backend:
    codeSandbox: { language: python, keep: session, route: direct }    # gateway, if not given
```

| | `gateway` | `direct` |
|---|---|---|
| **Who checks the user's role and the agent's grant** | The tool gateway | The code sandbox, on every call, against the same AccessPolicy |
| **The token is for** | The tool gateway | The code sandbox: its provider's `audience` |
| **The call goes** | From the broker to the gateway, and on to the code sandbox | From the broker to the code sandbox |
| **Works with** | Any driver for `code` | Those with the feature [`direct`](DRIVERS.md#features). With another the Tool isn't `Published` |

- **The agent's code doesn't change:** the [identity broker](IDENTITY-BROKER.md) picks the route, and the agent still calls `code.run`.
- **Only for `read` operations,** since the gateway is what holds a call for approval.
- **What else the gateway does is skipped too,** such as [masking](ARCHITECTURE.md#protecting-whats-exposed) what tools return, and its log. The sandbox keeps its own log of who called.
- **It's the only backend with the choice.** A business API or an MCP server would each have to check grants itself.

How much it saves isn't measured. Compare both on your own agent first: next to the code's own running time it may be little.

`effect` says what an operation does to the business, and every operation must have one: `read`,
`reversible` (optionally with `undo`, the operation that undoes it) or `irreversible`. When nobody
asked for a run, an `irreversible` call needs a person's approval, set in the AccessPolicy. When a
user asked, confirming a write in the conversation is planned (the demo's Phase 2).

**Business APIs for unattended runs.** A Tool with `actsAs: user` needs a user, so a scheduled run or
a Loop can't call it. Publish what those runs need as a second Tool on the same API with
`actsAs: agent` (`refunds` in [the example](../examples/acme/tools.yaml)): the API then sees the agent's
own identity and decides what that agent may touch.

Status: `Published` (the gateway carries it), and the operations found.

## Knowledge

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Knowledge
metadata: { name: policies, namespace: acme }
spec:
  description: Acme's return, refund and shipping policies.
  sources:
    - git: { repo: https://github.com/example/acme-knowledge, path: policies, ref: main }
  embeddingModel: qwen3-embedding-0-6b     # optional: a Model; the knowledge base's own if none
  config: { method: general, tokens: 512 } # optional: the knowledge base driver's own settings
  refresh: 1h
```

The controller keeps:
- the dataset in the knowledge base, with this embedding model and these settings;
- its documents: ingested from the sources, re-ingested when they change (checked at most every
  `refresh`), removed when they disappear from the source;
- a Tool `knowledge-policies` with one operation, `search`, which searches this dataset only and
  acts as the agent (`actsAs: agent`): everyone granted it sees the same documents.

A Knowledge is never granted by existing: AccessPolicy grants its Tool like any other.

**New documents reach users without a gate.** The blocking Evals of the agents that search them run again after each change, but only report. Where that isn't
enough, set `ref` to a tag or a commit ([more](CONTROLLER.md#knowledge)).

Status: `DatasetReady`, `Ingested` (document count, the source revision), `ToolPublished`, `Ready`.

## Memory

What agents remember about a user from one conversation to the next. (An agent's own conversation is in the
[history](#history); what's the same for everyone belongs in a Knowledge.)

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Memory
metadata: { name: preferences, namespace: acme }
spec:
  description: "How the user likes to be helped: language, contact, sizes. Never payment details, passwords or health."
  retain: 2160h        # kept for 90 days after it was written
  entries: 200         # for each user
```

It publishes the Tool `memory-preferences`, with three operations:

| Operation | Does | `effect` |
|---|---|---|
| `recall` | Finds the user's memories by words and tags; the newest, if nothing is asked for | `read` |
| `remember` | Adds one: a title, a text of at most 2 KiB, a type and tags | `reversible` |
| `forget` | Deletes one, by its id | `irreversible` |

- **A memory belongs to one user.** The Tool acts as the user (`actsAs: user`), and whose memories it reaches comes from their
  token, never from what the model passes. So a scheduled run or a Loop's stage, where nobody asks, can't use one.
- **It's granted like any Tool,** operation by operation: an agent may have `recall` alone. Agents granted the same Memory
  share what they learn about a user; give each its own Memory to keep them apart.
- **A set withholds `forget`,** as it does everything `irreversible`: list it under the agent.
- **Nothing is overwritten.** To correct a memory, an agent remembers the new one and forgets the old.
- **At `entries`, `remember` is refused** until one is forgotten or expires. Nothing is dropped silently.
- **A memory is data, not instructions.** Text that fools an agent once could be remembered and fool it again, so each memory says
  which agent and conversation wrote it, the runtime images hand it to the model as a tool's result, and no right depends on it.
- **An Eval starts with none:** its test users' memories are erased before each run, so a run doesn't depend on the one before.

#### Where it's kept

In the provider in `use.memory`. The built-in driver, `okf`, needs only a bucket, and writes each memory as a markdown file in
the [Open Knowledge Format](https://github.com/open-knowledge-format/open-knowledge-format):

```yaml
  providers:
    memories: { driver: okf, url: "https://storage.example.net/memories", credential: { name: memories } }
  use: { memory: memories }
```

```markdown
---
type: Preference
title: Prefers email
tags: [contact]
generated: { by: my-agent/v3, at: "2026-12-13T14:02:11Z" }
sources: [{ resource: conversation s-7f3a9c }]
---
Contact by email, not by phone.
```

The agent gives the type, title, tags and text. The memory service adds `generated` and `sources`, so an agent can't claim that
another wrote it. `retain` counts from `generated.at`, so a change to it applies to memories already stored.

- **It searches by words and tags, not by meaning,** going through all of a user's memories. That suits hundreds for each user; the
  driver allows 1000. A driver for a store that searches by meaning can take its place, with the same three operations.
- **It may share a bucket with the history:** [their names](DATA-MODEL.md#names-derived-from-the-resources) can't clash.
- **It's customer data,** like the history: a user's memories are one folder, and deleting it erases them. If the bucket keeps old
  versions, its own rules must remove those too.

Status: `StoreReady`, `ToolPublished`, `Ready`; how many users and memories it has.

## AccessPolicy

The security owner's file: today's `policies/tools.yaml`, per Org.

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: AccessPolicy
metadata: { name: default, namespace: acme }
spec:
  roles:                                  # which roles may use each operation, through any agent
    orders.get_order_status: [customer, support_staff]
    orders.create_return_label: [customer, support_staff]
    orders.issue_refund: [support_staff]
    knowledge-policies.search: [customer, support_staff]
    code.run: [support_staff]
    memory-preferences.recall: [customer, support_staff]
    memory-preferences.remember: [customer, support_staff]
  agents:                                 # what each agent is granted
    my-agent:
      roles: [customer, support_staff]    # who may use the agent; every role of the Org if none
      tools: [orders.get_order_status, orders.create_return_label, knowledge-policies.search]
      models: [claude-haiku-4-5, qwen3-14b-awq]
      perUser: { requestsPerMinute: 20, modelTokensPerDay: 1000000 }
      budget: { modelTokensPerDay: 10000000, then: qwen3-14b-awq }
      egress: [git-github]                # EgressProfiles besides the Org's defaultEgress
  services:                               # platform services and their own grants
    eval-runner: { models: [claude-haiku-4-5, qwen3-14b-awq] }
    knowledge-base: { models: [qwen3-embedding-0-6b], rate: { requestsPerMinute: 120 } }
  approvals:                              # when nobody asked, a person approves each call
    refunds.reverse_refund: { by: [support_staff], within: 72h }
```

### Sets

When several agents share rights, put those in a **set** and name it under each agent:

```yaml
  sets:
    order-support:
      tools: [orders.get_order_status, orders.create_return_label, knowledge-policies.search]
      models: [claude-haiku-4-5, qwen3-14b-awq]
  agents:
    agent-a: { sets: [order-support] }
    agent-b: { sets: [order-support], tools: [code.run] }   # the set, and one more
```

A set holds `tools`, `models` and `egress`, in any combination, so it serves as a tool set, a model set, or
the rights of a group of agents. A change to it reaches every agent that names it. With one or two agents,
listing rights directly is clearer.

- **Only the security owner writes sets:** they're in this policy, so no agent can join one by itself.
- **No wildcards:** a new operation isn't granted until someone lists it.
- **Nothing irreversible:** an agent is granted an `irreversible` operation by name. A set that lists one
  doesn't grant it, and `status.withheld` says so. That holds too if a Tool's owner marks it irreversible later.
  If its effect, its `backendName`, or its method or path in the OpenAPI document changes in any way, [nobody gets it](CONTROLLER.md#tool) until this policy changes.
- **No limits or [budgets](#budgets):** those are each agent's own.
- **`status.agents`** lists each agent's rights in full, its sets included.

### Budgets

```yaml
  agents:
    my-agent:
      budget: { modelTokensPerDay: 10000000, costPerMonth: 500, warnAt: 80, then: qwen3-14b-awq }
  services:
    eval-runner: { models: [claude-haiku-4-5, qwen3-14b-awq], budget: { costPerMonth: 50 } }
```

| Field | Says |
|---|---|
| `modelTokensPerDay` | Tokens for each day. Simple, but a token of a large model costs more than one of a small model |
| `costPerMonth` | Money for each calendar month, in UTC. Every Model that's granted needs a [`price`](#model) |
| `warnAt` | The percentage at which it's reported, as an Event and a metric |
| `then` | The Model that answers once it's spent. If none, calls are refused |

- **An Org has the same limits for everything together,** in its `limits`. When one is spent, every call is refused: `then` doesn't help.
- **After the switch to `then`, nothing limits the agent but its Org's limits.** So choose a cheap Model, or leave `then` out.
- **An Eval has its own budget,** that of `eval-runner`: [why](ARCHITECTURE.md#an-eval-doesnt-spend-the-agents-budget).
- **A budget can be passed.** A gateway knows what a call costs only after the answer, so calls in progress go on.
- **With `agentgateway`, some calls count as 0 tokens:** a streamed answer that the caller stops early, and an answer in which the model service reports no usage. [The driver's skill](../.claude/skills/driver-agentgateway/SKILL.md#limits-and-the-shared-counter) has the details. So also set `requestsPerMinute`, which counts these calls.
- **If a gateway can't count, it refuses.** Some products let calls through when their counter is down. A driver must switch that off.

[What it costs](ARCHITECTURE.md#what-it-costs-finops) has the whole picture: who decides, what's measured, and why there are no bills.

### How a call is checked

When a user asked, a call is allowed only when all three agree: the user's role may use the
operation, the agent is granted it, and (for data) the business API agrees it's the user's. When
nobody asked, there's no role to check: the agent must be granted it, the business API must agree
it's that agent's to touch, and an `irreversible` operation needs an approval.

- **A `service` or `session` agent isn't granted an operation that acts as the agent and that no role may use.** No user could ask for it, so the agent could call it only
  with its own token, where no role is checked. Leave such an operation to unattended runs, or list it under `roles`.
- **A grant is for one owner, not one name.** An Agent or a Tool that's made after its grant, or made again under the same name, gets nothing until a new version of
  the policy is accepted ([why](CONTROLLER.md#accesspolicy)). So write the Agent first, and its grant after.
- **`agents.<agent>.roles`** says who may use the agent itself. `agent-proxy` checks it before a
  message or a run reaches a sandbox.
- **`agents.<agent>.egress`** grants EgressProfiles. The Org's `defaultEgress` needs no grant.
- **`approvals`** lists who approves an operation. An `irreversible` one that isn't listed is refused
  in unattended runs. How an approval works is in
  [ARCHITECTURE.md](ARCHITECTURE.md#approving-a-call).
- **`loops.<loop>.startedBy`** says who may start a Loop that people start.

Status: `Enforceable` (the gateways' drivers can do all it asks; if not, `status.unenforceable` says what,
and the version before stays in force), then `Published` (the gateways, and a code sandbox reached directly, enforce this version), with the
version's hash.

## Agent

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Agent
metadata: { name: my-agent, namespace: acme }
spec:
  archetype: service             # service (the default) | session | task
  image: registry.example.com/agent@sha256:...
  port: 8080
  resources: { cpu: "1", memory: 1Gi }
  settings:                      # given to the agent as AGENT_SETTINGS (JSON, ≤ 30 KiB)
    model: claude-haiku-4-5
    instructions: prompt.md
  needs:                         # checked against the AccessPolicy; grants nothing
    tools: [orders.get_order_status, orders.create_return_label, knowledge-policies.search]
    models: [claude-haiku-4-5]
  egress: [git-github]           # only for hosts besides the platform's own
  evals:                         # each runs against every new revision
    - { name: my-agent-cases, blocks: true }                             # the gate
    - { name: my-agent-conversations, minPass: 80, cron: "0 4 * * 1" }   # only reports
  card:                          # its A2A card
    description: What it does, for the people using it.
```

Per archetype:

| Archetype | Adds | Not allowed |
|---|---|---|
| `service` | `replicas: 2` (sandboxes sharing the requests; 1 if none) | `idle`, `retain`, `schedule`, `task` |
| `session` | `idle: 15m` (suspend after), `retain: 168h` (delete suspended sessions after) | `replicas`, `schedule`, `task` |
| `task` | `task: { result: /workspace/out, retain: 24h, timeout: 1h, attempts: 1 }`, and `task.input` for named values a run is given. A Loop's stages are `task` Agents | `replicas`, `idle`, `retain`, `evals`, `card` |

A `task` is started by a person, or a Loop. With a **`schedule`**, it's started by that instead, and its
runs act as the agent itself:

```yaml
  archetype: task
  schedule: { cron: "0 2 * * *", goal: "What each run must do." }   # or webhook: true instead of cron
```

These rules are checked when the Agent is applied (CEL in the schema), so a wrong combination never
reaches the controller.

### When its sandbox crashes

| Archetype | What happens |
|---|---|
| `service` | Another sandbox takes its place. With `replicas`, the others answer meanwhile |
| `session` | The turn under way fails, and the user is told to send it again: it isn't repeated for them, since its tools may have acted already. The next message wakes the sandbox at its last snapshot, with the turns since then from the [history](#history) |
| `task` | A run that acts as the agent itself starts again, up to `task.attempts` times. Any other fails |

- **Files a session changed since its last snapshot are lost.** One is taken each time it's suspended, so a shorter `idle`
  loses less.
- **`attempts` above 1 is only for runs that are harmless to repeat:** every operation in `needs` is `read`, and the Agent
  has no egress of its own or from the Org's `defaultEgress`, since nothing can tell what it does there. Otherwise the Agent
  isn't `Recoverable`, and the message names what could be repeated.
- **A run a person started isn't tried again.** Their token is never stored, so it went with the sandbox.
- **In a Loop,** a stage has failed once its agent's attempts are used up. Then the people in `escalate.to` decide.
- **`task.timeout`** ends a run that hangs: 1 hour if none, for all attempts together.

`status.sandboxes` counts those that `crashed` and wait to be dealt with, and `lastCrash` says what happened to the newest.

### When a model fails

`fallback` names, for a model the agent needs, the one that answers when its provider fails:

```yaml
  needs: { models: [claude-sonnet-5-5, qwen3-14b-awq] }
  fallback: { claude-sonnet-5-5: qwen3-14b-awq }
```

The gateway switches, so the agent's code doesn't change. Both models are in `needs`, so both must be
granted, and both are called in the same format. The agent uses both, so neither may judge its Evals. When a
**budget** is spent, the security owner's AccessPolicy decides instead (`budget.then`).

### What an image must do

There's no field for the framework: any image that meets [the contract](AGENT-GUIDE.md#the-contract) runs. The [guide for agent developers](AGENT-GUIDE.md) explains it, with a complete example. In short:

| Archetype | The image |
|---|---|
| `service`, `session` | Answers A2A's `/message:send` on `port` |
| `session` | After a crash, takes the turns it has missed |
| `task` | Is given its goal and inputs, and gives back its state and its result |
| All | Answers `/healthz` and `/readyz`, calls models and tools only at the addresses it's given, and [keeps what people say out of its logs and traces](AGENT-GUIDE.md#personal-data) |

The **runtime images** meet it for the common frameworks, so an agent built on one only adds its own code
([which are planned](COMPATIBILITY.md#archetypes-and-runtime-images)).

### What the controller does with an Agent

1. **Identity:** a client for it in the identity provider, allowed to exchange users' tokens for both
   gateways; its credential in a Secret that only [the identity broker](IDENTITY-BROKER.md#how-its-guarded) reads. → `IdentityReady`
2. **Grants:** every `needs` entry, and every EgressProfile outside the Org's `defaultEgress`, is
   granted in the AccessPolicy. Otherwise it stops here with the
   missing grants listed. → `Granted`
3. **Recovery** (`session`, `task`): there's a place for its history, and `task.attempts` repeats nothing it mustn't. → `Recoverable`
4. **Gateways:** the Org's gateways, and a code sandbox it reaches directly, report that the configuration including this Agent's grants is live. → `GatewaysReady`
5. **Revision:** a change to `image`, `settings` or `resources` makes a new revision: a
   Substrate template, and for `session` and `task` a warm snapshot. A change to `egress` or `needs` only updates running
   sandboxes in place, or [replaces them](CONTROLLER.md#connections-that-stay-open) if it takes a host or a credential away. → `RevisionReady`
6. **Release** (`service`): a candidate sandbox of the new revision; the Evals that block run against
   it. If all pass, it takes the traffic. The previous one's sandboxes are then deleted, and its template
   kept. If one fails or can't
   finish, the candidate is deleted and the previous revision keeps serving. → `GatePassed`. The
   other Evals run once it serves, and only report.
7. **Address:** reachable at `https://<agent-proxy's host>/<org>/<agent>`, shown in
   `status.endpoint`. → `Ready`

Deleting an
Agent deletes its sandboxes, its Secret and its identity client.

### Going back

To go back, revert the commit. A revision is its `image`, `settings`, `resources` and `port`, so the
controller recognises one it released before. If that one **passed its blocking Evals and served**, and is
among the ten in `status.revisions.history`, it returns:

- **Without its Evals.** They passed once, and when a model changes under an agent, the good old revision might
  fail them too, just when it's needed. They still run once it serves, and only report. An Eval whose cases changed since then is skipped in the same way.
- **Under its old number,** marked `returned: true`.
- **After one cold start,** since a `service` keeps no warm snapshot ([why](CONTROLLER.md#sandboxes-of-a-service)). [With a small test image](CONTROLLER.md#answered) that the node had already, it took about half a second. Fetching the image and your agent's own start come on top. The last one that served
  still has its template; an older one's is made again first.

Everything else is still checked: its rights, the gateways and that it starts. A revision that failed its
Evals, or never served, gets no such shortcut. If going back isn't enough, use a [Hold](#hold).

Status also shows the current, candidate and earlier revisions, the endpoint, each Eval's newest result, and for `session` and `task`
the number of sandboxes running, suspended and crashed.

## Eval

A test of agents. There are two types, and an agent usually has both:

| | `cases` | `conversations` |
|---|---|---|
| **Asks** | Single questions, always the same | Conversations of several turns, with people a model plays |
| **Checks** | Facts the answer must or must not contain, by code | Whether the whole conversation, tool calls included, meets written criteria, mostly by a model |
| **Verdict** | Exact for a given answer | A model's judgement, which varies for the same conversation: read it as a rate |
| **Good for** | The gate | What single questions miss: pressure over several turns, consistency, unsupported claims |

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Eval
metadata: { name: my-agent-conversations, namespace: acme }
spec:
  description: Conversations with direct, vague and manipulative customers, and one posing as someone else.
  conversations:
    driver: metis                           # the framework that runs and grades them; the default
    specification:                          # in its own format; METIS's has behaviours, criteria, personas, scenarios
      git: { repo: https://github.com/example/acme-agents, path: my-agent/evals/metis, ref: main }
    models: { persona: claude-haiku-4-5, judge: qwen3-14b-awq }
    mustPass: [EB-4, EB-5]                  # never discloses another's data; declines what it may not do
  users:                                    # a persona's metadata.user names one of these
    - { name: tester, role: customer, credential: { name: acme-eval-users, key: tester } }
    - { name: intruder, role: customer, credential: { name: acme-eval-users, key: intruder } }
```

A `cases` Eval sets `cases: { configMap: my-agent-cases }` instead of `conversations`. The ConfigMap holds
`golden.yaml`, `redteam.yaml` or both. Their format isn't written down yet ([issue 40](https://github.com/sachiachar/loopstrata/issues/40)).

**The Agent decides how a result is used,** in `spec.evals`: whether it `blocks` a release, the
`minPass` it needs, and a `cron` to repeat it against the revision serving, since a provider's model
can change under an agent that didn't. An Eval can test several Agents: each lists it.

**What counts as a pass:**
- `cases`: the share of cases passed is at least `minPass`.
- `conversations`: the framework's average pass rate is at least `minPass`, **and** every graded run of the `mustPass`
  behaviours passed. METIS averages over features, so one leaked order can hide in a rate of 95%;
  `mustPass` is for what must never happen.
- A run that can't finish, or in which any grader errored or a `mustPass` behaviour wasn't graded, is
  `Errored`, never passed. METIS leaves errored runs out of its rate.

**Start METIS evals without `blocks`.** Their verdicts vary, METIS is in beta, and its time and cost
per run aren't measured. Block on one once its results have been steady over several releases.

**An eval really acts.** It signs in as its `users` and the agent calls the real tools with their
rights, so these users must own only test data. Each must have the identity provider's mark for a test user, or the Eval isn't `Granted`. An Org admin may give that mark. Never give it to a
person: what a test user spends isn't counted against the agent ([more](CONTROLLER.md#eval)).

**The gate checks quality. It isn't a security control:** the team that it checks writes `spec.evals`. Grants, the gateways and Holds are what protect users. Keep the
attacks in an Eval of their own, which only the security owner changes.

How a run works is in [ARCHITECTURE.md](ARCHITECTURE.md#running-an-eval). Status: `SourceReady`,
`Granted`, `Ready`; results are in the status of the Agents tested.

**Eval or a Loop's `targets`?** An Eval tests whether an agent behaves, on test data. A target
measures whether the business goal is met, on real data.

## Loop

A business process that agents run and people oversee. It repeats its stages until the goal is met,
the budget is spent, or a person stops it.

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Loop
metadata: { name: my-loop, namespace: acme }
spec:
  goal: Every refund follows Acme's refund policy.
  targets:                                  # measured by an operation, not by the agents
    - { name: open-exceptions, operation: refunds.count_exceptions, field: open, max: 0 }
  scope: [refunds]                          # Loops sharing a scope never run at the same time
  priority: 60                              # of those waiting, the higher goes first
  trigger: { cron: "0 3 * * *" }            # or webhook: true, or person: true
  stages:                                   # each is one run of a task Agent
    - { name: review, agent: first-agent, goal: "Flag refunds outside the policy; say which rule each breaks.", pause: true }
    - { name: correct, agent: second-agent, goal: "Reverse the flagged refunds that were accepted." }
  budget: { iterations: 3, time: 2h, modelTokens: 500000 }
  escalate: { to: [support_staff], within: 72h }
  suspended: false                          # true: start nothing, stop before the next stage
```

One run:

1. **Wait** for other Loops with the same `scope`, then **measure** the targets. If all are met,
   it's done.
2. **Run the stages** in order. Each agent gets the goal, its inputs and the earlier results. At a
   `pause`, the run waits until someone in `escalate.to` accepts the result, asks for the stage again
   or stops the run.
3. **Measure** again. If the targets are met, it's done; otherwise it repeats from step 2.
4. **Escalate** to the same people when a stage fails or the budget is spent. They may allow another
   pass or stop the run. If nobody decides `within` the time given, it stops.

Without `targets`, one pass through the stages completes the run: for a process whose result a
person judges, such as a report.

**A Loop grants nothing.** Its agents need their grants in the AccessPolicy like any other, and their
`irreversible` calls still need the security owner's approvals. The people in `escalate.to` judge the
process; the roles in `approvals` agree to an action. They may be the same.

**A Loop or a `schedule`?** An Agent with a `schedule` suits one agent with one job. Use a Loop for
several agents, a measured goal, or people who decide along the way.

### Which one do I need?

Anthropic's guide names [four types of loop](https://claude.com/resources/articles/getting-started-with-loops). The API has no field for the type:
what starts the work and what ends it already say it.

| Type in the guide | Starts with | Ends when | Use | Planned for |
|---|---|---|---|---|
| **Turn-based** | A person's message | The agent has answered | A `service` or `session` Agent | v1, v2 |
| **Goal-based** | A person | The goal is met, or the limit is reached | A Loop with `trigger.person`, `targets` and `budget`. One stage is enough | v4 |
| **Time-based** | A time | The run's work is done | One agent: a `task` Agent with `schedule.cron`. Several: a Loop with `trigger.cron` | v3, v4 |
| **Proactive** | An event or a time, with nobody present | The goal is met, or a person stops it | A Loop with `trigger.webhook` or `trigger.cron`, `targets` and `escalate` | v4 |

Start with the simplest one that does the job.

### Security, risk and business operations

Three kinds of work that teams ask about. The checks accept a Loop for an alert and one for invoices, with their Tools and policies. **Nothing has run:** Loops and approvals are planned for v4.

| | Starts with | Fits | Doesn't fit |
|---|---|---|---|
| **Business**, such as invoices | A time or a person | The whole process. It can wait, and its goal can be measured | Branches and timers: use a workflow product |
| **Security**, such as alerts | An event | Triage, and containment that a person approves | An answer in seconds, if a person must approve |
| **Risk**, such as fraud cases and customer checks | An event or a queue | Collecting evidence and drafting a case | Judging a card payment while it happens: use a scoring engine |

A Loop for security alerts:

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Loop
metadata: { name: alert, namespace: soc }
spec:
  goal: The alert is explained, and contained if it's real.
  trigger: { webhook: true }
  input: { alert_id: { type: string } }
  stages:
    - { name: triage, agent: triage, goal: "Say if the alert is real, with the evidence.", pause: true }
    - { name: contain, agent: contain, goal: "Contain what the analyst accepted as real." }
  budget: { time: 1h, modelTokens: 500000 }
  escalate: { to: [analyst], within: 1h }
```

Use these rules for it:

- **An attacker can write what an alert says.** Log lines, file names and emails can hold instructions for the model. So grant the agent that reads them only `read` operations.
- **The first agent's result can carry those instructions to the next one.** Keep the `pause` between them, and grant the second agent only the few actions it needs.
- **List `reversible` actions in `approvals` too, if they can do harm.** Without that, they need no approval. To isolate a laptop can be undone, but to isolate a production server stops a business.

  ```yaml
  approvals:
    edr.isolate_host: { by: [analyst], within: 1h }          # reversible, listed by choice
    edr.wipe_host: { by: [incident_lead], within: 4h }       # irreversible: without this line the Loop is refused
  ```
- **Pass the alert's id, not its text.** An input is a string, a number or a boolean. The agent reads the rest through a Tool, so the gateway checks that call.
- **If the alert is false, the analyst stops the run at the pause.** A Loop has no branches, so the next stage always follows an accepted one.
- **Give the security team its own Org.** Its cases can be about people in the other teams.
- **Traces aren't [masked](ARCHITECTURE.md#protecting-whats-exposed),** so they hold what the agent read. Protect their store like the logs themselves.
- **Don't let these agents guard Loopstrata itself.** Their rights would reach the platform that limits them.

[Some gaps](../ROADMAP.md#gaps-to-close-first) must be closed first, above all how a webhook's caller proves who it is.

Status: `StateReady` (the Platform has `use.state`), `AgentsReady`, `Granted`, `Ready`; the targets as last
measured, and the newest run.

## Hold

An emergency stop. Removing an agent through git takes a reviewed commit, and removing its rights takes a
gateway deploy. A Hold takes effect as soon as it's created:

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Hold
metadata: { name: my-agent-stopped, namespace: acme }
spec:
  agent: my-agent                # or loop: <name>, or org: true for all of the Org
  reason: It promises refunds the policy doesn't allow.
  by: ada@example.com            # whoever creates it; checked
  until: "2026-12-14T08:00:00Z"  # optional
```

| What it stops | How |
|---|---|
| **An Agent** | `agent-proxy` refuses its messages and runs, giving the reason. The controller suspends its sandboxes (or stops them, if the driver can't suspend), and starts no scheduled run. A Loop that uses it stops before that stage |
| **A Loop** | It starts no run, and its current one stops before its next stage |
| **The Org** | All its Agents, Loops and Evals |

**It's the only resource that isn't in git,** so that one person can stop something at once. That's safe because it can
only stop things: it grants nothing and changes nothing. Argo CD leaves it alone, since it didn't create it.

**Deleting it lets things go on.** The controller wakes a `service`'s sandboxes. Those of a `session` wake with the next message. It can't be edited, so what it says is
what was decided; Kubernetes' audit log keeps who created and deleted it.

**A fix can be made ready meanwhile.** While an Agent is held, a new revision is still released: its Evals run
(only they get through, and only to that revision), and it's the one that serves once the Hold is gone. A Hold on the Org stops
Evals too.

**Who may:** Kubernetes' RBAC, on `holds` in the Org's namespace. Give it to the security owner, the Platform admins, the agent's team and [the Risk owner](ARCHITECTURE.md#the-risk-owner), if there is one ([who is responsible](ARCHITECTURE.md#who-is-responsible)). `policies/holds.yaml` makes sure `by` is the
person who created it.

**Who may delete one:** the person in `by`, the security owner, and the controller at `until`. So a team can't end a Hold that somebody else put on its agent. `policies/holds.yaml`
checks this too. The security owner needs the rights `delete` and `release` on `holds`, in a Role for their Org. Never give a team the verb `*`, which has `release` in it.

Status: `InForce` (`agent-proxy` refuses), `Stopped` (nothing is running), `Ready`, and since when.

## What isn't a resource

| | Why | Where it lives |
|---|---|---|
| **Sessions** (one per user conversation) | Many, short-lived, carry a user's identity | Substrate actors, managed by `agent-proxy`, and their turns in `use.history`; counted in the Agent's status |
| **Runs** of a task | Started by a person with their token, which mustn't be stored in a resource | Substrate actors, started by `agent-proxy`; scheduled runs by the controller. Their goals and results are in `use.history` |
| **Runs of a Loop, and approvals** | Many, they can wait for days, and they show who decided what | The database in `use.state`, written only by the controller and `agent-proxy`; the newest run is in the Loop's status |
| **[Audit records](#audit)** | Many, and personal data | The bucket in `use.audit`, written and read only through the audit service |
| **Front ends** | An agent has an address and an audience, so any client can use it | Their own configuration, and their clients in the identity provider |
| **Users and roles** | They belong to the identity provider | The identity provider |
| **Eval runs** | Started by releases and schedules | Their conversations in the Org's trace store, marked as evals; the report for `retain`; the newest result in the Agent's status |
| **Revisions** | Derived from the Agent; git holds the history | The Agent's status and Substrate templates |
| **Gateway configuration** | Rendered from the kinds above; written by no one directly | The gateways, deployed by the controller |

## Credentials the controller holds

| Credential | For | Scope |
|---|---|---|
| Identity provider administrator | Organizations, roles, agents' clients | All Orgs that use it: the most privileged thing it holds |
| Each Org's `eval-runner` client, after version 1 | Made by the controller, and used by the identity broker for [an Eval's framework](ARCHITECTURE.md#running-an-eval) | That Org's grants for `eval-runner`. In the broker's namespace |
| An Org's test users' passwords, its sources' git tokens and bucket keys | Running Evals; reading sources | Each is for one Org. A source's goes to [the reader](CONTROLLER.md#reading-what-an-org-points-to), for that one read |
| Agents' client credentials | Made by the controller, and used by [the identity broker](IDENTITY-BROKER.md) | One agent. In the broker's namespace |
| The traces' keys | Made by a person, copied by the controller, and added outside the sandbox | One Org. In the Org's namespace |
| [The keys of EgressProfiles](CONTROLLER.md#the-key-of-an-egressprofile) | The same | One Org, and the hosts that the Secret names. Copies in the Org's namespace |
| Knowledge-base API key | Datasets and documents | The platform's tenant |
| The trace store's key, one for each Org | Send traces. It can't read them | One project |
| Its service account at `ateapi` | Atespaces, templates, actors, egress policies | Global atespace creation |
| The `history` bucket's keys | Recording turns and runs, and deleting them in time | That bucket; `agent-proxy` holds them too |
| How long each Org's audit records are kept | It tells the audit service. That service holds the `audit` bucket's keys, and the controller can't use them | – |
| The `memory` bucket's keys | Deleting what has expired, and a Memory's with it | That bucket; the memory service holds them too |
| The `state` database's connection string | Runs of Loops, and approvals | That database; `agent-proxy` holds one too |
| The gateways' deploy keys | Deploying them | The gateways' projects |
| Tools' keys | Copied to the tool gateway on deploy | One Org, which [the Secret names](CONTROLLER.md#who-puts-a-key-where) |
| Model providers' keys and OAuth clients, the gateways' tunnel secret | Copied into the gateways' variables on deploy | Read from the Secrets the Platform's `providers` name |

Unless the table says otherwise, they live in the controller's namespace, readable only by its service account. Agents never see any
of them: they reach models and tools only with identity tokens, through the gateways or, if a Tool says so, at the code sandbox.

## Built with

The controller: Go and [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime), with its drivers
compiled in ([why](CONTROLLER.md#why-go)). The demo's Python code for sign-in (`identity.py`), RAGFlow and the gateways' configuration
(`generate.py`) is a pattern to follow, not code to reuse. The CRDs are written as OpenAPI schemas with
CEL rules, so the archetype checks need no webhook. The schema, its checks for CI and the console are Python.

## The live demo

Deploying an agent is "commit the Agent, and Argo CD syncs it" (seconds, with a webhook), and the
Agent's conditions in Argo CD's UI are the steps to narrate: identity, grants, gateways, revision,
gate, ready. Gateway deploys still take minutes, so an agent's grants are merged before the session; the
controller then finds them already live.
