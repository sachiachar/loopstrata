"""agent-layer's data model: the one source for every kind's schema.

`python schema/generate.py` writes the CRDs (crds/) and the field reference (REFERENCE.md) from
this file, and checks the examples against them. Edit here, never the generated files.
"""

GROUP = "agent-layer.io"
VERSION = "v1alpha1"

# --- building blocks -------------------------------------------------------------------------


def string(desc, pattern=None, enum=None, default=None, max_length=None, min_length=None):
    s = {"type": "string", "description": desc}
    if pattern:
        s["pattern"] = pattern
    if enum:
        s["enum"] = enum
    if default is not None:
        s["default"] = default
    if max_length:
        s["maxLength"] = max_length
    if min_length:
        s["minLength"] = min_length
    return s


def integer(desc, minimum=None, maximum=None, default=None):
    s = {"type": "integer", "description": desc}
    if minimum is not None:
        s["minimum"] = minimum
    if maximum is not None:
        s["maximum"] = maximum
    if default is not None:
        s["default"] = default
    return s


def boolean(desc, default=None):
    s = {"type": "boolean", "description": desc}
    if default is not None:
        s["default"] = default
    return s


def array(items, desc, min_items=None, max_items=256, unique=False):
    # Every list has a maximum: Kubernetes rejects CEL rules whose cost it can't bound.
    s = {"type": "array", "description": desc, "items": items}
    if min_items is not None:
        s["minItems"] = min_items
    if max_items is not None:
        s["maxItems"] = max_items
    if unique:
        s["x-kubernetes-list-type"] = "set"
    return s


def mapping(values, desc, key_rule=None, min_props=None, max_props=512):
    s = {"type": "object", "description": desc, "additionalProperties": values, "maxProperties": max_props}
    if min_props is not None:
        s["minProperties"] = min_props
    if key_rule:
        s["x-kubernetes-validations"] = [key_rule]
    return s


def obj(desc, props, required=(), rules=(), default=None):
    s = {"type": "object", "description": desc, "properties": props}
    if required:
        s["required"] = list(required)
    if rules:
        s["x-kubernetes-validations"] = [{"rule": r, "message": m} for r, m in rules]
    if default is not None:
        s["default"] = default
    return s


def free(desc):
    return {"type": "object", "description": desc, "x-kubernetes-preserve-unknown-fields": True}


# Common types. Names are DNS labels; references are by name, in the same namespace for
# namespaced kinds; durations are Go durations (CEL compares them with duration()).
NAME = r"^[a-z]([-a-z0-9]*[a-z0-9])?$"
OPERATION_REF = r"^[a-z]([-a-z0-9]*[a-z0-9])?\.[a-z][a-z0-9_]*$"   # <tool>.<operation>
ROLE = r"^[a-z][a-z0-9_-]*$"                                        # as the identity provider has it
DURATION = r"^([0-9]+(s|m|h))+$"
URL = r"^https?://[^\s]+$"
HTTPS_URL = r"^https://[^\s]+$"
QUANTITY = r"^[0-9]+(\.[0-9]+)?(m|Ki|Mi|Gi|Ti)?$"
DIGEST_IMAGE = r"^[^\s@]+@sha256:[a-f0-9]{64}$"


def name(desc, **kw):
    return string(desc, pattern=NAME, max_length=63, **kw)


def names(desc, **kw):
    return array(name("A name."), desc, unique=True, **kw)


def roles(desc, **kw):
    return array(string("A role.", pattern=ROLE, max_length=63), desc, unique=True, **kw)


def duration(desc, default=None):
    return string(desc + " A Go duration: `30s`, `15m`, `168h`.", pattern=DURATION, default=default)


def quantity(desc, default):
    return {"x-kubernetes-int-or-string": True, "anyOf": [{"type": "integer"}, {"type": "string", "pattern": QUANTITY}],
            "description": desc, "default": default}


def secret_ref(desc):
    return obj(desc, {
        "name": string("The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile.",
                       pattern=r"^[-a-z0-9{}]+$", max_length=253),
        "key": string("The key in the Secret.", pattern=r"^[-._a-zA-Z0-9]+$", max_length=253),
    }, required=("name", "key"))


