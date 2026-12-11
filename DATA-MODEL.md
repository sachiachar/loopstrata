# The data model

How agent-layer's ten kinds relate, the types they share, the names derived from them, and how
each reference is checked. Every field is in [REFERENCE.md](REFERENCE.md); what each kind is for
is in [API.md](API.md). The schema's one source is [schema/model.py](schema/model.py), which
generates the CRDs ([crds/](crds/)) and REFERENCE.md.

## The entities and their relationships

```mermaid
erDiagram
    Platform ||--|| AIGateway : "default ai"
    Platform ||--|| MCPGateway : "default mcp"
    AIGateway ||--o{ Model : serves
    Model |o--o| Model : "falls back to"
    Org |o--o| AIGateway : "may use its own"
    Org |o--o| MCPGateway : "may use its own"
    Org ||--o{ Tool : contains
    Org ||--o{ Knowledge : contains
    Org ||--o| AccessPolicy : "is governed by"
    Org ||--o{ Agent : contains
    Knowledge ||--|| Tool : publishes
    Tool ||--|{ Operation : offers
    AccessPolicy ||--o{ Grant : "has, per agent and service"
    Grant }o--o{ Operation : "allows"
    Grant }o--o{ Model : "allows"
    Agent ||--o| Grant : "is granted"
    Agent }o--o{ Operation : needs
    Agent }o--o{ Model : needs
    Agent }o--|{ EgressProfile : uses

    Platform {
        name name "always default"
        enum identity_provider "casdoor, keycloak, entra"
        name default_ai_gateway
        name default_mcp_gateway
        string agents_domain
    }
    Org {
        name name "= namespace = atespace"
        string displayName
        role_list roles
        name_list defaultEgress
    }
    AIGateway {
        name name
        url url
        list providers "name, url, credential"
        enum firewall "off, monitor, block"
    }
    MCPGateway {
        name name
        url url
        string protocol "2026-07-28"
    }
    Model {
        name name
        name provider "one of its AIGateway's"
        string upstream
        name fallback
    }
    EgressProfile {
        name name
        bool internal
        list rules "https or http, credential"
    }
    Tool {
        name name "no dots"
        enum backend "openapi, mcp, knowledge, codeSandbox"
        enum actsAs "user, agent"
        map operations
    }
    Knowledge {
        name name
        list sources "git or bucket"
        string embedding_model
        duration refresh
    }
    AccessPolicy {
        name name "always default"
        map roles "operation to roles"
        map agents "agent to grant"
        map services "service to grant"
    }
    Agent {
        name name "at most 30 characters"
        enum archetype
        enum runtime
        image image "by digest"
        object settings
        name_list egress
    }
```

`Operation` and `Grant` aren't kinds. An operation is one entry of a Tool's `operations`, named
`<tool>.<operation>`. A grant is one entry of an AccessPolicy's `agents` or `services`.

**Scope.** Platform, the gateways, Org, EgressProfile and Model are cluster-wide, shared by every
Org. Tool, Knowledge, AccessPolicy and Agent are namespaced: their namespace is their Org, and they
refer only to each other within it, or to cluster-wide kinds.

## Common types

| Type | Form | Used for |
|---|---|---|
| name | DNS label: `^[a-z]([-a-z0-9]*[a-z0-9])?$`, ≤ 63 characters | Every resource's name, and every reference to one |
| role | `^[a-z][a-z0-9_-]*$`, as the identity provider has it | Org roles, AccessPolicy roles |
| operation | `<tool>.<operation>`: a Tool's name, a dot, a snake_case operation | Needs and grants |
| duration | Go duration: `30s`, `15m`, `168h` (no days: CEL compares them with `duration()`) | Idle times, retention, refresh, batching |
| quantity | Kubernetes quantity: `500m`, `2`, `1Gi` | Sandbox limits |
| image@digest | `<registry>/<repo>@sha256:<64 hex>` | Agent images: never a tag |
| secret reference | `{ name, key }` | Credentials, in the controller's namespace for cluster-wide kinds and in the Org's namespace for Knowledge and EgressProfile (where `name` may contain `{agent}`) |
| condition | Kubernetes' `metav1.Condition` | Every kind's status |

**Limits.** Every list holds at most 256 items and every map at most 512 keys, unless the reference
gives a smaller number. Kubernetes needs these bounds to accept CEL rules.

## Names derived from the resources

The controller derives these names, so it never stores a mapping:

| Name | From | Example |
|---|---|---|
| Namespace, atespace, identity organization, Langfuse project | The Org's name | `acme` |
| An agent's identity client | `agent-<agent>-<org>` | `agent-supportagent-acme` |
| Its client credential's Secret | `<agent>-client`, in the Org's namespace | `supportagent-client` |
| Its endpoint | `https://<agents domain>/<org>/<agent>` | `https://agents.example.net/acme/supportagent` |
| A front end's audience | The front end's `audience`, `agent-{agent}-{org}` by default | `agent-supportagent-acme` |
| A Knowledge's Tool, and its operation | `knowledge-<name>`, operation `search` | `knowledge-policies.search` |
| A revision's sandbox | `<agent>--v<revision>` | `supportagent--v3` |
| A session's sandbox | `<agent>--s-<hash of user and session>` | `analyst--s-7f3a9c` |
| A run's sandbox | `<agent>--t-<run id>` | `code-review--t-01jf2k` |

