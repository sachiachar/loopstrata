# The Org and Knowledge controller (proposed)

A Kubernetes controller for the two things no open-source agent platform has
([LANDSCAPE.md](LANDSCAPE.md)): an **Org**, which is a customer with its users' identity provider,
and its **Knowledge**, the documents its agents may search. Agents themselves are whichever
implementation the spike picks: kagent's Agent, or agent-layer's own (README). The controller
connects them to the platform: Casdoor, RAGFlow, the AI and MCP Gateways (Akamai AI and API
Manager) and Langfuse.

The resources are in git and Argo CD applies them, so the rule stays "only Argo CD changes the
cluster". Each resource reports its progress as conditions, which Argo CD's UI shows.

## How it fits

```mermaid
flowchart TB
    git[("git<br/>Org · Knowledge · Agent<br/>ToolPolicy · EgressProfile")] --> argo["Argo CD"]
    argo --> crs["Kubernetes resources"]
    crs --> ctl["agent-layer controller<br/>Org · Knowledge · agent wiring"]
    crs --> kag["Agent implementation<br/>kagent, or agent-layer's own"]
    git -- "on merge" --> gwf["gateway workflow<br/>generate.py"]

    ctl --> idp["Casdoor<br/>organization, roles,<br/>agents' clients"]
    ctl --> rag["RAGFlow<br/>datasets, ingestion"]
    ctl --> lf["Langfuse<br/>project"]
    ctl -- "atespace" --> sub["Agent Substrate"]
    ctl -. "checks the policy is live" .-> gw
    gwf --> gw["AI Gateway · MCP Gateway"]
    kag --> sub
    sub --> sandbox["agents' sandboxes"]
    sandbox --> gw
    gw -- "ragflow.&lt;knowledge&gt;" --> rag
```

## The kinds

### Org (cluster-wide)

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Org
metadata: { name: acme }
spec:
  displayName: Acme Retail
  identity: { provider: casdoor, organization: acme }
  roles: [customer, support_staff]
  observability: { langfuseProject: acme }
  defaultEgress: acme-agent
```

It creates and keeps:
- the namespace `acme`, where its Knowledge and Agents live;
- the Casdoor organization and its roles. Users and their roles are managed in Casdoor, never
  here;
- the Substrate atespace `acme`;
- the Langfuse project, and its keys as a Secret;
- the namespace's grant in Substrate's credential-provider policy, so its agents' Secrets can be
  injected.

Conditions: `IdentityReady`, `AtespaceReady`, `ObservabilityReady`, `Ready`.

### Knowledge (in the Org's namespace)

```yaml
apiVersion: agent-layer.io/v1alpha1
kind: Knowledge
metadata: { name: policies, namespace: acme }
spec:
  sources:
    - git: { repo: https://github.com/example/acme-knowledge, path: policies, ref: main }
  embedding: { model: qwen3-embedding-0-6b }
  chunking: { method: naive, tokens: 512 }
  refresh: 1h
  tool:
    name: ragflow.acme_policies
    description: Acme's return, refund and shipping policies.
```

It creates and keeps:
- the RAGFlow dataset, with the embedding and chunking given;
- the documents: ingested from the sources, re-ingested when they change (at most every
  `refresh`), removed when they disappear;
- the dataset's entry for the MCP Gateway's generator: the tool `tool.name`, which searches this
  dataset only.

Who may use the tool is the ToolPolicy's decision, not the Knowledge's. The same retrieval runs for
every user, as the demo's knowledge tools do today (`user: false`).

Conditions: `DatasetReady`, `Ingested` (with the document count and the last source revision),
`ToolLive`, `Ready`.

### Agent wiring

The controller watches the Agents in an Org's namespace, whichever implementation they are, and
for each one:
- creates the Casdoor application `agent-<name>-<org>`, allowed to exchange users' tokens for both
  gateways, and puts its client credential in a Secret for the egress gateway to add;
- checks that the ToolPolicy grants every tool the Agent lists, and stops otherwise;
- checks that the live gateways carry the current policy;
- on deletion, disables the Casdoor application and deletes its Secret.

It sets the conditions `IdentityReady`, `Granted` and `GatewaysReady` on the Agent. The Agent
implementation does the rest: sandboxes, routing, sessions.

### ToolPolicy and EgressProfile (the security owner's)

- **ToolPolicy**: today's `policies/tools.yaml` as a resource: who may use each tool, which tools
  and models each agent is granted, per-user rates and budgets. A Knowledge's tool appears here
  like any other.
- **EgressProfile**: a named list of hosts (README, "Egress profiles").

Their files are under CODEOWNERS. Applying them changes nothing by itself: the gateway workflow
deploys the policy to the gateways, and the egress policies follow the profiles.

## What isn't a resource

- **Sandboxes per user session.** There can be very many; they're runtime state, managed through
  Substrate's API by the Agent implementation.
- **Users and their roles.** They belong to the identity provider.
- **The gateways' configuration.** It's generated from git and deployed by the gateway workflow,
  which holds the Zuplo key. The controller only checks that it's live, by comparing the policy's
  hash with the one each gateway reports.

## Credentials it holds

| Credential | For | Scope |
|---|---|---|
| Casdoor administrator | Creating organizations, roles and agents' applications | All organizations: the most privileged thing the controller holds |
| RAGFlow API key | Datasets and documents | RAGFlow's tenant for the platform |
| Langfuse administrator | Projects and their keys | The Langfuse instance |
| Substrate (`ateapi`), the controller's service account | Atespaces | Global atespace creation |

They live in the controller's namespace, readable only by its service account. The controller holds
no model or gateway keys.

## Built with

Python and [kopf](https://github.com/nolar/kopf): it reuses the demo's code for Casdoor
(`identity.py`) and RAGFlow, and the gateway generator is Python. If the controller grows past
these two kinds, Go with controller-runtime would match Substrate's and kagent's own code.

## Effect on the live demo

Deploying an agent becomes "commit the Agent, Argo CD syncs it (seconds, with a webhook)", with the
conditions shown in Argo CD's UI as the steps to narrate. This replaces the redesign's bash script
that calls `ateapi`. Gateway deploys are still slow, so an agent's grants are merged before the
session.