def rate(desc):
    return obj(desc, {
        "requestsPerMinute": integer("Requests a minute.", minimum=1),
        "modelTokensPerDay": integer("Model tokens a day, prompt and answer.", minimum=1),
    })


def conditions():
    return array(obj("A condition, as Kubernetes defines it (metav1.Condition).", {
        "type": string("The condition, in CamelCase: `Ready`, `IdentityReady`, ..."),
        "status": string("Whether it holds.", enum=["True", "False", "Unknown"]),
        "reason": string("Why, in CamelCase."),
        "message": string("Why, for people."),
        "lastTransitionTime": string("When the status last changed (RFC 3339)."),
        "observedGeneration": integer("The generation of the spec it was computed from."),
    }, required=("type", "status")), "The kind's conditions; `Ready` sums them up.")


def status(desc, props):
    base = {
        "observedGeneration": integer("The generation of the spec the status describes."),
        "conditions": conditions(),
    }
    base.update(props)
    return obj(desc, base)


def deployment():
    return obj("Where and how the driver deploys this gateway.", {
        "project": string("The gateway product's project.", min_length=1),
        "environment": string("The project's environment.", default="main"),
        "batch": duration("Changes within this window become one deploy.", default="60s"),
        "credential": secret_ref("The deploy key, in the controller's namespace."),
    }, required=("project", "credential"))


def gateway_status(desc):
    return status(desc, {
        "url": string("The gateway's address."),
        "renderedHash": string("The hash of the configuration last rendered."),
        "deployedHash": string("The hash the live gateway reports."),
        "deployedAt": string("When the live configuration was deployed (RFC 3339)."),
    })


GATEWAY_PROVIDER = string("The gateway product's driver.", enum=["akamai-ai-api-manager"])
TRACING = obj("Tracing on the gateway.", {
    "openTelemetry": boolean("Continue the caller's `traceparent` in the gateway's spans.", default=True),
}, default={})

RESERVED_NAMESPACES = "['default', 'agent-layer-system', 'ate-system', 'argocd']"

# --- the kinds -------------------------------------------------------------------------------

KINDS = []


def kind(kind_name, plural, scope, summary, spec, status_schema, root_rules=(), columns=(), short=()):
    KINDS.append({
        "kind": kind_name, "plural": plural, "scope": scope, "summary": summary,
        "spec": spec, "status": status_schema, "root_rules": list(root_rules),
        "columns": list(columns), "short": list(short),
    })


