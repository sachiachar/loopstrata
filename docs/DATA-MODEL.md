<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The data model

How Loopstrata's twelve kinds relate, the types they share, the names derived from them, and how
each reference is checked. Every field is in [REFERENCE.md](REFERENCE.md); what each kind is for
is in [API.md](API.md). The schema's one source is [src/schema/model.py](../src/schema/model.py), which
generates the CRDs ([crds/](../crds/)) and REFERENCE.md.

## The entities and their relationships

The twelve kinds on one page are in [API.md](API.md#the-kinds-at-a-glance). Here they are in three parts, with
their main fields. A box without fields is described in another part.

### The platform and its customers

```mermaid
erDiagram
    Platform ||--|{ Provider : lists
    Provider ||--o{ Model : serves
    Provider }o--o{ Org : "may be its own"

    Platform {
        name name "always default"
        map providers
        map use "which provider for what"
        string currency
    }
    Provider {
        name name "its key in the Platform"
        driver driver "an open name"
        url url
        secret credential
        object config "the driver's own"
    }
    Model {
        name name
        name provider
        string upstream "its name there"
        string api "the format"
        object price "for a million tokens"
    }
    Org {
        name name "also its namespace"
        list roles
        list defaultEgress
        map use "providers of its own"
        object traces "its own trace store"
        object limits
    }
```

An Org contains its Tools, Knowledge, Memories, Agents, Evals and Loops, and one AccessPolicy.

### What an agent may do

```mermaid
erDiagram
    AccessPolicy ||--o{ Grant : "has, per agent or service"
    AccessPolicy ||--o{ Approval : requires
    AccessPolicy ||--o{ Set : "shares rights in"
    Grant }o--o{ Set : includes
    Agent ||--o| Grant : "is given"
    Grant }o--o{ EgressProfile : allows
    Grant }o--o{ Model : allows
    Grant }o--o{ Operation : allows
    Approval ||--|| Operation : guards
    Tool ||--|{ Operation : offers
    Knowledge ||--|| Tool : publishes
    Memory ||--|| Tool : publishes

    AccessPolicy {
        name name "always default"
        map roles "operation to roles"
        map sets "name to shared rights"
        map agents "agent to grant"
        map services "service to grant"
        map approvals "operation to approvers"
        map loops "loop to who may start it"
    }
    Agent {
        name name
        enum archetype "service, session, task"
        image image "by digest"
        object needs "tools, models"
        map fallback "model to model"
        list egress
        object schedule "task only"
        list evals
    }
    Set {
        list tools "none irreversible"
        list models
        list egress
    }
    Grant {
        list sets
        list roles "who may use the agent"
        list tools
        list models
        list egress
        object perUser "limits"
        object budget
    }
    EgressProfile {
        name name
        list rules "hosts, credential"
        bool internal
    }
    Tool {
        name name
        enum backend "openapi, mcp, knowledge, memory, codeSandbox"
        enum actsAs "user, agent"
        map operations
    }
    Operation {
        name name
        enum effect "read, reversible, irreversible"
        name undo
    }
    Knowledge {
        name name
        list sources "git or bucket"
        name embeddingModel
        object config "the driver's own"
    }
    Memory {
        name name
        string description "what belongs in it"
        duration retain
        int entries "for each user"
    }
```

An Agent's `needs` and `egress` name the same operations, Models and EgressProfiles as its grant. They give
it nothing: the controller checks that the grant covers them.

### How agents are tested, and run as a process

```mermaid
erDiagram
    Loop ||--|{ Stage : "runs in order"
    Stage }o--|| Agent : "is a run of"
    Agent }o--o{ Eval : "is tested by"
    Loop }o--o{ Operation : "is measured by"
    Eval }o--o{ Model : "plays and judges with"
    Hold }o--o| Agent : "may stop"
    Hold }o--o| Loop : "may stop"

    Loop {
        name name
        string goal
        list targets "operation, min or max"
        enum trigger "cron, webhook, person"
        list scope "with a priority"
        object budget
        object escalate "roles, within"
        bool suspended
    }
    Stage {
        name name
        name agent
        string goal
        bool pause
    }
    Eval {
        name name
        enum type "cases, conversations"
        list users "test users"
        duration timeout
    }
    Hold {
        name agent "or loop, or org"
        string reason
        string by "who created it"
        time until
    }
```

`Provider`, `Operation`, `Set`, `Grant`, `Approval` and `Stage` aren't kinds. A provider is one entry of the
Platform's `providers`. An operation is one entry of a Tool's
`operations`, named `<tool>.<operation>`. A grant is one entry of an AccessPolicy's `agents` or
`services`, a set one of its `sets`, and an approval one of its `approvals`. A stage is one entry of a Loop's `stages`.

**Scope.** Platform, Org, EgressProfile and Model are cluster-wide, shared by every
Org. Tool, Knowledge, Memory, AccessPolicy, Agent, Eval, Loop and Hold are namespaced: their namespace is their
Org, and they refer only to each other within it, or to cluster-wide kinds. [Decision 0018](decisions/0018-namespace-is-the-org.md)
says why.

## Rights, approvals and pauses

Three things decide whether something happens, each with its own owner:

| | Question | Set in | By | Enforced by |
|---|---|---|---|---|
| **Grant** | May this agent do it at all? | AccessPolicy `agents` | Security owner | The gateways, on every call; the code sandbox, for a Tool with `route: direct` |
| **Approval** | Must a person agree to this call first? | AccessPolicy `approvals` | Security owner | The MCP Gateway, on every call |
| **Pause** | Must a person accept this stage's result before the next? | Loop `stages[].pause` | Process owner | The controller |

A Loop grants nothing and can't remove an approval; a pause only adds a check.

What a call needs depends on whether a person asked for it:

| | Someone asked (`service`, `session`, a task they started) | Nobody asked (an Agent with a `schedule`, a Loop's stage) |
|---|---|---|
| **Tools it can use** | Any it's granted. A `service` or `session` isn't granted one that acts as the agent and that no role may use | Only those with `actsAs: agent` |
| **Role** | The user's role may use the operation | Not checked: there's no user |
| **Grant** | The agent is granted it | The agent is granted it |
| **`irreversible` operations** | The user asked for it | Each call needs an approval; refused if `approvals` doesn't list the operation |
| **Whose data** | The business API checks the user | The business API checks the agent |

A run of a Loop counts as "nobody asked" even when a person started it: it can wait for days, longer
than their token lasts. An operation missing from `roles` can't be used for any user, so a Tool meant
only for unattended runs is left out of it.

## Common types

| Type | Form | Used for |
|---|---|---|
| name | DNS label: `^[a-z]([-a-z0-9]*[a-z0-9])?$`, ≤ 63 characters | Every resource's name, and every reference to one |
| role | Letters, digits and `. _ : / -`, as the identity provider has it | Org roles, AccessPolicy roles |
| operation | `<tool>.<operation>`: a Tool's name, a dot, the operation (letters, digits, `_`, `-`). Models see `<tool>_<operation>`, at most 64 characters | Needs and grants |
| duration | Go duration: `30s`, `15m`, `168h` (no days: CEL compares them with `duration()`) | Idle times, retention, refresh, batching |
| quantity | Kubernetes quantity: `500m`, `2`, `1Gi` | Sandbox limits |
| image@digest | `<registry>/<repo>@sha256:<64 hex>` | Agent images: never a tag |
| driver | `<name>`, or `<domain>/<name>` for one made elsewhere | A provider's driver, an Eval's framework. Never a fixed list |
| config | Free-form, checked against the schema the driver publishes | A provider's settings; a Knowledge's |
| secret reference | `{ name, key }` | One value, in the controller's namespace, [for one Org](CONTROLLER.md#who-puts-a-key-where): a git token, a backend's key. In an EgressProfile, `name` may contain `{agent}` |
| credential | `{ name }`, a whole Secret | What a driver signs in with, in the controller's namespace. The driver says which keys it holds |
| input | `{ type, description }` by snake_case name; `string`, `number` or `boolean` | What a run of a task or a Loop is given |
| condition | Kubernetes' `metav1.Condition` | Every kind's status |

**Limits.** Every list holds at most 256 items and every map at most 512 keys, unless the reference
gives a smaller number. Kubernetes needs these bounds to accept CEL rules.

## Names derived from the resources

The controller derives these names, so it never stores a mapping:

| Name | From | Example |
|---|---|---|
| Namespace, and the Org's place at each provider | The Org's name; `status.scopes` has what each provider calls it | `acme` |
| Its atespace, on Substrate | `<org>-<first 8 characters of the Org's uid>`, since [a name mustn't be used twice](CONTROLLER.md#org): `status.scopes.sandboxes` | `acme-3f9c21ab` |
| An agent's identity client | The driver chooses its id and audience: `status.identityClient`, `status.audience`. Keycloak's uses `agent-<org>--<agent>-<first 8 characters of the Agent's uid>`, so an Agent that's made again gets another | `agent-acme--my-agent-5d20fe91` |
| After version 1: an Org's client for the models that [an Eval's framework](ARCHITECTURE.md#running-an-eval) calls, and its Secret in the broker's namespace | `service-<org>--eval-runner` | `service-acme--eval-runner` |
| Its client credential's Secret | `<org>--<agent>`, in [the broker's namespace](IDENTITY-BROKER.md#how-its-guarded) | `acme--my-agent` |
| Its endpoint | `https://<agent-proxy's host>/<org>/<agent>` | `https://agents.example.net/acme/my-agent` |
| A Knowledge's Tool, and its operation | `knowledge-<name>`, operation `search` | `knowledge-policies.search` |
| A Memory's Tool, and its operations | `memory-<name>`, operations `recall`, `remember` and `forget` | `memory-preferences.recall` |
| A revision's template | `<agent>--v<revision>-<6 characters of the hash of the platform's part>`: `status.revisions.current.template` | `my-agent--v3-a1b2c3` |
| A revision's sandbox | Its template's name, and `-<n>` from the second replica, or after [a replacement](CONTROLLER.md#connections-that-stay-open) | `my-agent--v3-a1b2c3`, `my-agent--v3-a1b2c3-2` |
| A session's sandbox | `<agent>--s-<hash of user and session>` | `my-agent--s-7f3a9c` |
| A run's sandbox | `<agent>--t-<run id>` | `my-agent--t-01jf2k` |
| A sandbox for generated code, on Substrate | `code--c-<hash of Tool, user, agent and conversation>` | `code--c-5d20fe` |
| A session's history, in the bucket | `<org>/<agent>/u-<hash of user>/s-<hash of user and session>/<turn>-message.json`, and `-reply.json` | `acme/my-agent/u-91bc2e/s-7f3a9c/000012-reply.json` |
| A run's history | `<org>/<agent>/t-<run id>/` | `acme/my-agent/t-01jf2k/` |
| An audit record | `<org>/<date>/<agent>/<trace's id>/<number>-<message, reply, model or tool>.json`, in a bucket of its own. The user is in it as a keyed hash, to find them by | `acme/2026-12-16/my-agent/4bf92f35/000002-tool.json` |
| A memory, in the bucket | `_memory/<org>/<memory>/u-<hash of user>/<id>.md` | `_memory/acme/preferences/u-91bc2e/01jf3v.md` |
| An eval run's sandbox | `<agent>--e-<run id>`, for the Agent tested | `my-agent--e-01jf2m` |
| A Loop's webhook | `https://<agent-proxy's host>/trigger/<org>/loops/<loop>` | `https://agents.example.net/trigger/acme/loops/my-loop` |

A user's conversations with an agent are one folder, so erasing them is deleting it. The hashes keep names and addresses out of
the bucket's listing; they're keyed, since a plain hash of an email address is easily guessed.

What a Memory holds about a user is one folder too, and a bundle in the Open Knowledge Format. Its `index.md` gives the format's version and no
list, which would have to change with every memory. A memory has a new id each time and its file is never changed, so no two
writes can meet. `_memory` keeps it apart from a history in the same bucket: no Org's name starts with `_`.

The name limits come from these: an Org's name is at most 25 characters and an Agent's at most 30, so
`agent-<org>--<agent>` stays within 63, and within 72 with the part of the uid. Neither may contain `--`, so no two agents share a client:
with a single hyphen, agent `a-b` of Org `c` and agent `a` of Org `b-c` would. A Knowledge's name is at most 47 and a Memory's 48, so
`knowledge-<name>_search` and `memory-<name>_remember` stay within the 64 characters model APIs take.

A Tool that somebody writes can have the name of a Knowledge's or a Memory's Tool. The checks then ignore its operations: only those of the Knowledge or the Memory count.
They also report the Tool: it isn't `Published`, with the reason `NameTaken`. It needs another name.
The controller's own Tool isn't reported, because its `backend` names that Knowledge or Memory. The checks read only the `backend`, and not who wrote the Tool.

## How references are checked

Three layers, each catching what the one before can't:

| Layer | When | Checks | On failure |
|---|---|---|---|
| **Schema** | When applied, by the API server | Types, patterns, required fields, enums, sizes | Refused |
| **CEL rules** | When applied, by the API server | Consistency within one resource: an archetype's fields, exactly one backend, no wildcard host with a credential, one trigger, `use` naming a listed provider | Refused, with the rule's message |
| **The controller** | While reconciling | The drivers: each is installed, its `config` is valid and it can enforce what's asked. References between resources: every name points at something, and every need is granted | Accepted, and a condition says what's missing |

References between resources aren't refused when applied, because Argo CD applies a commit's
resources in no guaranteed order. An Agent applied before its AccessPolicy would otherwise fail.
It waits instead, with `Granted` false and the missing grants listed in `status.missingGrants`.

| Reference | From | To | Missing means |
|---|---|---|---|
| `spec.providers.*.driver` | Platform | An installed driver | Platform not `DriversFound` |
| `spec.providers.*.config` | Platform | The driver's schema | Platform not `ConfigValid` |
| `spec.use` | Platform, Org | A provider whose driver serves that part | Platform refused by a rule, or not `DriversFound`; Org not `Ready` |
| What a resource needs of a driver | AccessPolicy, Tool, Agent, Model | The driver's [features](DRIVERS.md#features) | AccessPolicy not `Enforceable`; Tool not `Published`; Agent not `RevisionReady`; Model not `Available` |
| `spec.defaultEgress[]`, `spec.egress[]` | Org, Agent | EgressProfile | Org not `Ready`; Agent not `RevisionReady` |
| `spec.backend.openapi.url`, `.mcp.url` | Tool | A Service in the Org's own namespace, or a public name over `https` | Tool not `OperationsFound` |
| `git.repo`, `bucket.url` | Knowledge, Eval | The same | Knowledge not `Ingested`; Eval not `SourceReady` |
| `spec.provider` | Model | A provider that serves models | Model not `Available` |
| `spec.embeddingModel` | Knowledge | An embedding Model, granted to the service `knowledge-base` | Knowledge not `DatasetReady` |
| A Memory | Memory | The `use.memory` and `use.tools` of the Org or the Platform | Memory not `StoreReady`, or not `ToolPublished` |
| `spec.entries` | Memory | At most what the driver keeps for a user | Memory not `StoreReady` |
| `metadata.name` | Tool | Not the name of a Tool that a Knowledge or a Memory of the Org publishes | Tool not `Published` |
| `spec.backend.codeSandbox.route: direct` | Tool | A code driver with the feature `direct`, that takes the Org's tokens | Tool not `Published` |
| `spec.fallback` | Agent | Models in its `needs`, both called in the same format | Agent refused by a rule, or not `GatewaysReady` |
| `spec.roles` keys, grants' `tools[]` | AccessPolicy | Operations of the Org's Tools, Knowledge and Memories | Listed in `status.unknown`; the rest is published |
| `spec.roles` values | AccessPolicy | The Org's `roles` | Listed in `status.unknown` |
| `spec.agents[].sets[]` | AccessPolicy | The same policy's `sets` | Refused by a rule |
| `spec.sets[].tools[]` | AccessPolicy | Operations that aren't `irreversible` | Not granted by the set; listed in `status.withheld` |
| `spec.agents` keys | AccessPolicy | The Org's Agents | Listed in `status.unknown` |
| A budget's `then` | AccessPolicy | A Model that the agent or the service is granted, also by a set | Refused by a rule; listed in `status.unknown` for an agent with `sets` |
| An Org's `limits.agents` | Org | At most so many Agents | The newest Agents not `Granted` ([how](CONTROLLER.md#the-limit-of-agents)) |
| `metadata.namespace` | Tool, Knowledge, Memory, Agent, Eval, Loop | An Org | The first condition of the resource is `False`, and nothing is made for it |
| A budget's or a limit's `costPerMonth` | AccessPolicy, Org | A `price` in each Model granted | AccessPolicy not `Enforceable` |
| `spec.approvals`, `spec.loops` | AccessPolicy | Operations, Loops and the Org's `roles` | Listed in `status.unknown` |
| `spec.needs.tools[]`, `.models[]` | Agent | The AccessPolicy's grant for it | Agent not `Granted`; `status.missingGrants` |
| `spec.egress[]` | Agent | The AccessPolicy's grant for it, or the Org's `defaultEgress` | Agent not `Granted`; `status.missingGrants` |
| `spec.rules[]` hosts, with `internal: true` | EgressProfile | Services of the Org whose Agent uses it | That Agent not `Granted` |
| `spec.audit` | Org | The `use.audit` of the Org or the Platform, which isn't its `use.history` | Org not `AuditReady`: `agent-proxy` refuses its requests |
| `spec.audit.readers[]` | Org | The same Org's `roles` | Refused by a rule |
| A `session` or `task` Agent | Agent | The `use.history` of the Org or the Platform | Agent not `Recoverable` |
| `spec.task.attempts` above 1 | Agent | `needs.tools` that are all `read`; no `egress`, its own or the Org's `defaultEgress` | Agent not `Recoverable` |
| `spec.stages[].agent` | Loop | A `task` Agent without a `schedule`, that declares no input the Loop lacks | Loop not `AgentsReady`; `status.missing` |
| `spec.targets[].operation` | Loop | A `read` operation with `actsAs: agent`, granted to the service `loop-runner` | Loop not `Granted`; `status.missing` |
| `spec.escalate.to[]` | Loop | The Org's `roles` | Loop not `Granted`; `status.missing` |
| `spec.trigger.person` | Loop | An entry for the Loop in the AccessPolicy's `loops` | Loop not `Granted`; `status.missing` |
| A Loop | Loop | The Platform's `use.state` | Loop not `StateReady` |
| `spec.evals[].name` | Agent | Eval, whose judge the Agent doesn't need and whose users' roles may use it | Agent not `GatePassed` if it blocks; otherwise its result is `Errored` |
| `spec.cases.configMap`, `spec.conversations.specification` | Eval | A ConfigMap in the Org's namespace; a folder in git | Eval not `SourceReady` |
| `spec.conversations.models` | Eval | Models in a format the framework speaks, granted to the service `eval-runner` | Eval not `Granted` |
| `spec.conversations.driver` | Eval | An installed eval driver, that can read the Org's `traces` | Eval not `Ready` |
| `spec.users[].role` | Eval | The Org's `roles` | Eval not `Granted` |
| `spec.agent`, `spec.loop` | Hold | An Agent or Loop of the Org | Nothing to stop yet: Hold not `Stopped`. It applies as soon as there is one |
| `spec.backend.knowledge.name`, `spec.backend.memory.name` | Tool | Knowledge, Memory | Set by the controller only |

Two more checks apply to an Agent with a `schedule` (not `Granted` if they fail) and to a Loop's stages (the
Loop isn't `Granted`): every tool needed has `actsAs: agent`, and every `irreversible` one has an
entry in `approvals`.

`src/schema/references.py` has the reference checks. The same checks in Go are ready for the controller, [kept in step by shared cases](CONTROLLER.md#one-set-of-rules-in-two-languages). `generate.py` runs them over the examples, so they're
consistent too; the tests run them over the agents, Evals and Loop in `tests/fixtures/`.
It also refuses fields the schema doesn't have, which the API server would drop or refuse, depending on
how they're applied.

## Status

Every kind's status has `observedGeneration` and `conditions`. The conditions are listed in the
order the controller works through them, and `Ready` sums them up: it's true when the others are.
Each kind's conditions are in [REFERENCE.md](REFERENCE.md). Other status fields report what the
controller found or made: a gateway's live configuration, a Knowledge's document count, an Agent's
revisions and sandboxes, a Loop's targets as last measured and its newest run. An unmet target doesn't
make a Loop less `Ready`: `Ready` says it can run, `status.targets` whether it's achieving its goal.

## Changes and deletion

**Changes to an Agent** fall into two kinds:
- **A new revision:** a change to `image`, `settings`, `resources` or `port`. It gets a
  new template, a warm snapshot (not for `service`, [which starts cold](CONTROLLER.md#sandboxes-of-a-service)), and for `service` a candidate that must pass the Evals that block.
  Going back to a revision that passed and served isn't a new one: it returns under its old number,
  without its Evals ([API.md](API.md#going-back)).
- **Applied in place:** a change to `egress`, `needs`, `fallback`, `replicas`, `idle`, `retain`, `task`, `schedule`, `evals` or `card`.
  If a host or a credential is taken away, the sandboxes are [replaced](CONTROLLER.md#connections-that-stay-open), without a new revision.

**Changes to an Eval** don't run it again by themselves: the next revision or its `cron` does.

**Changes to a Loop** apply from its next run; the current one finishes with the Loop it started
with. `suspended` is the exception: it stops the current run before its next stage.

**Deletion.** Every kind has a finalizer, so the controller undoes what it made before the resource
goes. Where something still depends on it, the finalizer holds the deletion, and the resource
stays (marked for deletion, with a condition saying why) until the dependants are gone.
So far only [an AccessPolicy, an Agent, a Tool and an Org](CONTROLLER.md#deleting-and-cleaning-up) have one:

| Deleting | Held while | Undoes |
|---|---|---|
| Org | It has an AccessPolicy, Tools, Knowledge, Memories, Agents, Evals, Holds or Loops. Or a gateway still has it, or its namespace has [a customer's own Services](CONTROLLER.md#deleting-and-cleaning-up) | Its namespace, its atespace, and its place at the identity provider with its users, but not [its project in Langfuse](CONTROLLER.md#the-key-for-traces). Its [audit records](ARCHITECTURE.md#the-audit-record) stay until their time is over |
| A provider, from the Platform | An Org or a Model names it (it stays in `status.providers`, with why) | Nothing: a deployed gateway stays, unmanaged |
| EgressProfile | An Agent uses it | Nothing |
| Model | — (the AccessPolicy reports it in `unknown`; Agents needing it lose `Granted`) | Its routes, on the next gateway deploy |
| Tool | A gateway still has it. Once it's gone, the AccessPolicy reports it in `unknown`, and Agents needing it lose `Granted` | Its routes, and the copies of its document |
| Knowledge | — | Its dataset and its Tool |
| Memory | An Agent needs it: what people told their agents mustn't vanish unnoticed | Its Tool, and every user's memories in it |
| AccessPolicy | A gateway still gives an Agent something | Every grant: agents of the Org lose `Granted` |
| Agent | — | Its sandboxes, its history, its identity client and the client's Secret. Loops that use it lose `AgentsReady` |
| Eval | An Agent lists it: a gate mustn't vanish unnoticed | Its reports |
| Hold | — | Nothing: what it stopped goes on |
| Loop | — | Its current run, before the next stage; its records are kept as long as the `state` driver's `config` says |

**A name that's used again gives nothing back.** An Org or an Agent that's deleted and made again under the same name is a new one. [The owner mark](CONTROLLER.md#the-owner-mark) keeps it from what the first one left
behind. Histories and memories are in folders named after the Org, so their drivers need the same before they're built.

## Left out, on purpose

| | Why not yet |
|---|---|
| **A memory that isn't one user's** | What an agent learns from one person could reach another, or let one mislead it about everyone. What's true for all belongs in a Knowledge, where a person reviews it. For runs nobody asks for it would be safer, but no case has asked for it |
| **Erasing a user everywhere** | Their history and memories are one folder for each agent and each Memory. An audit record may have to stay, by law. Deleting them all at once needs a command, and a record that it was done |
| **Trying a run again that writes** | It needs a key on every write that the business API refuses the second time. Only approved calls carry one today |
| **Sets shared by several Orgs** | An AccessPolicy's `sets` belong to one Org. Sharing them needs an owner above the Orgs, and no case has asked for it |
| **Autonomy levels** on a Loop | Pauses and approvals say the same thing one step at a time. Levels are a shorthand worth having once several Loops differ in how far they're trusted |
| **Loops that delegate to other Loops** | No application needs it. Until then a Loop escalates to people |
| **A model that judges a Loop's goal** | A target is a number from an operation, so the agents' own words can't meet it. A model's judgement is weaker proof, and no case has asked for it. Until then a stage can review the work, and a `pause` lets a person decide |
| **Stages that run at the same time**, such as one for each bug report | Stages are a fixed list, run in order, so a person can follow a run and its budget. No case has asked for more |
| **Agents calling agents** | A Loop's stages cover a fixed order of work. Free calls between agents need their own grants and a rule for whose identity passes through |
| **Approval by a rule**, with some sampled for a person | A person decides each one first. Their recorded decisions are what a rule could be checked against |
| **Evals of `task` agents** | Their runs act as the agent, so there's no test user to keep them to test data. It needs business APIs with a test mode |
| **Grading real conversations** | An Eval grades the conversations it simulates. Real ones need a sample, and consent to have a model read them |
| **Approvals in a chat** | There the user asked. Confirming a write in the conversation is planned separately (the demo's Phase 2) |

## Versions

The API is `v1alpha1`: fields may change. Within it, changes are additive (new optional fields,
new drivers, which need no change here at all), so existing resources stay valid. A breaking change comes with `v1beta1` and a
conversion webhook.

## Changing the model

A new product needs no change to the model, only a driver: [DRIVERS.md](DRIVERS.md). Otherwise:

1. Edit [src/schema/model.py](../src/schema/model.py).
2. Run `uv run python src/schema/generate.py`: it
   rewrites the CRDs and REFERENCE.md, then checks the examples and every complete resource in the
   docs.
3. Run `uv run pytest tests/schema tests/drivers`: each rule
   must reject what it should. With `KUBEBUILDER_ASSETS` set ([test_apiserver.py](../tests/schema/test_apiserver.py)
   says how), the same cases run on a real API server. Do that for every change to the schema: the API
   server refuses schemas and rules that the local checks accept.
