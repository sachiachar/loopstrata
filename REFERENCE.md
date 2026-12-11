# Field reference

Every kind's fields, rules and status, generated from [schema/model.py](schema/model.py) by
`schema/generate.py`: edit there. [DATA-MODEL.md](DATA-MODEL.md) explains how the kinds fit
together; the CRDs are in [crds/](crds/).

Types: a **name** is a DNS label (`^[a-z]([-a-z0-9]*[a-z0-9])?$`, at most 63 characters); an
**operation** is `<tool>.<operation>`; a **duration** is a Go duration (`30s`, `15m`, `168h`); a
**quantity** is a Kubernetes quantity (`500m`, `2Gi`). Every list holds at most 256 items unless
given, and every map at most 512 keys.

| Kind | Scope | Is |
|---|---|---|
| [Platform](#platform) | Cluster | Which identity provider, gateways, knowledge base, tracing and runtime this platform uses. One, named `default`. |
| [AIGateway](#aigateway) | Cluster | A gateway for model calls: its model providers, Firewall for AI and default limits. The controller renders and deploys its configuration. |
| [MCPGateway](#mcpgateway) | Cluster | A gateway for tool calls: how it reaches backends and which MCP version it serves. The controller renders and deploys its configuration. |
| [Org](#org) | Cluster | A customer. Its name is its namespace, its identity provider's organization and its atespace. |
| [EgressProfile](#egressprofile) | Cluster | Named hosts a sandbox may reach, and credentials added outside it. The security owner's. |
| [Model](#model) | Cluster | A model agents may be granted, at one of an AIGateway's providers. No key is ever in a Model. |
| [Tool](#tool) | Namespaced | A capability published on the Org's MCPGateway as `<tool>.<operation>`: a business API's operations, an MCP server, a Knowledge's search or the code sandbox. |
| [Knowledge](#knowledge) | Namespaced | Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`. |
| [AccessPolicy](#accesspolicy) | Namespaced | Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's. |
| [Agent](#agent) | Namespaced | An agent: how it runs, what it's written in, what it needs, and how it's released and reached. |

## Platform

Which identity provider, gateways, knowledge base, tracing and runtime this platform uses. One, named `default`.

`agent-layer.io/v1alpha1`, cluster. `kubectl get platforms` shows: Identity, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.identity | object | yes |  | The identity provider users sign in with. |
| spec.identity.provider | `casdoor` \| `keycloak` \| `entra` | yes |  | Its driver. |
| spec.identity.issuer | https URL | yes |  | The OIDC issuer. |
| spec.identity.credential | object | yes |  | The administrator the driver signs in as, in the controller's namespace. |
| spec.identity.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.identity.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.gateways | object | yes |  | The default gateways, for Orgs that name none. |
| spec.gateways.ai | name | yes |  | An AIGateway. |
| spec.gateways.mcp | name | yes |  | An MCPGateway. |
| spec.knowledge | object | yes |  | The knowledge base. |
| spec.knowledge.provider | `ragflow` | yes |  | Its driver. |
| spec.knowledge.url | URL | yes |  | Its address. |
| spec.knowledge.credential | object | yes |  | Its API key, in the controller's namespace. |
| spec.knowledge.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.knowledge.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.observability | object | yes |  | Where traces go. |
| spec.observability.provider | `langfuse` | yes |  | Its driver. |
| spec.observability.url | https URL | yes |  | Its address. |
| spec.observability.credential | object | yes |  | Its administrator, in the controller's namespace. |
| spec.observability.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.observability.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.runtime | object |  |  | What runs the sandboxes. |
| spec.runtime.provider | `substrate` |  | `substrate` | Its driver. |
| spec.runtime.sandboxClass | `gvisor` |  | `gvisor` | The sandbox technology. |
| spec.runtime.api | URL |  | `https://api.ate-system.svc.cluster.local:443` | Its API. |
| spec.agents | object | yes |  | How agents are reached. |
| spec.agents.domain | string | yes |  | `agent-proxy`'s host: agents are at `https://<domain>/<org>/<agent>`. (`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`) |
| spec.frontEnds | list of object |  |  | Front ends. |
| spec.frontEnds[].name | name | yes |  | Its name, as Agents refer to it. |
| spec.frontEnds[].audience | string |  | `agent-{agent}-{org}` | The audience it exchanges users' tokens for; `{agent}` and `{org}` are filled in. |
| spec.frontEnds[].registration | URL |  |  | Where agents are registered with it, if it keeps a list. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name == 'default'` | there is one Platform, named default |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `IdentityReachable`, `KnowledgeReachable`, `ObservabilityReachable`, `RuntimeReachable`, `Ready`. |

## AIGateway

A gateway for model calls: its model providers, Firewall for AI and default limits. The controller renders and deploys its configuration.

`agent-layer.io/v1alpha1`, cluster. `kubectl get aigateways` shows: URL, Deployed, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.provider | `akamai-ai-api-manager` | yes |  | The gateway product's driver. |
| spec.url | https URL | yes |  | Its address. |
| spec.deployment | object | yes |  | Where and how the driver deploys this gateway. |
| spec.deployment.project | string | yes |  | The gateway product's project. |
| spec.deployment.environment | string |  | `main` | The project's environment. |
| spec.deployment.batch | duration |  | `60s` | Changes within this window become one deploy. A Go duration: `30s`, `15m`, `168h`. |
| spec.deployment.credential | object | yes |  | The deploy key, in the controller's namespace. |
| spec.deployment.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.deployment.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.accepts | object | yes |  | The tokens it accepts: the Platform's issuer, this audience. |
| spec.accepts.audience | name | yes |  | The audience. |
| spec.providers | list of object | yes |  | Model providers. (at least 1) |
| spec.providers[].name | name | yes |  | Its name, as Models refer to it. |
| spec.providers[].url | URL | yes |  | Its API's address. |
| spec.providers[].credential | object | yes |  | Its key, in the controller's namespace; copied into the gateway's variables. |
| spec.providers[].credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.providers[].credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.firewall | object |  |  | Firewall for AI. |
| spec.firewall.prompt | `off` \| `monitor` \| `block` |  | `block` | On every prompt. |
| spec.firewall.answer | `off` \| `monitor` \| `block` |  | `block` | On every answer. |
| spec.defaults | object |  |  | Limits for agents whose AccessPolicy sets none. |
| spec.defaults.perUser | object |  |  | Per user, per agent. |
| spec.defaults.perUser.requestsPerMinute | integer |  |  | Requests a minute. (1–) |
| spec.defaults.perUser.modelTokensPerDay | integer |  |  | Model tokens a day, prompt and answer. (1–) |
| spec.tracing | object |  |  | Tracing on the gateway. |
| spec.tracing.openTelemetry | boolean |  | `True` | Continue the caller's `traceparent` in the gateway's spans. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| spec | `self.providers.all(p, self.providers.filter(q, q.name == p.name).size() == 1)` | provider names are unique |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Rendered`, `Deployed`, `Reachable`, `Ready`. |
| status.url | string |  |  | The gateway's address. |
| status.renderedHash | string |  |  | The hash of the configuration last rendered. |
| status.deployedHash | string |  |  | The hash the live gateway reports. |
| status.deployedAt | string |  |  | When the live configuration was deployed (RFC 3339). |

## MCPGateway

A gateway for tool calls: how it reaches backends and which MCP version it serves. The controller renders and deploys its configuration.

`agent-layer.io/v1alpha1`, cluster. `kubectl get mcpgateways` shows: URL, Deployed, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.provider | `akamai-ai-api-manager` | yes |  | The gateway product's driver. |
| spec.url | https URL | yes |  | Its address. |
| spec.deployment | object | yes |  | Where and how the driver deploys this gateway. |
| spec.deployment.project | string | yes |  | The gateway product's project. |
| spec.deployment.environment | string |  | `main` | The project's environment. |
| spec.deployment.batch | duration |  | `60s` | Changes within this window become one deploy. A Go duration: `30s`, `15m`, `168h`. |
| spec.deployment.credential | object | yes |  | The deploy key, in the controller's namespace. |
| spec.deployment.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.deployment.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.accepts | object | yes |  | The tokens it accepts: the Platform's issuer, this audience. |
| spec.accepts.audience | name | yes |  | The audience. |
| spec.protocol | `2026-07-28` |  | `2026-07-28` | The MCP version it serves. |
| spec.backends | object |  |  | How it reaches backends inside the cluster. |
| spec.backends.tunnel | object |  |  | A tunnel from the gateway into the cluster. |
| spec.backends.tunnel.credential | object | yes |  | The tunnel's token, in the controller's namespace. |
| spec.backends.tunnel.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.backends.tunnel.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.tracing | object |  |  | Tracing on the gateway. |
| spec.tracing.openTelemetry | boolean |  | `True` | Continue the caller's `traceparent` in the gateway's spans. |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Rendered`, `Deployed`, `Reachable`, `Ready`. |
| status.url | string |  |  | The gateway's address. |
| status.renderedHash | string |  |  | The hash of the configuration last rendered. |
| status.deployedHash | string |  |  | The hash the live gateway reports. |
| status.deployedAt | string |  |  | When the live configuration was deployed (RFC 3339). |

## Org

A customer. Its name is its namespace, its identity provider's organization and its atespace.

`agent-layer.io/v1alpha1`, cluster. `kubectl get orgs` shows: Display name, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.displayName | string | yes |  | Its name, for people. (≤ 100 characters) |
| spec.roles | list of role | yes |  | The roles its users may have. Users and their roles are managed in the identity provider. (at least 1) |
| spec.defaultEgress | list of name |  |  | EgressProfiles for Agents that name none. |
| spec.gateways | object |  |  | Gateways of its own, instead of the Platform's defaults. |
| spec.gateways.ai | name |  |  | An AIGateway. |
| spec.gateways.mcp | name |  |  | An MCPGateway. |
| spec.limits | object |  |  | Ceilings for the whole Org. |
| spec.limits.agents | integer |  |  | Agents. (0–) |
| spec.limits.modelTokensPerDay | integer |  |  | Model tokens a day, all agents together. (1–) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `!(self.metadata.name in ['default', 'agent-layer-system', 'ate-system', 'argocd']) && !self.metadata.name.startsWith('kube-')` | an Org's name becomes a namespace: not a reserved one |
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 30` | an Org's name is a DNS label of at most 30 characters |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `NamespaceReady`, `IdentityReady`, `AtespaceReady`, `ObservabilityReady`, `Ready`. |
| status.namespace | string |  |  | Its namespace. |
| status.atespace | string |  |  | Its Substrate atespace. |
| status.identityOrganization | string |  |  | Its organization in the identity provider. |

## EgressProfile

Named hosts a sandbox may reach, and credentials added outside it. The security owner's.

`agent-layer.io/v1alpha1`, cluster. `kubectl get egressprofiles` shows: Internal, Used by, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.internal | boolean |  | `False` | May name hosts inside the cluster and use plain http. |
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
| spec.rules[].credential.secret | object | yes |  | Where the credential is, in the Agent's Org namespace. |
| spec.rules[].credential.secret.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.rules[].credential.secret.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| spec | `self.internal \|\| self.rules.all(r, has(r.https))` | plain http only in a profile marked internal |
| spec | `self.internal \|\| self.rules.all(r, (has(r.https) ? r.https.hosts : r.http.hosts).all(h, !h.endsWith('.svc') && !h.endsWith('.cluster.local') && h != 'localhost'))` | hosts inside the cluster only in a profile marked internal |
| spec.rules[] | `has(self.https) != has(self.http)` | a rule sets exactly one of https and http |
| spec.rules[] | `!has(self.credential) \|\| !(has(self.https) ? self.https.hosts : self.http.hosts).exists(h, h.startsWith('*'))` | no wildcard host on a rule that adds a credential: every matching host would receive it |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Valid`, `Ready`. |
| status.usedBy | integer |  |  | How many Agents use it. |

## Model

A model agents may be granted, at one of an AIGateway's providers. No key is ever in a Model.

`agent-layer.io/v1alpha1`, cluster. `kubectl get models` shows: Provider, Upstream, Fallback, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.gateway | name |  |  | Its AIGateway; the Platform's default if none. |
| spec.provider | name | yes |  | One of the AIGateway's providers. |
| spec.upstream | string | yes |  | The model's name at the provider. |
| spec.api | `openai-chat` \| `anthropic-messages` |  | `openai-chat` | The format agents call it in. |
| spec.fallback | name |  |  | The Model that answers when its provider fails, for agents granted both. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `!has(self.spec.fallback) \|\| self.spec.fallback != self.metadata.name` | a Model is not its own fallback |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Available`, `Ready`. |

## Tool

A capability published on the Org's MCPGateway as `<tool>.<operation>`: a business API's operations, an MCP server, a Knowledge's search or the code sandbox.

`agent-layer.io/v1alpha1`, namespaced. `kubectl get tools` shows: Acts as, Published, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.description | string | yes |  | What it does: models read it to choose tools. (≤ 1024 characters) |
| spec.backend | object | yes |  | What serves it: exactly one. |
| spec.backend.openapi | object |  |  | A business API, from its OpenAPI document. |
| spec.backend.openapi.url | URL | yes |  | The OpenAPI document; operations are its operationIds. |
| spec.backend.mcp | object |  |  | An existing MCP server. |
| spec.backend.mcp.url | URL | yes |  | Its address. |
| spec.backend.knowledge | object |  |  | A Knowledge's search. Set by the controller only. |
| spec.backend.knowledge.name | name | yes |  | The Knowledge. |
| spec.backend.codeSandbox | object |  |  | The code sandbox. |
| spec.backend.codeSandbox.runtime | `akamai-functions` \| `substrate` | yes |  | Where code runs. |
| spec.backend.codeSandbox.language | `python` \| `typescript` |  | `python` | The language. |
| spec.backend.codeSandbox.hosts | list of string |  |  | What the generated code may reach; nothing if empty. |
| spec.backend.codeSandbox.keep | `none` \| `session` |  | `none` | How long its data is kept: `none`, or for one conversation. |
| spec.backend.codeSandbox.timeout | duration |  | `30s` | A run's time limit. A Go duration: `30s`, `15m`, `168h`. |
| spec.actsAs | `user` \| `agent` |  | `user` | Whose identity the backend sees: the user's, or the agent's own (the same for every user). |
| spec.operations | map of object | yes |  | The operations published, by name. (at least 1) |
| spec.operations.<key>.description | string |  |  | Overrides the backend's description. (≤ 1024 characters) |
| spec.operations.<key>.write | boolean |  | `False` | It changes something. Information only, for now. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')` | a Tool's name is a DNS label: no dots, which separate tool and operation |
| spec.backend | `[has(self.openapi), has(self.mcp), has(self.knowledge), has(self.codeSandbox)].filter(x, x).size() == 1` | a backend sets exactly one of openapi, mcp, knowledge and codeSandbox |
| spec.backend.codeSandbox | `self.runtime != 'akamai-functions' \|\| duration(self.timeout) <= duration('30s')` | on akamai-functions a run is stopped at 30s |
| spec.operations | `self.all(k, k.matches('^[a-z][a-z0-9_]*$'))` | operation names are snake_case |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `OperationsFound`, `Published`, `Ready`. |
| status.found | list of string |  |  | The operations the backend offers. |

## Knowledge

Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`.

`agent-layer.io/v1alpha1`, namespaced. `kubectl get knowledges` shows: Documents, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.description | string | yes |  | What it holds: becomes the search tool's description. (≤ 1024 characters) |
| spec.sources | list of object | yes |  | The sources. (at least 1) |
| spec.sources[].git | object |  |  | A folder in a git repository. |
| spec.sources[].git.repo | https URL | yes |  | The repository. |
| spec.sources[].git.path | string |  | `.` | The folder. |
| spec.sources[].git.ref | string |  | `main` | A branch, tag or commit. |
| spec.sources[].git.credential | object |  |  | A token, if the repository is private, in the Org's namespace. |
| spec.sources[].git.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.sources[].git.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.sources[].bucket | object |  |  | A prefix in an S3-compatible bucket. |
| spec.sources[].bucket.url | https URL | yes |  | The bucket: `https://<endpoint>/<bucket>`. |
| spec.sources[].bucket.prefix | string |  | `` | The prefix. |
| spec.sources[].bucket.credential | object | yes |  | Access keys, in the Org's namespace. |
| spec.sources[].bucket.credential.name | string | yes |  | The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile. (≤ 253 characters; `^[-a-z0-9{}]+$`) |
| spec.sources[].bucket.credential.key | string | yes |  | The key in the Secret. (≤ 253 characters; `^[-._a-zA-Z0-9]+$`) |
| spec.embedding | object | yes |  | How documents are embedded. |
| spec.embedding.model | string | yes |  | The knowledge base's embedding model. |
| spec.chunking | object |  |  | How documents are split. |
| spec.chunking.method | `naive` \| `qa` \| `manual` \| `paper` \| `book` \| `laws` \| `table` |  | `naive` | The knowledge base's method. |
| spec.chunking.tokens | integer |  | `512` | Tokens a chunk. (64–8192) |
| spec.refresh | duration |  | `1h` | How often sources are checked for changes; at least 5m. A Go duration: `30s`, `15m`, `168h`. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `size(self.metadata.name) <= 53` | the Tool knowledge-<name> must be a valid name |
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

## AccessPolicy

Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's.

`agent-layer.io/v1alpha1`, namespaced. `kubectl get accesspolicies` shows: Published, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.roles | map of list of role |  |  | For each operation `<tool>.<operation>`, the roles that may use it through any agent. |
| spec.agents | map of object |  |  | For each Agent, by name, what it's granted. |
| spec.agents.<key>.tools | list of operation |  |  | Operations. |
| spec.agents.<key>.models | list of name |  |  | Models. |
| spec.agents.<key>.perUser | object |  |  | Per user of this agent; the AIGateway's defaults if none. |
| spec.agents.<key>.perUser.requestsPerMinute | integer |  |  | Requests a minute. (1–) |
| spec.agents.<key>.perUser.modelTokensPerDay | integer |  |  | Model tokens a day, prompt and answer. (1–) |
| spec.agents.<key>.budget | object |  |  | A daily ceiling for the agent, all users together. |
| spec.agents.<key>.budget.modelTokensPerDay | integer | yes |  | Model tokens a day. (1–) |
| spec.agents.<key>.budget.then | name | yes |  | The Model every call goes to once it's spent; it must be granted too. |
| spec.services | map of object |  |  | For each platform service (the eval gate, the knowledge ingester), what it's granted. |
| spec.services.<key>.tools | list of operation |  |  | Operations. |
| spec.services.<key>.models | list of name |  |  | Models. |
| spec.services.<key>.perUser | object |  |  | Per user of this agent; the AIGateway's defaults if none. |
| spec.services.<key>.perUser.requestsPerMinute | integer |  |  | Requests a minute. (1–) |
| spec.services.<key>.perUser.modelTokensPerDay | integer |  |  | Model tokens a day, prompt and answer. (1–) |
| spec.services.<key>.budget | object |  |  | A daily ceiling for the agent, all users together. |
| spec.services.<key>.budget.modelTokensPerDay | integer | yes |  | Model tokens a day. (1–) |
| spec.services.<key>.budget.then | name | yes |  | The Model every call goes to once it's spent; it must be granted too. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name == 'default'` | one AccessPolicy per Org, named default |
| spec.roles | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?\.[a-z][a-z0-9_]*$'))` | keys are <tool>.<operation> |
| spec.agents | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | keys are Agent names |
| spec.agents.<key> | `!has(self.budget) \|\| (has(self.models) && self.budget.then in self.models)` | a budget's fallback model is granted too |
| spec.services | `self.all(k, k.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$'))` | keys are names |
| spec.services.<key> | `!has(self.budget) \|\| (has(self.models) && self.budget.then in self.models)` | a budget's fallback model is granted too |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `Published`, `Ready`. |
| status.hash | string |  |  | The hash of the version the gateways enforce. |
| status.unknown | list of string |  |  | References to nothing: allowed, reported. |

## Agent

An agent: how it runs, what it's written in, what it needs, and how it's released and reached.

`agent-layer.io/v1alpha1`, namespaced, short name `ag`. `kubectl get agents` shows: Archetype, Runtime, Revision, Ready, Age.

### Spec

| Field | Type | Required | Default | Description |
|---|---|---|---|---|
| spec.archetype | `service` \| `session` \| `task` \| `scheduled` | yes |  | How it runs. |
| spec.runtime | `native` \| `pydantic-ai` \| `langgraph` \| `adk` \| `openai-agents` \| `claude-agent-sdk` \| `harness` | yes |  | What it's written in. |
| spec.image | image@digest | yes |  | Its image, by digest. |
| spec.port | integer |  | `8080` | Where it listens in its sandbox. (1024–65535) |
| spec.resources | object |  |  | Its sandbox's limits. |
| spec.resources.cpu | quantity |  | `1` | CPU. |
| spec.resources.memory | quantity |  | `1Gi` | Memory. |
| spec.settings | object (free-form) |  |  | Given to the agent as `AGENT_SETTINGS` (JSON, at most 30 KiB). Free-form. |
| spec.needs | object |  |  | What it needs. Checked against the AccessPolicy; grants nothing. |
| spec.needs.tools | list of operation |  |  | Operations. |
| spec.needs.models | list of name |  |  | Models. |
| spec.egress | list of name |  |  | EgressProfiles; the Org's `defaultEgress` if none. |
| spec.idle | duration |  |  | `session`: suspend a sandbox after this long without a message. A Go duration: `30s`, `15m`, `168h`. |
| spec.retain | duration |  |  | `session`: delete a suspended sandbox after this long. A Go duration: `30s`, `15m`, `168h`. |
| spec.task | object |  |  | `task` and `scheduled`: a run's result. |
| spec.task.result | string |  | `/workspace/out` | The folder holding the result. (`^/workspace(/.*)?$`) |
| spec.task.retain | duration |  | `24h` | How long a finished run is kept. A Go duration: `30s`, `15m`, `168h`. |
| spec.schedule | object |  |  | `scheduled`: what starts a run. Runs act as the agent itself. |
| spec.schedule.cron | string |  |  | A cron schedule, in UTC. (`^(\S+\s+){4}\S+$`) |
| spec.schedule.webhook | boolean |  |  | Started by `agent-proxy`'s `/trigger/<org>/<agent>`. |
| spec.schedule.goal | string | yes |  | The run's goal. (≤ 4096 characters) |
| spec.release | object |  |  | `service` and `session`: how a new revision takes over. |
| spec.release.gate | object |  |  | The eval gate a revision must pass before it gets traffic. |
| spec.release.gate.cases | name | yes |  | A ConfigMap of eval cases, in the Org's namespace. |
| spec.release.gate.minPass | integer |  | `100` | The share of cases that must pass, in percent. (1–100) |
| spec.expose | object |  |  | `service` and `session`: who reaches it. |
| spec.expose.frontEnds | list of name |  |  | The Platform's front ends it's registered with. |
| spec.expose.card | object |  |  | Its A2A card. |
| spec.expose.card.description | string |  |  | What it does, for people. (≤ 1024 characters) |
| spec.expose.card.skills | list of object |  |  | Its skills. |
| spec.expose.card.skills[].name | string | yes |  | Its name. |
| spec.expose.card.skills[].description | string |  |  | What it does. |

### Rules

Checked by the API server when the resource is applied (CEL).

| On | Rule | Message |
|---|---|---|
| metadata | `self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$') && size(self.metadata.name) <= 30` | an Agent's name is a DNS label of at most 30 characters (it names clients and sandboxes) |
| spec | `self.runtime != 'harness' \|\| self.archetype in ['task', 'scheduled']` | the harness runtime runs only tasks |
| spec | `!has(self.idle) \|\| self.archetype == 'session'` | idle is for session agents |
| spec | `!has(self.retain) \|\| self.archetype == 'session'` | retain is for session agents; tasks set task.retain |
| spec | `!has(self.task) \|\| self.archetype in ['task', 'scheduled']` | task is for task and scheduled agents |
| spec | `has(self.schedule) == (self.archetype == 'scheduled')` | a scheduled agent has a schedule, and only it |
| spec | `!has(self.release) \|\| self.archetype in ['service', 'session']` | release is for service and session agents |
| spec | `!has(self.expose) \|\| self.archetype in ['service', 'session']` | expose is for service and session agents |
| spec.schedule | `has(self.cron) != (has(self.webhook) && self.webhook)` | a schedule sets exactly one of cron and webhook: true |

### Status

| Field | Type |  |  | Description |
|---|---|---|---|---|
| status.observedGeneration | integer |  |  | The generation of the spec the status describes. |
| status.conditions | list of condition |  |  | In order: `IdentityReady`, `Granted`, `GatewaysReady`, `RevisionReady`, `GatePassed`, `Ready`. |
| status.endpoint | string |  |  | Where it's reached: `https://<agents domain>/<org>/<agent>`. |
| status.identityClient | string |  |  | Its client in the identity provider: `agent-<agent>-<org>`. |
| status.missingGrants | list of string |  |  | Why `Granted` is false. |
| status.revisions | object |  |  | Its revisions. |
| status.revisions.current | object |  |  | The revision serving. |
| status.revisions.current.number | integer |  |  | Its number, counting from 1. |
| status.revisions.current.image | string |  |  | Its image. |
| status.revisions.current.since | string |  |  | When it started serving (RFC 3339). |
| status.revisions.candidate | object |  |  | A revision being released. |
| status.revisions.candidate.number | integer |  |  | Its number. |
| status.revisions.candidate.image | string |  |  | Its image. |
| status.revisions.candidate.gate | `Pending` \| `Running` \| `Passed` \| `Failed` |  |  | The gate's result. |
| status.sandboxes | object |  |  | `session` and `task`: its sandboxes. |
| status.sandboxes.running | integer |  |  | Running. |
| status.sandboxes.suspended | integer |  |  | Suspended. |