kind("Platform", "platforms", "Cluster",
     "Which identity provider, gateways, knowledge base, tracing and runtime this platform uses. One, named `default`.",
     obj("The platform's providers.", {
         "identity": obj("The identity provider users sign in with.", {
             "provider": string("Its driver.", enum=["casdoor", "keycloak", "entra"]),
             "issuer": string("The OIDC issuer.", pattern=HTTPS_URL),
             "credential": secret_ref("The administrator the driver signs in as, in the controller's namespace."),
         }, required=("provider", "issuer", "credential")),
         "gateways": obj("The default gateways, for Orgs that name none.", {
             "ai": name("An AIGateway."),
             "mcp": name("An MCPGateway."),
         }, required=("ai", "mcp")),
         "knowledge": obj("The knowledge base.", {
             "provider": string("Its driver.", enum=["ragflow"]),
             "url": string("Its address.", pattern=URL),
             "credential": secret_ref("Its API key, in the controller's namespace."),
         }, required=("provider", "url", "credential")),
         "observability": obj("Where traces go.", {
             "provider": string("Its driver.", enum=["langfuse"]),
             "url": string("Its address.", pattern=HTTPS_URL),
             "credential": secret_ref("Its administrator, in the controller's namespace."),
         }, required=("provider", "url", "credential")),
         "runtime": obj("What runs the sandboxes.", {
             "provider": string("Its driver.", enum=["substrate"], default="substrate"),
             "sandboxClass": string("The sandbox technology.", enum=["gvisor"], default="gvisor"),
             "api": string("Its API.", pattern=URL, default="https://api.ate-system.svc.cluster.local:443"),
         }, default={}),
         "agents": obj("How agents are reached.", {
             "domain": string("`agent-proxy`'s host: agents are at `https://<domain>/<org>/<agent>`.",
                              pattern=r"^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$"),
         }, required=("domain",)),
         "frontEnds": array(obj("A front end users reach agents through.", {
             "name": name("Its name, as Agents refer to it."),
             "audience": string("The audience it exchanges users' tokens for; `{agent}` and `{org}` are filled in.",
                                default="agent-{agent}-{org}"),
             "registration": string("Where agents are registered with it, if it keeps a list.", pattern=URL),
         }, required=("name",)), "Front ends.", unique=False),
     }, required=("identity", "gateways", "knowledge", "observability", "agents")),
     status("The providers' state.", {}),
     root_rules=[("self.metadata.name == 'default'", "there is one Platform, named default")],
     columns=[("Identity", ".spec.identity.provider"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

kind("AIGateway", "aigateways", "Cluster",
     "A gateway for model calls: its model providers, Firewall for AI and default limits. The controller renders and deploys its configuration.",
     obj("The gateway.", {
         "provider": GATEWAY_PROVIDER,
         "url": string("Its address.", pattern=HTTPS_URL),
         "deployment": deployment(),
         "accepts": obj("The tokens it accepts: the Platform's issuer, this audience.", {
             "audience": name("The audience."),
         }, required=("audience",)),
         "providers": array(obj("Where models are served. Their keys stay on the gateway.", {
             "name": name("Its name, as Models refer to it."),
             "url": string("Its API's address.", pattern=URL),
             "credential": secret_ref("Its key, in the controller's namespace; copied into the gateway's variables."),
         }, required=("name", "url", "credential")), "Model providers.", min_items=1, max_items=16),
         "firewall": obj("Firewall for AI.", {
             "prompt": string("On every prompt.", enum=["off", "monitor", "block"], default="block"),
             "answer": string("On every answer.", enum=["off", "monitor", "block"], default="block"),
         }, default={}),
         "defaults": obj("Limits for agents whose AccessPolicy sets none.", {
             "perUser": rate("Per user, per agent."),
         }),
         "tracing": TRACING,
     }, required=("provider", "url", "deployment", "accepts", "providers"),
         rules=[("self.providers.all(p, self.providers.filter(q, q.name == p.name).size() == 1)",
                 "provider names are unique")]),
     gateway_status("The gateway's deployed state."),
     columns=[("URL", ".spec.url"), ("Deployed", '.status.conditions[?(@.type=="Deployed")].status')])

kind("MCPGateway", "mcpgateways", "Cluster",
     "A gateway for tool calls: how it reaches backends and which MCP version it serves. The controller renders and deploys its configuration.",
     obj("The gateway.", {
         "provider": GATEWAY_PROVIDER,
         "url": string("Its address.", pattern=HTTPS_URL),
         "deployment": deployment(),
         "accepts": obj("The tokens it accepts: the Platform's issuer, this audience.", {
             "audience": name("The audience."),
         }, required=("audience",)),
         "protocol": string("The MCP version it serves.", enum=["2026-07-28"], default="2026-07-28"),
         "backends": obj("How it reaches backends inside the cluster.", {
             "tunnel": obj("A tunnel from the gateway into the cluster.", {
                 "credential": secret_ref("The tunnel's token, in the controller's namespace."),
             }, required=("credential",)),
         }),
         "tracing": TRACING,
     }, required=("provider", "url", "deployment", "accepts")),
     gateway_status("The gateway's deployed state."),
     columns=[("URL", ".spec.url"), ("Deployed", '.status.conditions[?(@.type=="Deployed")].status')])

kind("Org", "orgs", "Cluster",
     "A customer. Its name is its namespace, its identity provider's organization and its atespace.",
     obj("The customer.", {
         "displayName": string("Its name, for people.", min_length=1, max_length=100),
         "roles": roles("The roles its users may have. Users and their roles are managed in the identity provider.",
                        min_items=1),
         "defaultEgress": names("EgressProfiles for Agents that name none."),
         "gateways": obj("Gateways of its own, instead of the Platform's defaults.", {
             "ai": name("An AIGateway."),
             "mcp": name("An MCPGateway."),
         }),
         "limits": obj("Ceilings for the whole Org.", {
             "agents": integer("Agents.", minimum=0),
             "modelTokensPerDay": integer("Model tokens a day, all agents together.", minimum=1),
         }),
     }, required=("displayName", "roles")),
     status("The customer's state.", {
         "namespace": string("Its namespace."),
         "atespace": string("Its Substrate atespace."),
         "identityOrganization": string("Its organization in the identity provider."),
     }),
     root_rules=[(f"!(self.metadata.name in {RESERVED_NAMESPACES}) && !self.metadata.name.startsWith('kube-')",
                  "an Org's name becomes a namespace: not a reserved one"),
                 ("self.metadata.name.matches('" + NAME + "') && size(self.metadata.name) <= 30",
                  "an Org's name is a DNS label of at most 30 characters")],
     columns=[("Display name", ".spec.displayName"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

HOSTS = array(string("A hostname, `*.` and a domain, or `${...}`: a Platform or gateway address.",
                     pattern=r"^(\*\.)?[a-z0-9${}._-]+$", max_length=253), "Hosts.", min_items=1, max_items=32)
DESTINATION = obj("Destinations.", {
    "hosts": HOSTS,
    "ports": array(integer("A port.", minimum=1, maximum=65535), "Ports; 443 for https, 80 for http, if none."),
}, required=("hosts",))

kind("EgressProfile", "egressprofiles", "Cluster",
     "Named hosts a sandbox may reach, and credentials added outside it. The security owner's.",
     obj("The profile.", {
         "internal": boolean("May name hosts inside the cluster and use plain http.", default=False),
         "rules": array(obj("One rule: https or http, and optionally a credential.", {
             "https": DESTINATION,
             "http": DESTINATION,
             "credential": obj("A header whose value the egress gateway replaces with a credential.", {
                 "header": string("The header.", pattern=r"^[A-Za-z0-9-]+$"),
                 "prefix": string("Put before the credential, such as `Bearer `.", default=""),
                 "secret": secret_ref("Where the credential is, in the Agent's Org namespace."),
             }, required=("header", "secret")),
         }, rules=[
             ("has(self.https) != has(self.http)", "a rule sets exactly one of https and http"),
             ("!has(self.credential) || !(has(self.https) ? self.https.hosts : self.http.hosts).exists(h, h.startsWith('*'))",
              "no wildcard host on a rule that adds a credential: every matching host would receive it"),
         ]), "The rules.", min_items=1, max_items=64),
     }, required=("rules",), rules=[
         ("self.internal || self.rules.all(r, has(r.https))", "plain http only in a profile marked internal"),
         ("self.internal || self.rules.all(r, (has(r.https) ? r.https.hosts : r.http.hosts).all(h, !h.endsWith('.svc') && !h.endsWith('.cluster.local') && h != 'localhost'))",
          "hosts inside the cluster only in a profile marked internal"),
     ]),
     status("The profile's state.", {
         "usedBy": integer("How many Agents use it."),
     }),
     columns=[("Internal", ".spec.internal"), ("Used by", ".status.usedBy")])

kind("Model", "models", "Cluster",
     "A model agents may be granted, at one of an AIGateway's providers. No key is ever in a Model.",
     obj("The model.", {
         "gateway": name("Its AIGateway; the Platform's default if none."),
         "provider": name("One of the AIGateway's providers."),
         "upstream": string("The model's name at the provider.", min_length=1),
         "api": string("The format agents call it in.", enum=["openai-chat", "anthropic-messages"], default="openai-chat"),
         "fallback": name("The Model that answers when its provider fails, for agents granted both."),
     }, required=("provider", "upstream")),
     status("The model's state.", {}),
     root_rules=[("!has(self.spec.fallback) || self.spec.fallback != self.metadata.name", "a Model is not its own fallback")],
     columns=[("Provider", ".spec.provider"), ("Upstream", ".spec.upstream"), ("Fallback", ".spec.fallback")])

kind("Tool", "tools", "Namespaced",
     "A capability published on the Org's MCPGateway as `<tool>.<operation>`: a business API's operations, an MCP server, a Knowledge's search or the code sandbox.",
     obj("The tool.", {
         "description": string("What it does: models read it to choose tools.", min_length=1, max_length=1024),
         "backend": obj("What serves it: exactly one.", {
             "openapi": obj("A business API, from its OpenAPI document.", {
                 "url": string("The OpenAPI document; operations are its operationIds.", pattern=URL),
             }, required=("url",)),
             "mcp": obj("An existing MCP server.", {
                 "url": string("Its address.", pattern=URL),
             }, required=("url",)),
             "knowledge": obj("A Knowledge's search. Set by the controller only.", {
                 "name": name("The Knowledge."),
             }, required=("name",)),
             "codeSandbox": obj("The code sandbox.", {
                 "runtime": string("Where code runs.", enum=["akamai-functions", "substrate"]),
                 "language": string("The language.", enum=["python", "typescript"], default="python"),
                 "hosts": array(string("A hostname.", pattern=r"^(\*\.)?[a-z0-9.-]+$"),
                                "What the generated code may reach; nothing if empty.", unique=True),
                 "keep": string("How long its data is kept: `none`, or for one conversation.",
                                enum=["none", "session"], default="none"),
                 "timeout": duration("A run's time limit.", default="30s"),
             }, required=("runtime",), rules=[
                 ("self.runtime != 'akamai-functions' || duration(self.timeout) <= duration('30s')",
                  "on akamai-functions a run is stopped at 30s"),
             ]),
         }, rules=[
             ("[has(self.openapi), has(self.mcp), has(self.knowledge), has(self.codeSandbox)].filter(x, x).size() == 1",
              "a backend sets exactly one of openapi, mcp, knowledge and codeSandbox"),
         ]),
         "actsAs": string("Whose identity the backend sees: the user's, or the agent's own (the same for every user).",
                          enum=["user", "agent"], default="user"),
         "operations": mapping(obj("An operation.", {
             "description": string("Overrides the backend's description.", max_length=1024),
             "write": boolean("It changes something. Information only, for now.", default=False),
         }), "The operations published, by name.", min_props=1,
             key_rule={"rule": "self.all(k, k.matches('^[a-z][a-z0-9_]*$'))", "message": "operation names are snake_case"}),
     }, required=("description", "backend", "operations")),
     status("The tool's state.", {
         "found": array(string("An operation's name."), "The operations the backend offers."),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "')", "a Tool's name is a DNS label: no dots, which separate tool and operation")],
     columns=[("Acts as", ".spec.actsAs"), ("Published", '.status.conditions[?(@.type=="Published")].status')])

kind("Knowledge", "knowledges", "Namespaced",
     "Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`.",
     obj("The knowledge.", {
         "description": string("What it holds: becomes the search tool's description.", min_length=1, max_length=1024),
         "sources": array(obj("Where documents come from: exactly one.", {
             "git": obj("A folder in a git repository.", {
                 "repo": string("The repository.", pattern=HTTPS_URL),
                 "path": string("The folder.", default="."),
                 "ref": string("A branch, tag or commit.", default="main"),
                 "credential": secret_ref("A token, if the repository is private, in the Org's namespace."),
             }, required=("repo",)),
             "bucket": obj("A prefix in an S3-compatible bucket.", {
                 "url": string("The bucket: `https://<endpoint>/<bucket>`.", pattern=HTTPS_URL),
                 "prefix": string("The prefix.", default=""),
                 "credential": secret_ref("Access keys, in the Org's namespace."),
             }, required=("url", "credential")),
         }, rules=[("has(self.git) != has(self.bucket)", "a source sets exactly one of git and bucket")]),
             "The sources.", min_items=1),
         "embedding": obj("How documents are embedded.", {
             "model": string("The knowledge base's embedding model.", min_length=1),
         }, required=("model",)),
         "chunking": obj("How documents are split.", {
             "method": string("The knowledge base's method.",
                              enum=["naive", "qa", "manual", "paper", "book", "laws", "table"], default="naive"),
             "tokens": integer("Tokens a chunk.", minimum=64, maximum=8192, default=512),
         }, default={}),
         "refresh": duration("How often sources are checked for changes; at least 5m.", default="1h"),
     }, required=("description", "sources", "embedding"),
         rules=[("duration(self.refresh) >= duration('5m')", "refresh is at least 5m")]),
     status("The knowledge's state.", {
         "dataset": string("The dataset's id in the knowledge base."),
         "documents": integer("Documents ingested."),
         "sourceRevisions": array(string("A source's revision: a commit, or the bucket's newest change."),
                                  "Each source's revision last ingested."),
         "tool": string("The Tool published: `knowledge-<name>`."),
     }),
     root_rules=[("size(self.metadata.name) <= 53", "the Tool knowledge-<name> must be a valid name")],
     columns=[("Documents", ".status.documents"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

GRANT = obj("What a principal is granted.", {
    "tools": array(string("An operation: `<tool>.<operation>`.", pattern=OPERATION_REF, max_length=128), "Operations.", unique=True),
    "models": names("Models."),
    "perUser": rate("Per user of this agent; the AIGateway's defaults if none."),
    "budget": obj("A daily ceiling for the agent, all users together.", {
        "modelTokensPerDay": integer("Model tokens a day.", minimum=1),
        "then": name("The Model every call goes to once it's spent; it must be granted too."),
    }, required=("modelTokensPerDay", "then")),
}, rules=[("!has(self.budget) || (has(self.models) && self.budget.then in self.models)",
           "a budget's fallback model is granted too")])

kind("AccessPolicy", "accesspolicies", "Namespaced",
     "Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's.",
     obj("The policy. A call is allowed when the user's role may use the operation, the agent is granted it, and the business API agrees the data is the user's.", {
         "roles": mapping(roles("Roles."), "For each operation `<tool>.<operation>`, the roles that may use it through any agent.",
                          key_rule={"rule": "self.all(k, k.matches('" + OPERATION_REF + "'))",
                                    "message": "keys are <tool>.<operation>"}),
         "agents": mapping(GRANT, "For each Agent, by name, what it's granted.",
                           key_rule={"rule": "self.all(k, k.matches('" + NAME + "'))", "message": "keys are Agent names"}),
         "services": mapping(GRANT, "For each platform service (the eval gate, the knowledge ingester), what it's granted.",
                             key_rule={"rule": "self.all(k, k.matches('" + NAME + "'))", "message": "keys are names"}),
     }),
     status("The policy's state.", {
         "hash": string("The hash of the version the gateways enforce."),
         "unknown": array(string("An operation, Model or Agent named but not found."),
                          "References to nothing: allowed, reported."),
     }),
     root_rules=[("self.metadata.name == 'default'", "one AccessPolicy per Org, named default")],
     columns=[("Published", '.status.conditions[?(@.type=="Published")].status')])

ARCHETYPES = ["service", "session", "task", "scheduled"]
RUNTIMES = ["native", "pydantic-ai", "langgraph", "adk", "openai-agents", "claude-agent-sdk", "harness"]

kind("Agent", "agents", "Namespaced",
     "An agent: how it runs, what it's written in, what it needs, and how it's released and reached.",
     obj("The agent.", {
         "archetype": string("How it runs.", enum=ARCHETYPES),
         "runtime": string("What it's written in.", enum=RUNTIMES),
         "image": string("Its image, by digest.", pattern=DIGEST_IMAGE),
         "port": integer("Where it listens in its sandbox.", minimum=1024, maximum=65535, default=8080),
         "resources": obj("Its sandbox's limits.", {
             "cpu": quantity("CPU.", "1"),
             "memory": quantity("Memory.", "1Gi"),
         }, default={}),
         "settings": free("Given to the agent as `AGENT_SETTINGS` (JSON, at most 30 KiB). Free-form."),
         "needs": obj("What it needs. Checked against the AccessPolicy; grants nothing.", {
             "tools": array(string("An operation: `<tool>.<operation>`.", pattern=OPERATION_REF, max_length=128), "Operations.", unique=True),
             "models": names("Models."),
         }, default={}),
         "egress": names("EgressProfiles; the Org's `defaultEgress` if none."),
         "idle": duration("`session`: suspend a sandbox after this long without a message."),
         "retain": duration("`session`: delete a suspended sandbox after this long."),
         "task": obj("`task` and `scheduled`: a run's result.", {
             "result": string("The folder holding the result.", pattern=r"^/workspace(/.*)?$", default="/workspace/out"),
             "retain": duration("How long a finished run is kept.", default="24h"),
         }),
         "schedule": obj("`scheduled`: what starts a run. Runs act as the agent itself.", {
             "cron": string("A cron schedule, in UTC.", pattern=r"^(\S+\s+){4}\S+$"),
             "webhook": boolean("Started by `agent-proxy`'s `/trigger/<org>/<agent>`."),
             "goal": string("The run's goal.", min_length=1, max_length=4096),
         }, required=("goal",), rules=[
             ("has(self.cron) != (has(self.webhook) && self.webhook)", "a schedule sets exactly one of cron and webhook: true"),
         ]),
         "release": obj("`service` and `session`: how a new revision takes over.", {
             "gate": obj("The eval gate a revision must pass before it gets traffic.", {
                 "cases": name("A ConfigMap of eval cases, in the Org's namespace."),
                 "minPass": integer("The share of cases that must pass, in percent.", minimum=1, maximum=100, default=100),
             }, required=("cases",)),
         }),
         "expose": obj("`service` and `session`: who reaches it.", {
             "frontEnds": names("The Platform's front ends it's registered with."),
             "card": obj("Its A2A card.", {
                 "description": string("What it does, for people.", max_length=1024),
                 "skills": array(obj("A skill.", {
                     "name": string("Its name."),
                     "description": string("What it does."),
                 }, required=("name",)), "Its skills."),
             }),
         }),
     }, required=("archetype", "runtime", "image"), rules=[
         ("self.runtime != 'harness' || self.archetype in ['task', 'scheduled']", "the harness runtime runs only tasks"),
         ("!has(self.idle) || self.archetype == 'session'", "idle is for session agents"),
         ("!has(self.retain) || self.archetype == 'session'", "retain is for session agents; tasks set task.retain"),
         ("!has(self.task) || self.archetype in ['task', 'scheduled']", "task is for task and scheduled agents"),
         ("has(self.schedule) == (self.archetype == 'scheduled')", "a scheduled agent has a schedule, and only it"),
         ("!has(self.release) || self.archetype in ['service', 'session']", "release is for service and session agents"),
         ("!has(self.expose) || self.archetype in ['service', 'session']", "expose is for service and session agents"),
     ]),
     status("The agent's state.", {
         "endpoint": string("Where it's reached: `https://<agents domain>/<org>/<agent>`."),
         "identityClient": string("Its client in the identity provider: `agent-<agent>-<org>`."),
         "missingGrants": array(string("An operation or Model in `needs` that the AccessPolicy doesn't grant."),
                                "Why `Granted` is false."),
         "revisions": obj("Its revisions.", {
             "current": obj("The revision serving.", {
                 "number": integer("Its number, counting from 1."),
                 "image": string("Its image."),
                 "since": string("When it started serving (RFC 3339)."),
             }),
             "candidate": obj("A revision being released.", {
                 "number": integer("Its number."),
                 "image": string("Its image."),
                 "gate": string("The gate's result.", enum=["Pending", "Running", "Passed", "Failed"]),
             }),
         }),
         "sandboxes": obj("`session` and `task`: its sandboxes.", {
             "running": integer("Running."),
             "suspended": integer("Suspended."),
         }),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "') && size(self.metadata.name) <= 30",
                  "an Agent's name is a DNS label of at most 30 characters (it names clients and sandboxes)")],
     columns=[("Archetype", ".spec.archetype"), ("Runtime", ".spec.runtime"),
              ("Revision", ".status.revisions.current.number"),
              ("Ready", '.status.conditions[?(@.type=="Ready")].status')],
     short=["ag"])

# Each kind's conditions, in the order the controller works through them; `Ready` sums them up.
CONDITIONS = {
    "Platform": ["IdentityReachable", "KnowledgeReachable", "ObservabilityReachable", "RuntimeReachable", "Ready"],
    "AIGateway": ["Rendered", "Deployed", "Reachable", "Ready"],
    "MCPGateway": ["Rendered", "Deployed", "Reachable", "Ready"],
    "Org": ["NamespaceReady", "IdentityReady", "AtespaceReady", "ObservabilityReady", "Ready"],
    "EgressProfile": ["Valid", "Ready"],
    "Model": ["Available", "Ready"],
    "Tool": ["OperationsFound", "Published", "Ready"],
    "Knowledge": ["DatasetReady", "Ingested", "ToolPublished", "Ready"],
    "AccessPolicy": ["Published", "Ready"],
    "Agent": ["IdentityReady", "Granted", "GatewaysReady", "RevisionReady", "GatePassed", "Ready"],
}