The name limits come from these: an Org's name is at most 30 characters, an Agent's at most 30, so
`agent-<agent>-<org>` stays within 63. A Knowledge's name is at most 53, so `knowledge-<name>` does.

## How references are checked

Three layers, each catching what the one before can't:

| Layer | When | Checks | On failure |
|---|---|---|---|
| **Schema** | When applied, by the API server | Types, patterns, required fields, enums, sizes | Refused |
| **CEL rules** | When applied, by the API server | Consistency within one resource: an archetype's fields, exactly one backend, no wildcard host with a credential | Refused, with the rule's message |
| **The controller** | While reconciling | References between resources: every name points at something, and every need is granted | Accepted, and a condition says what's missing |

References between resources aren't refused when applied, because Argo CD applies a commit's
resources in no guaranteed order. An Agent applied before its AccessPolicy would otherwise fail.
It waits instead, with `Granted` false and the missing grants listed in `status.missingGrants`.

| Reference | From | To | Missing means |
|---|---|---|---|
| `spec.gateways.ai`, `.mcp` | Platform, Org | AIGateway, MCPGateway | Platform or Org not `Ready` |
| `spec.defaultEgress[]`, `spec.egress[]` | Org, Agent | EgressProfile | Agent not `RevisionReady` |
| `spec.gateway`, `spec.provider` | Model | AIGateway, one of its providers | Model not `Available` |
| `spec.fallback` | Model | Model | Model not `Available` |
| `spec.roles` keys, grants' `tools[]` | AccessPolicy | Operations of the Org's Tools and Knowledge | Listed in `status.unknown`; the rest is published |
| `spec.roles` values | AccessPolicy | The Org's `roles` | Listed in `status.unknown` |
| `spec.agents` keys | AccessPolicy | The Org's Agents | Listed in `status.unknown` |
| `spec.needs.tools[]`, `.models[]` | Agent | The AccessPolicy's grant for it | Agent not `Granted`; `status.missingGrants` |
| `spec.release.gate.cases` | Agent | A ConfigMap in the Org's namespace | Agent not `GatePassed` |
| `spec.expose.frontEnds[]` | Agent | The Platform's `frontEnds` | Agent not `Ready` |
| `spec.backend.knowledge.name` | Tool | Knowledge | Set by the controller only |

`schema/generate.py` runs the controller's reference checks over the examples, so they're
consistent too.

## Status

Every kind's status has `observedGeneration` and `conditions`. The conditions are listed in the
order the controller works through them, and `Ready` sums them up: it's true when the others are.
Each kind's conditions are in [REFERENCE.md](REFERENCE.md). Other status fields report what the
controller found or made: a gateway's deployed hash, a Knowledge's document count, an Agent's
revisions and sandboxes.

## Changes and deletion

**Changes to an Agent** fall into two kinds:
- **A new revision:** a change to `image`, `runtime`, `settings`, `resources` or `port`. It gets a
  new template, a warm snapshot, and (for `service`) a candidate that must pass the gate.
- **Applied in place:** a change to `egress`, `needs`, `idle`, `retain`, `release` or `expose`.

**Deletion.** Every kind has a finalizer, so the controller undoes what it made before the resource
goes. Where something still depends on it, the finalizer holds the deletion, and the resource
stays (marked for deletion, with a condition saying why) until the dependants are gone:

| Deleting | Held while | Undoes |
|---|---|---|
| Org | It has Tools, Knowledge or Agents | Namespace, identity organization, atespace, Langfuse project |
| AIGateway, MCPGateway | The Platform, an Org or a Model names it | Nothing: the deployed gateway stays, unmanaged |
| EgressProfile | An Agent uses it | Nothing |
| Model, Tool | — (the AccessPolicy reports it in `unknown`; Agents needing it lose `Granted`) | Its routes, on the next gateway deploy |
| Knowledge | — | Its dataset and its Tool |
| AccessPolicy | — | Every grant: agents of the Org lose `Granted` |
| Agent | — | Its sandboxes, registration, Secret; disables its identity client |

## Versions

The API is `v1alpha1`: fields may change. Within it, changes are additive (new optional fields,
new enum values), so existing resources stay valid. A breaking change comes with `v1beta1` and a
conversion webhook.

## Changing the model

1. Edit [schema/model.py](schema/model.py).
2. Run `uv run --no-project --with pyyaml,jsonschema,cel-python python schema/generate.py`: it
   rewrites the CRDs and REFERENCE.md, then checks the examples and every complete resource in the
   docs.
3. Run `uv run --no-project --with pyyaml,jsonschema,cel-python,pytest pytest schema`: each rule
   must reject what it should.
