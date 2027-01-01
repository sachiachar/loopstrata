<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Field reference

Every kind's fields, rules and status, and [every driver](#drivers), generated from [src/schema/model.py](../src/schema/model.py)
and [src/drivers/](../src/drivers/) by `src/schema/generate.py`: edit there. [DATA-MODEL.md](DATA-MODEL.md) explains how the kinds fit
together; the CRDs are in [crds/](../crds/).

Types: a **name** is a DNS label (`^[a-z]([-a-z0-9]*[a-z0-9])?$`, at most 63 characters); an
**operation** is `<tool>.<operation>`; a **duration** is a Go duration (`30s`, `15m`, `168h`); a
**quantity** is a Kubernetes quantity (`500m`, `2Gi`). Every list holds at most 256 items unless
given, and every map at most 512 keys.

| Kind | Scope | Is |
|---|---|---|
| [Platform](#platform) | Cluster | The providers this platform uses, and which one it uses for what. One, named `default`. |
| [Org](#org) | Cluster | A customer. Its name is its namespace, and the name of what each provider keeps for it. |
| [EgressProfile](#egressprofile) | Cluster | Hosts a sandbox may reach besides the platform's own, and credentials added outside it. The security owner's. |
| [Model](#model) | Cluster | A model, at a provider's API. How an agent uses it is the Agent's to say, and no key is ever in a Model. |
| [Tool](#tool) | Namespaced | A capability published on the Org's tool gateway: `<tool>.<operation>` in these resources, `<tool>_<operation>` to models: a business API's operations, an MCP server, a Knowledge's search, a Memory or the code sandbox. |
| [Knowledge](#knowledge) | Namespaced | Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`. |
| [Memory](#memory) | Namespaced | What agents remember about each user from one conversation to the next. The controller publishes the Tool `memory-<name>` with the operations `recall`, `remember` and `forget`, which reach only the memories of the user asking. |
| [AccessPolicy](#accesspolicy) | Namespaced | Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's. |
| [Agent](#agent) | Namespaced | An agent: how it runs, what it needs, and how it's released and reached. |
| [Eval](#eval) | Namespaced | A test of agents: fixed questions with exact checks, or whole conversations graded by a model. Agents list the Evals that test them. |
| [Loop](#loop) | Namespaced | A business process run by agents: its goal, how it's measured, its stages, and when a person decides. Grants nothing. |
| [Hold](#hold) | Namespaced | An emergency stop for an Agent, a Loop or the whole Org. It lives outside git, takes effect at once, and can only stop things. |

## Platform

The providers this platform uses, and which one it uses for what. One, named `default`.

`loopstrata.org/v1alpha1`, cluster. `kubectl get platforms` shows: Identity, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.providers | map of object | yes |  | Every product or service the platform uses, by a name of your choice. (at least 1) |
| spec.providers.<key>.driver | driver | yes |  | The driver that speaks to it. An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere. (≤ 128 characters) |
| spec.providers.<key>.url | URL |  |  | Its address, if the driver can't know it: https, or http for a Service in the cluster. (≤ 2048 characters) |
| spec.providers.<key>.credential | object |  |  | The Secret that signs in to it, in the controller's namespace. The driver says which keys it holds. For a service that serves models, the model gateway uses it, and agents never see it. |
| spec.providers.<key>.credential.name | string | yes |  | The Secret's name. (≤ 253 characters; `^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`) |
| spec.providers.<key>.audience | string |  |  | For a gateway, or a code sandbox reached directly: the start of the audience of the tokens it accepts; the provider's name here if none. A gateway adds `-models` or `-tools`; a code sandbox adds nothing. No two providers may get the same audience. (≤ 253 characters) |
| spec.providers.<key>.config | object (free-form) |  |  | The driver's own settings, checked against the schema the driver publishes. Never a secret. |
| spec.use | object | yes |  | Which provider is used for what. One may serve several; leave out what you don't need. |
| spec.use.identity | name | yes |  | The identity provider users sign in with. |
| spec.use.models | name | yes |  | The gateway every model call goes through. |
| spec.use.tools | name |  |  | The gateway every tool call goes through, except to a code sandbox with `route: direct`. Needed for Tools, Knowledge and Memories. |
| spec.use.knowledge | name |  |  | The knowledge base. Needed for Knowledge. |
| spec.use.code | name |  |  | What runs generated code. Needed for Tools with a `codeSandbox`. |
| spec.use.sandboxes | name |  |  | What runs the agents; Substrate, at its usual address, if none. |
| spec.use.history | name |  |  | Where conversations and runs are recorded, turn by turn, so that they outlive their sandbox. Needed for `session` and `task` Agents. |
| spec.use.audit | name |  |  | Where the audit record is kept. Needed for an Org's `audit`. Not the provider in `history`: whoever can read that one would read this one too. |
| spec.use.memory | name |  |  | Where what agents remember about each user is kept. Needed for Memories. |
| spec.use.state | name |  |  | The database of Loops' runs and people's decisions. Needed for Loops and approvals. |
| spec.currency | string |  | `USD` | The currency of every price and of every budget in money, as its ISO 4217 code. (`^[A-Z]{3}$`) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name == 'default'` | there is one Platform, named default |
| spec | `!has(self.use.identity) \|\| self.use.identity in self.providers` | use.identity names one of the providers |
| spec | `!has(self.use.models) \|\| self.use.models in self.providers` | use.models names one of the providers |
| spec | `!has(self.use.tools) \|\| self.use.tools in self.providers` | use.tools names one of the providers |
| spec | `!has(self.use.knowledge) \|\| self.use.knowledge in self.providers` | use.knowledge names one of the providers |
| spec | `!has(self.use.code) \|\| self.use.code in self.providers` | use.code names one of the providers |
| spec | `!has(self.use.sandboxes) \|\| self.use.sandboxes in self.providers` | use.sandboxes names one of the providers |
| spec | `!has(self.use.history) \|\| self.use.history in self.providers` | use.history names one of the providers |
| spec | `!has(self.use.audit) \|\| self.use.audit in self.providers` | use.audit names one of the providers |
| spec | `!has(self.use.memory) \|\| self.use.memory in self.providers` | use.memory names one of the providers |
| spec | `!has(self.use.state) \|\| self.use.state in self.providers` | use.state names one of the providers |
| spec.providers | `self.all(k, size(k) <= 63 && k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | provider names are DNS labels |
| spec.providers.<key> | `!has(self.url) \|\| self.url.startsWith('https://') \|\| self.url.matches('^http://[a-z0-9.-]+[.]svc([.]cluster[.]local)?(:[0-9]+)?(/.*)?$')` | http only for a Service in the cluster, `http://<service>.<namespace>.svc`: tokens travel over it |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `DriversFound`, `ConfigValid`, `Reachable`, `GatewaysDeployed`, `Ready`. |
| status.providers | map of object |  |  | By the provider's name. |
| status.providers.<key>.ready | boolean |  |  | Whether its driver accepts its settings and can reach it. |
| status.providers.<key>.message | string |  |  | Why not. |
| status.providers.<key>.features | list of string |  |  | What its driver can enforce, of the features in DRIVERS.md. |
| status.providers.<key>.deployedHash | string |  |  | A gateway: the hash of the configuration that's live, as it reports. |
| status.providers.<key>.deployedAt | string |  |  | A gateway: when that was deployed (RFC 3339). |

## Org

A customer. Its name is its namespace, and the name of what each provider keeps for it.

`loopstrata.org/v1alpha1`, cluster. `kubectl get orgs` shows: Display name, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.displayName | string |  |  | Its name, for people; the Org's name if none. (≤ 100 characters) |
| spec.roles | list of role | yes |  | The roles its users may have. Users and their roles are managed in the identity provider. (at least 1) |
| spec.defaultEgress | list of name |  |  | EgressProfiles for Agents that name none. The platform's own addresses need no profile. |
| spec.use | object |  |  | Providers of its own, instead of the Platform's `use`: its own identity provider, or a gateway to itself. |
| spec.use.identity | name |  |  | One of the Platform's `providers`. |
| spec.use.models | name |  |  | One of the Platform's `providers`. |
| spec.use.tools | name |  |  | One of the Platform's `providers`. |
| spec.use.knowledge | name |  |  | One of the Platform's `providers`. |
| spec.use.code | name |  |  | One of the Platform's `providers`. |
| spec.use.history | name |  |  | One of the Platform's `providers`. |
| spec.use.audit | name |  |  | One of the Platform's `providers`. |
| spec.use.memory | name |  |  | One of the Platform's `providers`. |
| spec.traces | object |  |  | Where the Org's traces go: a store of its own, which takes OpenTelemetry. None are kept if not given. Evals with `conversations` need one their framework can read. |
| spec.traces.driver | driver | yes |  | The driver that speaks to it. An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere. (≤ 128 characters) |
| spec.traces.url | URL |  |  | Its address, if the driver can't know it: https, or http for a Service in the cluster. (≤ 2048 characters) |
| spec.traces.credential | object |  |  | The Secret with the key that sends traces, in the controller's namespace. The driver says which keys it holds. No other Org may name the same Secret. |
| spec.traces.credential.name | string | yes |  | The Secret's name. (≤ 253 characters; `^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`) |
| spec.traces.config | object (free-form) |  |  | The driver's own settings, checked against the schema the driver publishes. Never a secret. |
| spec.limits | object |  |  | Ceilings for the whole Org. |
| spec.limits.agents | integer |  |  | Agents. (0–) |
| spec.limits.modelTokensPerDay | integer |  |  | Model tokens a day, all agents together. (1–) |
| spec.limits.costPerMonth | integer |  |  | What all its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Then every call is refused. (1–) |
| spec.limits.warnAt | integer |  |  | Report it when this percentage of a limit is used. (1–99) |
| spec.limits.perUser | object |  |  | Per user of each agent, where the AccessPolicy gives none. |
| spec.limits.perUser.requestsPerMinute | integer |  |  | Requests a minute. (1–) |
| spec.limits.perUser.modelTokensPerDay | integer |  |  | Model tokens a day, prompt and answer. (1–) |
| spec.audit | object |  |  | What's recorded for an audit, outside every agent, so that no agent can change it or leave something out. Nothing if not given. |
| spec.audit.record | `calls` \| `conversations` |  | `calls` | `calls`: every call to a tool or a model, reads too, with who asked, and never what was said. `conversations`: also each message and reply, and what a tool was asked. That's personal data. |
| spec.audit.retain | duration |  | `8760h` | How long a record is kept. A change counts for new records only. A Go duration: `30s`, `15m`, `168h`. |
| spec.audit.readers | list of role | yes |  | The roles that may read it, each time with a reason. What they read is recorded too. (at least 1) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name != 'default' && !self.metadata.name.startsWith('kube-') && !self.metadata.name.startsWith('loopstrata-')` | an Org's name becomes a namespace: not a reserved one |
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 25 && !self.metadata.name.contains('--')` | an Org's name is a DNS label of at most 25 characters, without '--' |
| spec | `!has(self.audit) \|\| self.audit.readers.all(r, r in self.roles)` | the audit's readers are roles of this Org |
| spec.traces | `!has(self.url) \|\| self.url.startsWith('https://') \|\| self.url.matches('^http://[a-z0-9.-]+[.]svc([.]cluster[.]local)?(:[0-9]+)?(/.*)?$')` | http only for a Service in the cluster, `http://<service>.<namespace>.svc`: tokens travel over it |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `NamespaceReady`, `IdentityReady`, `SandboxesReady`, `TracesReady`, `AuditReady`, `Ready`. |
| status.namespace | string |  |  | Its namespace. |
| status.scopes | map of string |  |  | By part (`identity`, `sandboxes`, `traces`): its organization, realm or tenant, and the like. |

## EgressProfile

Hosts a sandbox may reach besides the platform's own, and credentials added outside it. The security owner's.

`loopstrata.org/v1alpha1`, cluster. `kubectl get egressprofiles` shows: Internal, Used by, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.internal | boolean |  | `False` | May name Services in the Org of the agent that uses it, and use plain http to them. No other host in the cluster. |
| spec.rules | list of object | yes |  | The rules. (at least 1) |
| spec.rules[].https | object |  |  | Destinations. |
| spec.rules[].https.hosts | list of string | yes |  | Hosts. (at least 1) |
| spec.rules[].https.ports | list of integer |  |  | Ports; 443 for https, 80 for http, if none. |
| spec.rules[].http | object |  |  | Destinations. |
| spec.rules[].http.hosts | list of string | yes |  | Hosts. (at least 1) |
| spec.rules[].http.ports | list of integer |  |  | Ports; 443 for https, 80 for http, if none. |
| spec.rules[].credential | object |  |  | A header whose value the egress gateway replaces with a credential. |
| spec.rules[].credential.header | string | yes |  | The header. (`^[A-Za-z0-9-]+$`) |
| spec.rules[].credential.prefix | string |  | `` | Put before the credential, such as `Bearer `. |
| spec.rules[].credential.secret | object | yes |  | Where the credential is, in the controller's namespace. The Secret also names the Agent's Org and the rule's hosts. `{agent}` in its name is the Agent's name. |
| spec.rules[].credential.secret.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.rules[].credential.secret.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| spec | `self.internal \|\| self.rules.all(r, has(r.https))` | plain http only in a profile marked internal |
| spec | `self.internal \|\| self.rules.all(r, (has(r.https) ? r.https.hosts : r.http.hosts).all(h, !h.matches('[.](svc\|local\|localhost\|internal)$')))` | hosts inside the cluster only in a profile marked internal |
| spec.rules[] | `has(self.https) != has(self.http)` | a rule sets exactly one of https and http |
| spec.rules[] | `!has(self.credential) \|\| !(has(self.https) ? self.https.hosts : self.http.hosts).exists(h, h.startsWith('*'))` | no wildcard host on a rule that adds a credential: every matching host would receive it |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Valid`, `Ready`. |
| status.usedBy | integer |  |  | How many Agents use it. |

## Model

A model, at a provider's API. How an agent uses it is the Agent's to say, and no key is ever in a Model.

`loopstrata.org/v1alpha1`, cluster. `kubectl get models` shows: Provider, Upstream, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.provider | name | yes |  | One of the Platform's `providers`: the service that serves it. Calls still go through the gateway in `use.models`. |
| spec.upstream | string |  |  | The model's name at the provider; the Model's name if none. (≤ 253 characters) |
| spec.api | name |  | `openai-chat` | The format it's called in, an open name: `openai-chat`, `openai-responses`, `anthropic-messages`, `openai-embeddings`. One ending in `-embeddings` is an embedding model, for services such as the knowledge base. |
| spec.price | object |  |  | What a million tokens cost, in the Platform's `currency`. A budget in money needs it: without a price, calls would seem free. |
| spec.price.input | number | yes |  | Prompt tokens. (0–) |
| spec.price.cachedInput | number |  |  | Prompt tokens read from the provider's cache; as `input` if none. (0–) |
| spec.price.output | number | yes |  | Answer tokens, reasoning included. 0 for an embedding model. (0–) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')` | a Model's name is a DNS label |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Available`, `Ready`. |

## Tool

A capability published on the Org's tool gateway: `<tool>.<operation>` in these resources, `<tool>_<operation>` to models: a business API's operations, an MCP server, a Knowledge's search, a Memory or the code sandbox.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get tools` shows: Acts as, Published, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.description | string | yes |  | What it does: models read it to choose tools. (≤ 1024 characters) |
| spec.backend | object | yes |  | What serves it: exactly one. |
| spec.backend.openapi | object |  |  | A business API, from its OpenAPI document. |
| spec.backend.openapi.url | URL | yes |  | The OpenAPI document; operations are its operationIds. |
| spec.backend.openapi.credential | object |  |  | A key the gateway adds, for a backend that doesn't take the caller's token. |
| spec.backend.openapi.credential.header | string |  | `Authorization` | The header. (≤ 128 characters; `^[A-Za-z0-9-]+$`) |
| spec.backend.openapi.credential.prefix | string |  | `Bearer ` | Put before the key. |
| spec.backend.openapi.credential.secret | object | yes |  | The key, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org. |
| spec.backend.openapi.credential.secret.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.backend.openapi.credential.secret.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.backend.mcp | object |  |  | An existing MCP server. |
| spec.backend.mcp.url | URL | yes |  | Its address. |
| spec.backend.mcp.credential | object |  |  | A key the gateway adds, for a backend that doesn't take the caller's token. |
| spec.backend.mcp.credential.header | string |  | `Authorization` | The header. (≤ 128 characters; `^[A-Za-z0-9-]+$`) |
| spec.backend.mcp.credential.prefix | string |  | `Bearer ` | Put before the key. |
| spec.backend.mcp.credential.secret | object | yes |  | The key, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org. |
| spec.backend.mcp.credential.secret.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.backend.mcp.credential.secret.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.backend.knowledge | object |  |  | A Knowledge's search. Set by the controller only. |
| spec.backend.knowledge.name | name | yes |  | The Knowledge. |
| spec.backend.memory | object |  |  | A Memory's operations. Set by the controller only. |
| spec.backend.memory.name | name | yes |  | The Memory. |
| spec.backend.codeSandbox | object |  |  | Generated code, run by the provider in `use.code`. |
| spec.backend.codeSandbox.language | name |  | `python` | The language, one the driver offers. |
| spec.backend.codeSandbox.hosts | list of string |  |  | What the generated code may reach; nothing if empty. |
| spec.backend.codeSandbox.keep | `none` \| `session` |  | `none` | How long its data is kept: `none`, or for one conversation. |
| spec.backend.codeSandbox.timeout | duration |  | `30s` | A run's time limit; the driver has a longest one. A Go duration: `30s`, `15m`, `168h`. |
| spec.backend.codeSandbox.route | `gateway` \| `direct` |  | `gateway` | How calls reach it: through the gateway in `use.tools`, or `direct`ly from the agent's sandbox, which saves a hop. The provider in `use.code` then checks the user's role and the agent's grant itself, so its driver must be able to. |
| spec.actsAs | `user` \| `agent` |  | `user` | Whose identity the backend sees: the user's, or the agent's own (the same for every user). A run nobody asked for can use only `agent` tools. |
| spec.operations | map of object | yes |  | The operations published, by the backend's name for them. (at least 1) |
| spec.operations.<key>.backendName | string |  |  | Its name at the backend, where that has a dot or another character not allowed here. (≤ 128 characters) |
| spec.operations.<key>.description | string |  |  | Overrides the backend's description. (≤ 1024 characters) |
| spec.operations.<key>.effect | `read` \| `reversible` \| `irreversible` | yes |  | What it does to the business: reads, changes something that can be undone, or changes something that can't. When nobody asked, an `irreversible` one needs a person's approval (AccessPolicy `approvals`). |
| spec.operations.<key>.undo | string |  |  | The operation of this Tool that undoes it. (`^[A-Za-z][A-Za-z0-9_-]*$`) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')` | a Tool's name is a DNS label: no dots, which separate tool and operation |
| metadata | `self.spec.operations.all(k, size(self.metadata.name) + size(k) <= 63)` | <tool>_<operation> is at most 64 characters: model APIs refuse longer names |
| spec | `self.operations.all(k, !has(self.operations[k].undo) \|\| self.operations[k].undo in self.operations)` | undo names an operation of this Tool |
| spec | `!((has(self.backend.openapi) && has(self.backend.openapi.credential)) \|\| (has(self.backend.mcp) && has(self.backend.mcp.credential))) \|\| self.actsAs == 'agent'` | a backend given a key can't tell users apart: it needs actsAs: agent |
| spec | `!has(self.backend.codeSandbox) \|\| !has(self.backend.codeSandbox.route) \|\| self.backend.codeSandbox.route != 'direct' \|\| self.operations.all(k, self.operations[k].effect == 'read')` | route: direct is for read operations only: the gateway is what holds a call for approval |
| spec.backend | `[has(self.openapi), has(self.mcp), has(self.knowledge), has(self.memory), has(self.codeSandbox)].filter(x, x).size() == 1` | a backend sets exactly one of openapi, mcp, knowledge, memory and codeSandbox |
| spec.operations | `self.all(k, size(k) <= 63 && k.matches('^[A-Za-z][A-Za-z0-9_-]*$'))` | operation names are letters, digits, _ and -: give others a name here, and theirs in backendName |
| spec.operations.<key> | `!has(self.undo) \|\| self.effect == 'reversible'` | only a reversible operation has an undo |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `OperationsFound`, `Published`, `Ready`. |
| status.found | list of string |  |  | The operations the backend offers. |

## Knowledge

Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get knowledges` shows: Documents, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.description | string | yes |  | What it holds: becomes the search tool's description. (≤ 1024 characters) |
| spec.sources | list of object | yes |  | The sources. (at least 1) |
| spec.sources[].git | object |  |  | A folder in a git repository. |
| spec.sources[].git.repo | https URL | yes |  | The repository. |
| spec.sources[].git.path | string |  | `.` | The folder. |
| spec.sources[].git.ref | string |  | `main` | A branch, tag or commit. |
| spec.sources[].git.credential | object |  |  | A token, if the repository is private, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org. |
| spec.sources[].git.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.sources[].git.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.sources[].bucket | object |  |  | A prefix in an S3-compatible bucket. |
| spec.sources[].bucket.url | https URL | yes |  | The bucket: `https://<endpoint>/<bucket>`. |
| spec.sources[].bucket.prefix | string |  | `` | The prefix. |
| spec.sources[].bucket.credential | object | yes |  | Its access keys, in the controller's namespace: the keys `accessKeyId` and `secretAccessKey`. Its annotation `loopstrata.org/org` must name the Org. |
| spec.sources[].bucket.credential.name | string | yes |  | The Secret's name. (≤ 253 characters; `^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`) |
| spec.embeddingModel | name |  |  | The Model that embeds them, granted to the service `knowledge-base`; the knowledge base's own if none. |
| spec.config | object (free-form) |  |  | The knowledge base driver's own settings, such as how documents are split. Checked against the schema it publishes. |
| spec.refresh | duration |  | `1h` | How often sources are checked for changes; at least 5m. A Go duration: `30s`, `15m`, `168h`. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `size(self.metadata.name) <= 47` | knowledge-<name>_search is at most 64 characters: model APIs refuse longer names |
| spec | `duration(self.refresh) >= duration('5m')` | refresh is at least 5m |
| spec.sources[] | `has(self.git) != has(self.bucket)` | a source sets exactly one of git and bucket |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `DatasetReady`, `Ingested`, `ToolPublished`, `Ready`. |
| status.dataset | string |  |  | The dataset's id in the knowledge base. |
| status.documents | integer |  |  | Documents ingested. |
| status.sourceRevisions | list of string |  |  | Each source's revision last ingested. |
| status.tool | string |  |  | The Tool published: `knowledge-<name>`. |

## Memory

What agents remember about each user from one conversation to the next. The controller publishes the Tool `memory-<name>` with the operations `recall`, `remember` and `forget`, which reach only the memories of the user asking.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get memories` shows: Users, Entries, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.description | string | yes |  | What belongs in it, and what doesn't: becomes part of the tool's description, which models go by. (≤ 1024 characters) |
| spec.retain | duration |  | `2160h` | How long a memory is kept after it was written. Applies to those already stored too. A Go duration: `30s`, `15m`, `168h`. |
| spec.entries | integer |  | `200` | Memories kept for each user. Once there are this many, `remember` is refused until one is forgotten or expires. The driver has a most. (1–) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 48` | a Memory's name is a DNS label of at most 48 characters: memory-<name>_remember is at most 64, and model APIs refuse longer names |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `StoreReady`, `ToolPublished`, `Ready`. |
| status.tool | string |  |  | The Tool published: `memory-<name>`. |
| status.users | integer |  |  | Users it holds memories of. |
| status.entries | integer |  |  | Memories stored, all users together. |

## AccessPolicy

Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get accesspolicies` shows: Published, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.roles | map of list of role |  |  | For each operation `<tool>.<operation>`, the roles that may use it through any agent. |
| spec.sets | map of object |  |  | Rights several agents share, by a name of your choice. Agents name them; a set can't name another. |
| spec.sets.<key>.tools | list of operation |  |  | Operations, none of them `irreversible`: an agent is granted those by name, so a set withholds them. |
| spec.sets.<key>.models | list of name |  |  | Models. |
| spec.sets.<key>.egress | list of name |  |  | EgressProfiles. |
| spec.agents | map of object |  |  | For each Agent, by name, what it's granted and who may use it. |
| spec.agents.<key>.sets | list of name |  |  | Sets of this policy's `sets`. |
| spec.agents.<key>.roles | list of role |  |  | The roles that may use this Agent; every role of the Org if none. `agent-proxy` checks it. (at least 1) |
| spec.agents.<key>.tools | list of operation |  |  | Operations. |
| spec.agents.<key>.models | list of name |  |  | Models. |
| spec.agents.<key>.egress | list of name |  |  | EgressProfiles, besides the Org's `defaultEgress`, which needs no grant. |
| spec.agents.<key>.perUser | object |  |  | Per user of this agent; the Org's `limits.perUser` if none. |
| spec.agents.<key>.perUser.requestsPerMinute | integer |  |  | Requests a minute. (1–) |
| spec.agents.<key>.perUser.modelTokensPerDay | integer |  |  | Model tokens a day, prompt and answer. (1–) |
| spec.agents.<key>.budget | object |  |  | A ceiling, all users together. |
| spec.agents.<key>.budget.modelTokensPerDay | integer |  |  | Model tokens a day. (1–) |
| spec.agents.<key>.budget.costPerMonth | integer |  |  | What its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Every Model granted needs a `price`. (1–) |
| spec.agents.<key>.budget.warnAt | integer |  |  | Report it when this percentage of a limit is used. (1–99) |
| spec.agents.<key>.budget.then | name |  |  | The Model every call goes to once it's spent; it must be granted too. If none, calls are refused. |
| spec.services | map of object |  |  | For each platform service (`eval-runner`, `loop-runner`, the knowledge base), what it's granted. What agents use while an Eval tests them counts against `eval-runner`'s budget, not theirs. |
| spec.services.<key>.tools | list of operation |  |  | Operations. |
| spec.services.<key>.models | list of name |  |  | Models. |
| spec.services.<key>.rate | object |  |  | For the service as a whole. |
| spec.services.<key>.rate.requestsPerMinute | integer |  |  | Requests a minute. (1–) |
| spec.services.<key>.rate.modelTokensPerDay | integer |  |  | Model tokens a day, prompt and answer. (1–) |
| spec.services.<key>.budget | object |  |  | A ceiling, all users together. |
| spec.services.<key>.budget.modelTokensPerDay | integer |  |  | Model tokens a day. (1–) |
| spec.services.<key>.budget.costPerMonth | integer |  |  | What its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Every Model granted needs a `price`. (1–) |
| spec.services.<key>.budget.warnAt | integer |  |  | Report it when this percentage of a limit is used. (1–99) |
| spec.services.<key>.budget.then | name |  |  | The Model every call goes to once it's spent; it must be granted too. If none, calls are refused. |
| spec.approvals | map of object |  |  | Operations that need a person's approval, call by call, when nobody asked: in a Loop or a scheduled run. An `irreversible` operation that isn't listed is refused there. |
| spec.approvals.<key>.by | list of role | yes |  | The roles that may approve. (at least 1) |
| spec.approvals.<key>.within | duration |  | `72h` | Refused if nobody decides in this time. A Go duration: `30s`, `15m`, `168h`. |
| spec.loops | map of object |  |  | For each Loop that people start, by name, who may. |
| spec.loops.<key>.startedBy | list of role | yes |  | The roles that may start it. (at least 1) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name == 'default'` | one AccessPolicy per Org, named default |
| spec | `!has(self.agents) \|\| self.agents.all(a, !has(self.agents[a].sets) \|\| (has(self.sets) && self.agents[a].sets.all(s, s in self.sets)))` | an agent's sets are sets of this policy |
| spec | `!has(self.services) \|\| !('eval-runner' in self.services) \|\| !has(self.services['eval-runner'].budget) \|\| !has(self.services['eval-runner'].budget.then)` | eval-runner's budget has no then: another model would give an Eval another result |
| spec.roles | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?[.][A-Za-z][A-Za-z0-9_-]*$'))` | keys are <tool>.<operation> |
| spec.sets | `self.all(k, size(k) <= 63 && k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | set names are DNS labels |
| spec.sets.<key> | `has(self.tools) \|\| has(self.models) \|\| has(self.egress)` | a set holds tools, models or egress |
| spec.agents | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | keys are Agent names |
| spec.agents.<key> | `has(self.sets) \|\| !has(self.budget) \|\| !has(self.budget.then) \|\| (has(self.models) && self.budget.then in self.models)` | a budget's fallback model is granted too |
| spec.agents.<key>.budget | `has(self.modelTokensPerDay) \|\| has(self.costPerMonth)` | a budget sets modelTokensPerDay, costPerMonth or both |
| spec.services | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | keys are names |
| spec.services.<key> | `!has(self.budget) \|\| !has(self.budget.then) \|\| (has(self.models) && self.budget.then in self.models)` | a budget's fallback model is granted too |
| spec.services.<key>.budget | `has(self.modelTokensPerDay) \|\| has(self.costPerMonth)` | a budget sets modelTokensPerDay, costPerMonth or both |
| spec.approvals | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?[.][A-Za-z][A-Za-z0-9_-]*$'))` | keys are <tool>.<operation> |
| spec.loops | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | keys are Loop names |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Enforceable`, `Published`, `Ready`. |
| status.hash | string |  |  | The hash of the version in force: at the gateways, and at a code sandbox reached directly. |
| status.agents | map of object |  |  | Each agent's rights in full, by its name. |
| status.agents.<key>.tools | list of operation |  |  | Operations. |
| status.agents.<key>.models | list of name |  |  | Models. |
| status.agents.<key>.egress | list of name |  |  | EgressProfiles, besides the Org's `defaultEgress`. |
| status.withheld | list of string |  |  | Irreversible operations in a set, which it doesn't grant: list them under the agents that need them. |
| status.unenforceable | list of string |  |  | Why `Enforceable` is false. Nothing is published then: the version before stays in force. |
| status.unknown | list of string |  |  | References to nothing: allowed, reported. |

## Agent

An agent: how it runs, what it needs, and how it's released and reached.

`loopstrata.org/v1alpha1`, namespaced, short name `ag`. `kubectl get agents` shows: Archetype, Revision, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.archetype | `service` \| `session` \| `task` |  | `service` | How it runs. |
| spec.image | image@digest | yes |  | Its image, by digest. It meets the contract in docs/AGENT-GUIDE.md, whatever framework is inside. |
| spec.port | integer |  | `8080` | Where it listens in its sandbox. (1024–65535) |
| spec.resources | object |  |  | Its sandbox's limits. |
| spec.resources.cpu | quantity |  | `1` | CPU. |
| spec.resources.memory | quantity |  | `1Gi` | Memory. |
| spec.replicas | integer |  |  | `service`: sandboxes of the revision serving, sharing its requests; 1 if none. (1–20) |
| spec.settings | object (free-form) |  |  | Given to the agent as `AGENT_SETTINGS` (JSON, at most 30 KiB). Free-form. |
| spec.needs | object |  |  | What it needs. Checked against the AccessPolicy; grants nothing. |
| spec.needs.tools | list of operation |  |  | Operations. |
| spec.needs.models | list of name |  |  | Models. |
| spec.fallback | map of name |  |  | For a Model in `needs`, the one that answers when its provider fails. Both are in `needs`, so both must be granted. Only one step: the second has no fallback of its own in that call. |
| spec.egress | list of name |  |  | EgressProfiles, for hosts besides the platform's own; the Org's `defaultEgress` if none. Any other must be granted in the AccessPolicy. |
| spec.idle | duration |  |  | `session`: suspend a sandbox after this long without a message. Its files are stored then, so a crash loses those changed since. A Go duration: `30s`, `15m`, `168h`. |
| spec.retain | duration |  |  | `session`: delete a suspended sandbox, and the conversation's history, after this long. A Go duration: `30s`, `15m`, `168h`. |
| spec.task | object |  |  | `task`: a run's limits and its result. |
| spec.task.result | string |  | `/workspace/out` | The folder holding the result. (`^/workspace(/.*)?$`) |
| spec.task.retain | duration |  | `24h` | How long a finished run, its history included, is kept. A Go duration: `30s`, `15m`, `168h`. |
| spec.task.timeout | duration |  | `1h` | A run's time limit, all its attempts together; a run over it is stopped, and has failed. Waiting for an approval doesn't count. A Go duration: `30s`, `15m`, `168h`. |
| spec.task.attempts | integer |  | `1` | How often a run that acts as the agent itself is tried, if its sandbox crashes. More than 1 only where repeating it is harmless: every operation in `needs` is `read`, and it has no egress of its own. A run a person started isn't tried again: their token went with the sandbox. (1–5) |
| spec.task.input | map of object |  |  | What a run is given besides its goal, by name; all are required. From the person starting it, the webhook's JSON body, or the Loop's `input`. |
| spec.task.input.<key>.type | `string` \| `number` \| `boolean` |  | `string` | Its type. |
| spec.task.input.<key>.description | string |  |  | What it is. (≤ 1024 characters) |
| spec.schedule | object |  |  | `task`: what starts its runs, instead of a person. They act as the agent itself. |
| spec.schedule.cron | string |  |  | A cron schedule, in UTC. (`^(\S+\s+){4}\S+$`) |
| spec.schedule.webhook | boolean |  |  | Started by `agent-proxy`'s `/trigger/<org>/<agent>`. |
| spec.schedule.goal | string | yes |  | The run's goal. (≤ 4096 characters) |
| spec.evals | list of object |  |  | `service` and `session`: the Evals that test it. |
| spec.evals[].name | name | yes |  | The Eval. |
| spec.evals[].blocks | boolean |  | `False` | The gate: a revision must pass it before it gets traffic. Otherwise it only reports. |
| spec.evals[].minPass | integer |  | `100` | The pass rate it needs, in percent. (1–100) |
| spec.evals[].cron | string |  |  | Also run it against the revision serving, on this schedule, in UTC. Only reports. (`^(\S+\s+){4}\S+$`) |
| spec.card | object |  |  | `service` and `session`: its A2A card, which tells clients what it does. |
| spec.card.description | string |  |  | What it does, for people. (≤ 1024 characters; `^[^\x{E0000}-\x{E007F}]*$`) |
| spec.card.skills | list of object |  |  | Its skills. |
| spec.card.skills[].name | string | yes |  | Its name. (`^[^\x{E0000}-\x{E007F}]*$`) |
| spec.card.skills[].description | string |  |  | What it does. (`^[^\x{E0000}-\x{E007F}]*$`) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 30 && !self.metadata.name.contains('--')` | an Agent's name is a DNS label of at most 30 characters, without '--' (it names clients and sandboxes) |
| spec | `!has(self.fallback) \|\| (has(self.needs.models) && self.fallback.all(m, m in self.needs.models && self.fallback[m] in self.needs.models))` | fallback names Models in needs, on both sides |
| spec | `!has(self.fallback) \|\| self.fallback.all(m, self.fallback[m] != m)` | a Model is not its own fallback |
| spec | `!has(self.idle) \|\| self.archetype == 'session'` | idle is for session agents |
| spec | `!has(self.retain) \|\| self.archetype == 'session'` | retain is for session agents; tasks set task.retain |
| spec | `!has(self.task) \|\| self.archetype == 'task'` | task is for task agents |
| spec | `!has(self.schedule) \|\| self.archetype == 'task'` | schedule is for task agents |
| spec | `!has(self.replicas) \|\| self.archetype == 'service'` | replicas is for service agents |
| spec | `!has(self.schedule) \|\| !has(self.schedule.cron) \|\| !has(self.task) \|\| !has(self.task.input) \|\| self.task.input.size() == 0` | a cron run has no input: nobody gives it one |
| spec | `!has(self.evals) \|\| self.archetype in ['service', 'session']` | evals is for service and session agents |
| spec | `!has(self.evals) \|\| self.evals.all(e, self.evals.filter(f, f.name == e.name).size() == 1)` | an Eval is listed once |
| spec | `!has(self.card) \|\| self.archetype in ['service', 'session']` | card is for service and session agents |
| spec.task.input | `self.all(k, k.matches('^[a-z][a-z0-9_]*$'))` | input names are snake_case |
| spec.schedule | `has(self.cron) != (has(self.webhook) && self.webhook)` | a schedule sets exactly one of cron and webhook: true |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `IdentityReady`, `Granted`, `Recoverable`, `GatewaysReady`, `RevisionReady`, `GatePassed`, `Ready`. |
| status.endpoint | string |  |  | Where it's reached: `https://<agent-proxy's host>/<org>/<agent>`. |
| status.identityClient | string |  |  | Its client's id in the identity provider. |
| status.audience | string |  |  | The audience, or scope, a client asks for in a token to call it. The identity provider's driver decides its form. |
| status.missingGrants | list of string |  |  | Why `Granted` is false. |
| status.heldBy | list of name |  |  | The Holds stopping it, its Org's included. `Ready` is false while there's one. |
| status.revisions | object |  |  | Its revisions. |
| status.revisions.current | object |  |  | The revision serving. |
| status.revisions.current.number | integer |  |  | Its number, counting from 1. A revision that returns keeps its number. |
| status.revisions.current.image | string |  |  | Its image. |
| status.revisions.current.hash | string |  |  | The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. The number before the `-` says how it was made. |
| status.revisions.current.template | string |  |  | The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, such as a gateway's address. |
| status.revisions.current.port | integer |  |  | Where it listens. `spec.port` can already be the next revision's. (1024–65535) |
| status.revisions.current.sandboxes | list of name |  |  | `service`: its sandboxes that have started and are ready. `agent-proxy` sends nothing to any other, and without a `port` nothing at all. A name leaves the list before its sandbox is stopped. |
| status.revisions.current.since | string |  |  | When it started serving (RFC 3339). |
| status.revisions.current.returned | boolean |  |  | It served before and came back, without passing its Evals again. |
| status.revisions.current.replacing | list of object |  |  | Sandboxes that must go, since a host or a credential was taken away. A connection from before can still be open there. Also those of earlier revisions. |
| status.revisions.current.replacing[].sandbox | name |  |  | Its name. |
| status.revisions.current.replacing[].since | string |  |  | Since when it must go (RFC 3339). |
| status.revisions.candidate | object |  |  | A revision being released, or the newest one that didn't pass. |
| status.revisions.candidate.number | integer |  |  | Its number, counting from 1. A revision that returns keeps its number. |
| status.revisions.candidate.image | string |  |  | Its image. |
| status.revisions.candidate.hash | string |  |  | The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. The number before the `-` says how it was made. |
| status.revisions.candidate.template | string |  |  | The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, such as a gateway's address. |
| status.revisions.candidate.port | integer |  |  | Where it listens. `spec.port` can already be the next revision's. (1024–65535) |
| status.revisions.candidate.sandboxes | list of name |  |  | `service`: its sandboxes that have started and are ready. `agent-proxy` sends nothing to any other, and without a `port` nothing at all. A name leaves the list before its sandbox is stopped. |
| status.revisions.candidate.gate | `Pending` \| `Running` \| `Passed` \| `Failed` \| `Errored` |  |  | The result of the Evals that block, together. |
| status.revisions.history | list of object |  |  | The last ten, newest first. One that passed and served can return without passing again. |
| status.revisions.history[].number | integer |  |  | Its number, counting from 1. A revision that returns keeps its number. |
| status.revisions.history[].image | string |  |  | Its image. |
| status.revisions.history[].hash | string |  |  | The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. The number before the `-` says how it was made. |
| status.revisions.history[].template | string |  |  | The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, such as a gateway's address. |
| status.revisions.history[].gate | `Pending` \| `Running` \| `Passed` \| `Failed` \| `Errored` |  |  | What the Evals that block said. |
| status.revisions.history[].since | string |  |  | When it last started serving (RFC 3339). None if it never did. |
| status.revisions.history[].until | string |  |  | When it last stopped serving (RFC 3339). |
| status.revisions.history[].ready | boolean |  |  | Its template and snapshot are kept, so it can return at once. The newest one that served is. |
| status.evals | list of object |  |  | The newest result of each Eval. |
| status.evals[].name | string |  |  | The Eval. |
| status.evals[].revision | integer |  |  | The Agent's revision it tested. |
| status.evals[].source | string |  |  | The Eval's own revision: its ConfigMap's hash, or the specification's commit. |
| status.evals[].state | `Pending` \| `Running` \| `Passed` \| `Failed` \| `Errored` |  |  | Its result. `Errored` says something about the eval, not the agent, and never counts as a pass. |
| status.evals[].passRate | number |  |  | The pass rate, in percent. |
| status.evals[].failed | list of string |  |  | What failed. |
| status.evals[].finishedAt | string |  |  | When (RFC 3339). |
| status.sandboxes | object |  |  | `session` and `task`: its sandboxes. |
| status.sandboxes.running | integer |  |  | Running. |
| status.sandboxes.suspended | integer |  |  | Suspended. |
| status.sandboxes.crashed | integer |  |  | Crashed, and not dealt with yet. |
| status.sandboxes.lastCrash | object |  |  | The newest crash. |
| status.sandboxes.lastCrash.sandbox | string |  |  | The sandbox's name. |
| status.sandboxes.lastCrash.at | string |  |  | When (RFC 3339). |
| status.sandboxes.lastCrash.message | string |  |  | Why, as the sandboxes' driver says. |
| status.sandboxes.lastCrash.outcome | `Restored` \| `Retried` \| `Failed` |  |  | What became of it. `Restored`: a session, from its last snapshot and its history. `Retried`: a run, from its start. `Failed`: a run with no attempt left. |

## Eval

A test of agents: fixed questions with exact checks, or whole conversations graded by a model. Agents list the Evals that test them.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get evals` shows: Used by, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.description | string | yes |  | What it tests. (≤ 1024 characters) |
| spec.cases | object |  |  | Single questions, each with facts the answer must or must not contain. Checked by code, without a model. |
| spec.cases.configMap | name | yes |  | A ConfigMap in the Org's namespace, with `golden.yaml`, `redteam.yaml` or both. |
| spec.conversations | object |  |  | Conversations of several turns with simulated people, graded from their traces by an eval framework. |
| spec.conversations.driver | driver |  | `metis` | The framework's driver. An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere. (≤ 128 characters) |
| spec.conversations.specification | object | yes |  | The folder with the specification, in the framework's own format. |
| spec.conversations.specification.git | object | yes |  | A folder in a git repository. |
| spec.conversations.specification.git.repo | https URL | yes |  | The repository. |
| spec.conversations.specification.git.path | string |  | `.` | The folder. |
| spec.conversations.specification.git.ref | string |  | `main` | A branch, tag or commit. |
| spec.conversations.specification.git.credential | object |  |  | A token, if the repository is private, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org. |
| spec.conversations.specification.git.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.conversations.specification.git.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.conversations.models | object | yes |  | The Models the framework itself uses, granted to the service `eval-runner`. |
| spec.conversations.models.persona | name | yes |  | Plays the people. |
| spec.conversations.models.judge | name | yes |  | Grades the conversations. Never a Model the tested Agent needs: a model is lenient with itself. |
| spec.conversations.mustPass | list of string |  |  | Behaviours of which every graded run must pass, whatever the overall rate: that rate is an average, and hides a single failure. |
| spec.users | list of object | yes |  | Who asks. Tools really run, so these users must own only test data. (at least 1) |
| spec.users[].name | string | yes |  | Its name in the identity provider, as a case's `user` or a persona's `metadata.user` gives it. (≤ 100 characters; `^[A-Za-z0-9][A-Za-z0-9._@-]*$`) |
| spec.users[].role | role | yes |  | Its role. (≤ 128 characters) |
| spec.users[].credential | object | yes |  | Its password, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org. |
| spec.users[].credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.users[].credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.timeout | duration |  | `1h` | A run's time limit; a run over it is `Errored`. A Go duration: `30s`, `15m`, `168h`. |
| spec.retain | duration |  | `720h` | How long a run's report is kept. A Go duration: `30s`, `15m`, `168h`. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')` | an Eval's name is a DNS label |
| spec | `has(self.cases) != has(self.conversations)` | an eval sets exactly one of cases and conversations |
| spec | `self.users.all(u, self.users.filter(v, v.name == u.name).size() == 1)` | user names are unique |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `SourceReady`, `Granted`, `Ready`. |
| status.source | string |  |  | Its revision: the ConfigMap's hash, or the specification's commit. |
| status.usedBy | integer |  |  | How many Agents list it. |

## Loop

A business process run by agents: its goal, how it's measured, its stages, and when a person decides. Grants nothing.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get loops` shows: Suspended, Last run, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.goal | string | yes |  | What it's for, in words: given to every stage's agent. (≤ 4096 characters) |
| spec.targets | list of object |  |  | How the goal is measured, independently of the agents. All must be met; none means one pass through the stages is enough. |
| spec.targets[].name | name | yes |  | Its name. |
| spec.targets[].operation | operation | yes |  | The operation that measures it, with no arguments: `<tool>.<operation>`, with effect `read`, on a Tool that acts as the agent. Called as the service `loop-runner`. (≤ 128 characters) |
| spec.targets[].field | string |  | `value` | The number in its result, as a dotted path. (≤ 128 characters; `^[A-Za-z_][A-Za-z0-9_.]*$`) |
| spec.targets[].min | number |  |  | Met at this or more. |
| spec.targets[].max | number |  |  | Met at this or less. |
| spec.scope | list of name |  |  | What it acts on, as names the Org agrees on. Loops sharing one never run at the same time. |
| spec.priority | integer |  | `50` | Which of the Loops waiting for the same scope goes first: the higher. (0–100) |
| spec.trigger | object | yes |  | What starts a run: exactly one. |
| spec.trigger.cron | string |  |  | A cron schedule, in UTC. (`^(\S+\s+){4}\S+$`) |
| spec.trigger.webhook | boolean |  |  | Started by `agent-proxy`'s `/trigger/<org>/loops/<loop>`; its JSON body is the input. |
| spec.trigger.person | boolean |  |  | Started by a person the AccessPolicy's `loops` allows. The run still acts as the agents, not as them. |
| spec.input | map of object |  |  | What a run is given, by name; all are required. |
| spec.input.<key>.type | `string` \| `number` \| `boolean` |  | `string` | Its type. |
| spec.input.<key>.description | string |  |  | What it is. (≤ 1024 characters) |
| spec.stages | list of object | yes |  | The stages, in order. (at least 1) |
| spec.stages[].name | name | yes |  | Its name. |
| spec.stages[].agent | name | yes |  | A `task` Agent of the Org, without a `schedule`. It gets the goal, the inputs it declares and the results of the stages before it. |
| spec.stages[].goal | string | yes |  | This stage's part of the goal. (≤ 4096 characters) |
| spec.stages[].pause | boolean |  | `False` | Wait for a person to accept its result before going on. |
| spec.budget | object |  |  | What one run may spend. Out of budget with targets unmet, it asks a person. |
| spec.budget.iterations | integer |  | `1` | Passes through the stages. (1–20) |
| spec.budget.time | duration |  | `1h` | Running time; waiting for a person doesn't count. A Go duration: `30s`, `15m`, `168h`. |
| spec.budget.modelTokens | integer |  |  | Model tokens, all stages together. (1–) |
| spec.escalate | object | yes |  | Who decides at a pause, when a stage fails, and when the budget is spent. |
| spec.escalate.to | list of role | yes |  | The roles that may decide. (at least 1) |
| spec.escalate.within | duration |  | `72h` | The run is stopped if nobody decides in this time. A Go duration: `30s`, `15m`, `168h`. |
| spec.suspended | boolean |  | `False` | Starts no run, and stops the current one before its next stage. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')` | a Loop's name is a DNS label |
| spec | `self.stages.all(s, self.stages.filter(t, t.name == s.name).size() == 1)` | stage names are unique |
| spec | `!has(self.targets) \|\| self.targets.all(s, self.targets.filter(t, t.name == s.name).size() == 1)` | target names are unique |
| spec | `!has(self.trigger.cron) \|\| !has(self.input) \|\| self.input.size() == 0` | a cron run has no input: nobody gives it one |
| spec.targets[] | `has(self.min) \|\| has(self.max)` | a target sets min, max or both |
| spec.trigger | `[has(self.cron), has(self.webhook) && self.webhook, has(self.person) && self.person].filter(x, x).size() == 1` | a trigger sets exactly one of cron, webhook: true and person: true |
| spec.input | `self.all(k, k.matches('^[a-z][a-z0-9_]*$'))` | input names are snake_case |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `StateReady`, `AgentsReady`, `Granted`, `Ready`. |
| status.missing | list of string |  |  | Why `AgentsReady` or `Granted` is false. |
| status.heldBy | list of name |  |  | The Holds stopping it: its own, its Org's, or an Agent's in its stages. `Ready` is false while there's one. |
| status.targets | list of object |  |  | The targets. |
| status.targets[].name | string |  |  | Its name. |
| status.targets[].value | number |  |  | The value. |
| status.targets[].met | boolean |  |  | Whether it's met. |
| status.targets[].measuredAt | string |  |  | When (RFC 3339). |
| status.lastRun | object |  |  | The newest run. |
| status.lastRun.id | string |  |  | Its id. |
| status.lastRun.state | `Queued` \| `Running` \| `Waiting` \| `Done` \| `Stopped` \| `Failed` |  |  | Its state. |
| status.lastRun.stage | string |  |  | The stage it's at. |
| status.lastRun.iteration | integer |  |  | The pass it's on, counting from 1. |
| status.lastRun.startedAt | string |  |  | When it started (RFC 3339). |
| status.lastRun.finishedAt | string |  |  | When it finished (RFC 3339). |

## Hold

An emergency stop for an Agent, a Loop or the whole Org. It lives outside git, takes effect at once, and can only stop things.

`loopstrata.org/v1alpha1`, namespaced. `kubectl get holds` shows: Agent, Loop, Org, By, Reason, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.agent | name |  |  | The Agent to stop. It needn't exist yet. |
| spec.loop | name |  |  | The Loop to stop. |
| spec.org | boolean |  |  | Stops every Agent, Loop and Eval of the Org. |
| spec.reason | string | yes |  | Why, for whoever finds it stopped. (≤ 1024 characters) |
| spec.by | string | yes |  | Who created it: their username in Kubernetes, which policies/holds.yaml checks. (≤ 256 characters) |
| spec.until | string |  |  | When it ends by itself (RFC 3339, in UTC); the controller deletes it then. If none, when someone deletes it. (`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| spec | `[has(self.agent), has(self.loop), has(self.org) && self.org].filter(x, x).size() == 1` | a Hold stops exactly one of agent, loop and org: true |
| spec | `self == oldSelf` | a Hold can't be changed: delete it and create another |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `InForce`, `Stopped`, `Ready`. |
| status.since | string |  |  | When `agent-proxy` began refusing (RFC 3339). |
| status.sandboxes | integer |  |  | Sandboxes it suspended or stopped. |

## Drivers

By module, then by provider, from [src/drivers/](../src/drivers/). Only parts of some are built. [DRIVERS.md](DRIVERS.md) says what each
module asks of a driver and how to add one.

| Module | `use` | Driver | Provider | Features | Its Secret holds |
|---|---|---|---|---|---|
| identity | `identity` | [keycloak](../src/drivers/identity/keycloak.py) | Keycloak. An open-source identity provider. Each Org gets a realm, with an issuer of its own. | — | `client-id` and `client-secret` |
| gateways | `models`, `tools` | [agentgateway](../src/drivers/gateways/agentgateway.py) | agentgateway. An open-source gateway for models and MCP tools, in the cluster. Its rules are Kubernetes resources, and each copy reports which it uses. | `openapi`, `org-issuers`, `rate-limits`, `budgets` | none |
| gateways | `models`, `tools` | [akamai-ai-api-manager](../src/drivers/gateways/akamai_ai_api_manager.py) | Akamai AI API Manager. AI Gateway for models and MCP Gateway for tools, with Firewall for AI. | `rate-limits`, `budgets`, `budget-switch`, `cost-budgets`, `usage`, `fallback`, `openapi`, `approvals` | `deploy-key`, `tunnel-token` too, if it reaches backends through a tunnel |
| model_services | — | [anthropic](../src/drivers/model_services/anthropic.py) | Anthropic. The Claude models, at Anthropic's API. | — | `api-key` |
| model_services | — | [openai-compatible](../src/drivers/model_services/openai_compatible.py) | Any OpenAI-compatible service. Anything that speaks OpenAI's API, such as vLLM. | — | With `auth: api-key`, `api-key`. With `auth: oauth`, `client-id` and `client-secret`; or `client-id` and `username` and `password`. With `auth: none`, none |
| knowledge | `knowledge` | [ragflow](../src/drivers/knowledge/ragflow.py) | RAGFlow. An open-source knowledge base. | — | `api-key` |
| memory | `memory` | [okf](../src/drivers/memory/okf.py) | Open Knowledge Format, in a bucket. Each memory is a markdown file. Needs only a bucket. | — | `accessKeyId` and `secretAccessKey` |
| code | `code` | [akamai-functions](../src/drivers/code/akamai_functions.py) | Akamai Agent Sandbox, on Akamai Functions. Short calculations in WebAssembly, at the edge. | `code-sessions`, `direct` | `api-key` |
| code | `code` | [substrate](../src/drivers/code/substrate.py) | Substrate. Generated code in gVisor sandboxes of its own, with your libraries and files kept between calls. | `code-sessions`, `direct` | none |
| sandboxes | `sandboxes` | [substrate](../src/drivers/sandboxes/substrate.py) | Substrate. Agents in gVisor sandboxes that can be suspended and woken. | `suspend` | none |
| history | `history`, `audit` | [s3](../src/drivers/history/s3.py) | Any S3-compatible bucket. Each turn, run and audit record is an object in a bucket. | — | `accessKeyId` and `secretAccessKey` |
| state | `state` | [postgresql](../src/drivers/state/postgresql.py) | PostgreSQL. A database of your own. | — | `url`, the connection string |
| traces | an Org's `traces` | [langfuse](../src/drivers/traces/langfuse.py) | Langfuse. An open-source trace store. Each Org needs one of its own. | — | `public-key` and `secret-key`, a key of the Org's project. Either it has the permissions `Application`, which can't read traces, or `url` accepts new traces only, and `checkUrl` is set |
| traces | an Org's `traces` | [otlp](../src/drivers/traces/otlp.py) | Any OpenTelemetry store. Traces are sent over HTTP, and not read back. | — | any: each key is a header, and its value that header's |
| evals | — | [metis](../src/drivers/evals/metis.py) | METIS. Plays customers and grades the conversations from their traces. | — | none |

### gateways: agentgateway

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.namespace | name |  | `loopstrata-gateways` | The namespace of its Gateway. The driver writes its routes and policies there, and the controller needs rights there. |
| config.gateway | name |  | `gateway` | The name of its Gateway, of the class `agentgateway`. |
| config.port | integer |  | `80` | The port of the Gateway's listener, on each copy. (1–65535) |
| config.counter | object |  |  | Where all copies of the gateway count together, for limits and for budgets in tokens: Envoy's `ratelimit`. counter.yaml, beside the driver, installs one. Without this setting, the driver enforces neither, so what needs them is refused. |
| config.counter.namespace | name | yes |  | Its namespace. It isn't the Gateway's, where the controller can read Secrets, or an Org's. |
| config.counter.service | name |  | `ratelimit` | The name of its Service. |
| config.counter.port | integer |  | `8081` | The port of its Service, for gRPC. (1–65535) |
| config.openapi | object |  |  | For Tools with an `openapi` backend. Each gets a small gateway of its own, which turns the calls into calls of its API. Without this setting, the driver leaves these Tools out. |
| config.openapi.namespace | name | yes |  | A namespace for the small gateways only. It holds no Secrets, and isn't an Org's or the Gateway's. policies/controller-openapi.yaml makes one, with the controller's rights. |
| config.openapi.image | string | yes |  | The image of agentgateway, with its digest, in the version that the Gateway runs: `<image>@sha256:<digest>`. Another image gives each Tool a new small gateway. (≤ 512 characters; `^[a-z0-9][a-zA-Z0-9._:/-]*@sha256:[0-9a-f]{64}$`) |
| config.openapi.toolsPerOrg | integer |  | `20` | The most `openapi` Tools that one Org can have here, since all Orgs share the namespace. Of more, the first by name are served. (1–1000) |

### gateways: akamai-ai-api-manager

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.project | string | yes |  | The project to deploy to. |
| config.environment | string |  | `main` | The project's environment. |
| config.batch | duration |  | `60s` | Changes within this window become one deploy. A Go duration: `30s`, `15m`, `168h`. |
| config.firewall | object |  |  | Firewall for AI. |
| config.firewall.prompt | `off` \| `monitor` \| `block` |  | `block` | On every prompt. |
| config.firewall.answer | `off` \| `monitor` \| `block` |  | `block` | On every answer. |
| config.masking | object |  |  | Personal data and secrets, found by their pattern in the gateway itself. Names and street addresses aren't found. |
| config.masking.prompt | `off` \| `monitor` \| `mask` \| `block` |  | `off` | At the model gateway: in what agents send to models, tools' results included. |
| config.masking.answer | `off` \| `monitor` \| `mask` \| `block` |  | `off` | At the model gateway: in what models answer, the arguments of tool calls included. |
| config.masking.toolResult | `off` \| `monitor` \| `mask` \| `block` |  | `off` | At the tool gateway: in what tools return. |
| config.masking.types | list of string | yes |  | What to look for. (at least 1) |

- masking needs prompt, answer or toolResult: with all of them off, it does nothing

### model_services: openai-compatible

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.auth | `api-key` \| `oauth` \| `none` |  | `api-key` | How the gateway signs in: with a fixed key, with a token it gets for itself at `tokenUrl` and renews, or not at all. |
| config.tokenUrl | URL |  |  | `oauth`: where the gateway exchanges the credential for a token. |
| config.scope | string |  |  | `oauth`: the scope to ask for, if the service needs one. |
| config.audience | string |  |  | `oauth`: the audience to ask for, if the service needs one. |

- auth: oauth needs a tokenUrl, and only it has one

- scope and audience are for auth: oauth

- tokenUrl is https: the credential is sent to it

### knowledge: ragflow

Settings, in a Knowledge's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.config.method | `general` \| `qa` \| `manual` \| `paper` \| `book` \| `laws` \| `table` |  | `general` | How documents are split: RAGFlow's built-in parsers, by its names. |
| spec.config.tokens | integer |  |  | Tokens a chunk, with the method `general`; 512 if not given. (64–8192) |

- tokens is only for the method general: RAGFlow's others split by the document's structure

### memory: okf

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.prefix | string |  |  | What every object's name starts with, if the bucket holds other things too. (≤ 256 characters; `^[A-Za-z0-9][A-Za-z0-9._/-]*/$`) |
| config.region | string |  | `us-east-1` | The region requests are signed for. |

### code: substrate

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.code | object |  |  | For `use.code`: the sandboxes generated code runs in. |
| config.code.image | image@digest |  |  | What the code runs in, by digest: a copy of the layer's own image with your libraries added. The layer's own if none, which has Python with pandas, and Node.js. |
| config.code.cpu | string |  | `1` | Each sandbox's CPU. (`^[0-9]+(\.[0-9]+)?(m\|Ki\|Mi\|Gi\|Ti)?$`) |
| config.code.memory | string |  | `1Gi` | Each sandbox's memory. (`^[0-9]+(\.[0-9]+)?(m\|Ki\|Mi\|Gi\|Ti)?$`) |
| config.code.idle | duration |  | `5m` | With `keep: session`: suspend a sandbox after this long without a call; the next one wakes it. A Go duration: `30s`, `15m`, `168h`. |
| config.code.retain | duration |  | `24h` | With `keep: session`: delete a suspended sandbox, and its files, after this long. A Go duration: `30s`, `15m`, `168h`. |

### history: s3

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.prefix | string |  |  | What every object's name starts with, if the bucket holds other things too. (≤ 256 characters; `^[A-Za-z0-9][A-Za-z0-9._/-]*/$`) |
| config.region | string |  | `us-east-1` | The region requests are signed for. |

### state: postgresql

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.retain | duration |  | `8760h` | How long finished runs and decisions are kept. A Go duration: `30s`, `15m`, `168h`. |

### traces: langfuse

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.checkUrl | URL |  |  | Langfuse's own address, for the controller's checks, if the key can read traces. Then `url` is a gateway's, which accepts new traces and refuses all else. It has another host than `url`, and agents can't reach it. (≤ 2048 characters) |

- checkUrl is https, or http for a Service in the cluster: the key is sent to it

### traces: otlp

Settings, in its provider's `config`:

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| config.headers | map of string |  |  | Headers that aren't secret, such as a project's name. |
