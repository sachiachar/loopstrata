"""Loopstrata's data model: the one source for every kind's schema.

`python src/schema/generate.py` writes the CRDs (crds/) and the field reference (REFERENCE.md) from
this file, and checks the examples against them. Edit here, never the generated files.
"""
import re

GROUP = "loopstrata.org"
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


def number(desc, minimum=None):
    return {"type": "number", "description": desc, **({} if minimum is None else {"minimum": minimum})}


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
# A full host name, perhaps with a wildcard: at least two labels, and the last begins with a letter. So no IP address in any form, and no dot at the end.
HOST = r"^(\*\.)?([a-z0-9_]([a-z0-9_-]*[a-z0-9_])?\.)+[a-z][a-z0-9-]*$"
NAME = r"^[a-z]([-a-z0-9]*[a-z0-9])?$"
# No backslashes in a pattern that a CEL rule uses: inside CEL's quotes they'd need escaping again.
OPERATION = r"^[A-Za-z][A-Za-z0-9_-]*$"                             # no dots: model APIs refuse them in names
OPERATION_REF = r"^[a-z]([-a-z0-9]*[a-z0-9])?[.][A-Za-z][A-Za-z0-9_-]*$"   # <tool>.<operation>
ROLE = r"^[A-Za-z0-9][A-Za-z0-9._:/-]*$"                            # as the identity provider has it
DRIVER = r"^([a-z0-9]([-a-z0-9.]*[a-z0-9])?/)?[a-z]([-a-z0-9]*[a-z0-9])?$"   # <name>, or <domain>/<name>
DURATION = r"^([0-9]+(s|m|h))+$"
URL = r"^https?://[^\s]+$"
TIME = r"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$"   # RFC 3339, in UTC
HTTPS_URL = r"^https://[^\s]+$"
VISIBLE = r"^[^\x{E0000}-\x{E007F}]*$"                               # not Unicode's block Tags: nobody sees it, and a model can read it
QUANTITY = r"^[0-9]+(\.[0-9]+)?(m|Ki|Mi|Gi|Ti)?$"
DIGEST_IMAGE = r"^[^\s@]+@sha256:[a-f0-9]{64}$"


def for_python(pattern):
    """A pattern as Python reads it. The API server's language writes a character as `\\x{E0000}`, and Python's doesn't know that."""
    return re.sub(r"\\x\{([0-9A-Fa-f]+)\}", lambda m: chr(int(m[1], 16)), pattern)


def name(desc, **kw):
    return string(desc, pattern=NAME, max_length=63, **kw)


def names(desc, **kw):
    return array(name("A name."), desc, unique=True, **kw)


def roles(desc, **kw):
    return array(string("A role.", pattern=ROLE, max_length=128), desc, unique=True, **kw)


def duration(desc, default=None):
    return string(desc + " A Go duration: `30s`, `15m`, `168h`.", pattern=DURATION, default=default)


def quantity(desc, default):
    return {"x-kubernetes-int-or-string": True, "anyOf": [{"type": "integer"}, {"type": "string"}], "pattern": QUANTITY,
            "description": desc, "default": default}


def secret_ref(desc):
    return obj(desc, {
        "name": string("The Secret's name. In an EgressProfile it may contain `{agent}`, the Agent using the profile.",
                       pattern=r"^[-a-z0-9{}]+$", max_length=253),
        "key": string("The key in the Secret.", pattern=r"^[-._a-zA-Z0-9]+$", max_length=253),
    }, required=("name", "key"))


def secret(desc):
    return obj(desc, {
        "name": string("The Secret's name.", pattern=r"^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$", max_length=253),
    }, required=("name",))


def driver(desc, default=None):
    return string(desc + " An open name, not a list: `<name>`, or `<domain>/<name>` for one made elsewhere.",
                  pattern=DRIVER, max_length=128, default=default)


def rate(desc):
    return obj(desc, {
        "requestsPerMinute": integer("Requests a minute.", minimum=1),
        "modelTokensPerDay": integer("Model tokens a day, prompt and answer.", minimum=1),
    })


def inputs(desc):
    return mapping(obj("An input.", {
        "type": string("Its type.", enum=["string", "number", "boolean"], default="string"),
        "description": string("What it is.", max_length=1024),
    }), desc, max_props=32,
        key_rule={"rule": "self.all(k, k.matches('^[a-z][a-z0-9_]*$'))", "message": "input names are snake_case"})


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



# --- the kinds -------------------------------------------------------------------------------

KINDS = []


def kind(kind_name, plural, scope, summary, spec, status_schema, root_rules=(), columns=(), short=()):
    KINDS.append({
        "kind": kind_name, "plural": plural, "scope": scope, "summary": summary,
        "spec": spec, "status": status_schema, "root_rules": list(root_rules),
        "columns": list(columns), "short": list(short),
    })


# What a provider can be used for. `use` names one provider for each.
PARTS = {
    "identity": "The identity provider users sign in with.",
    "models": "The gateway every model call goes through.",
    "tools": "The gateway every tool call goes through, except to a code sandbox with `route: direct`. Needed for Tools, Knowledge and Memories.",
    "knowledge": "The knowledge base. Needed for Knowledge.",
    "code": "What runs generated code. Needed for Tools with a `codeSandbox`.",
    "sandboxes": "What runs the agents; Substrate, at its usual address, if none.",
    "history": "Where conversations and runs are recorded, turn by turn, so that they outlive their sandbox. Needed for `session` and `task` Agents.",
    "audit": "Where the audit record is kept. Needed for an Org's `audit`. Not the provider in `history`: whoever can read that one would read this one too.",
    "memory": "Where what agents remember about each user is kept. Needed for Memories.",
    "state": "The database of Loops' runs and people's decisions. Needed for Loops and approvals.",
}
ORG_PARTS = ["identity", "models", "tools", "knowledge", "code", "history", "audit", "memory"]   # what an Org may have of its own

DRIVER_OF_IT = driver("The driver that speaks to it.")
ADDRESS = string("Its address, if the driver can't know it: https, or http for a Service in the cluster.", pattern=URL, max_length=2048)
SETTINGS = free("The driver's own settings, checked against the schema the driver publishes. Never a secret.")
SAFE_ADDRESS = ("!has(self.url) || self.url.startsWith('https://') || self.url.matches('^http://[a-z0-9.-]+[.]svc([.]cluster[.]local)?(:[0-9]+)?(/.*)?$')",
                "http only for a Service in the cluster, `http://<service>.<namespace>.svc`: tokens travel over it")

PROVIDER = obj("A product or service the platform uses. Every one has this same shape.", {
    "driver": DRIVER_OF_IT,
    "url": ADDRESS,
    "credential": secret("The Secret that signs in to it, in the controller's namespace. The driver says which keys it holds. "
                         "For a service that serves models, the model gateway uses it, and agents never see it."),
    "audience": string("For a gateway, or a code sandbox reached directly: the start of the audience of the tokens it accepts; the provider's name here if none. "
                       "A gateway adds `-models` or `-tools`; a code sandbox adds nothing. No two providers may get the same audience.",
                       min_length=1, max_length=253),
    "config": SETTINGS,
}, required=("driver",), rules=[SAFE_ADDRESS])

# An Org's own: no Org may read another's traces, so none is shared by way of the Platform.
TRACE_STORE = obj("Where the Org's traces go: a store of its own, which takes OpenTelemetry. None are kept if not given. Evals with `conversations` need one their framework can read.", {
    "driver": DRIVER_OF_IT,
    "url": ADDRESS,
    "credential": secret("The Secret with the key that sends traces, in the controller's namespace. The driver says which keys it holds. No other Org may name the same Secret."),
    "config": SETTINGS,
}, required=("driver",), rules=[SAFE_ADDRESS])

kind("Platform", "platforms", "Cluster",
     "The providers this platform uses, and which one it uses for what. One, named `default`.",
     obj("The platform.", {
         "providers": mapping(PROVIDER, "Every product or service the platform uses, by a name of your choice.", min_props=1, max_props=64,
                              key_rule={"rule": "self.all(k, size(k) <= 63 && k.matches('" + NAME + "'))", "message": "provider names are DNS labels"}),
         "use": obj("Which provider is used for what. One may serve several; leave out what you don't need.",
                    {p: name(d) for p, d in PARTS.items()}, required=("identity", "models")),
         "currency": string("The currency of every price and of every budget in money, as its ISO 4217 code.", pattern=r"^[A-Z]{3}$", default="USD"),
     }, required=("providers", "use"), rules=[
         (f"!has(self.use.{p}) || self.use.{p} in self.providers", f"use.{p} names one of the providers") for p in PARTS
     ]),
     status("The providers' state.", {
         "providers": mapping(obj("A provider's state.", {
             "ready": boolean("Whether its driver accepts its settings and can reach it."),
             "message": string("Why not."),
             "features": array(string("A feature."), "What its driver can enforce, of the features in DRIVERS.md."),
             "deployedHash": string("A gateway: the hash of the configuration that's live, as it reports."),
             "deployedAt": string("A gateway: when that was deployed (RFC 3339)."),
         }), "By the provider's name."),
     }),
     root_rules=[("self.metadata.name == 'default'", "there is one Platform, named default")],
     columns=[("Identity", ".spec.use.identity"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

WARN_AT = integer("Report it when this percentage of a limit is used.", minimum=1, maximum=99)

kind("Org", "orgs", "Cluster",
     "A customer. Its name is its namespace, and the name of what each provider keeps for it.",
     obj("The customer.", {
         "displayName": string("Its name, for people; the Org's name if none.", min_length=1, max_length=100),
         "roles": roles("The roles its users may have. Users and their roles are managed in the identity provider.",
                        min_items=1),
         "defaultEgress": names("EgressProfiles for Agents that name none. The platform's own addresses need no profile."),
         "use": obj("Providers of its own, instead of the Platform's `use`: its own identity provider, or a gateway to itself.",
                    {p: name("One of the Platform's `providers`.") for p in ORG_PARTS}),
         "traces": TRACE_STORE,
         "limits": obj("Ceilings for the whole Org.", {
             "agents": integer("Agents.", minimum=0),
             "modelTokensPerDay": integer("Model tokens a day, all agents together.", minimum=1),
             "costPerMonth": integer("What all its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Then every call is refused.", minimum=1),
             "warnAt": WARN_AT,
             "perUser": rate("Per user of each agent, where the AccessPolicy gives none."),
         }),
         "audit": obj("What's recorded for an audit, outside every agent, so that no agent can change it or leave something out. Nothing if not given.", {
             "record": string("`calls`: every call to a tool or a model, reads too, with who asked, and never what was said. "
                              "`conversations`: also each message and reply, and what a tool was asked. That's personal data.",
                              enum=["calls", "conversations"], default="calls"),
             "retain": duration("How long a record is kept. A change counts for new records only.", default="8760h"),
             "readers": roles("The roles that may read it, each time with a reason. What they read is recorded too.", min_items=1),
         }, required=("readers",)),
     }, required=("roles",), rules=[
         ("!has(self.audit) || self.audit.readers.all(r, r in self.roles)", "the audit's readers are roles of this Org"),
     ]),
     status("The customer's state.", {
         "namespace": string("Its namespace."),
         "scopes": mapping(string("The name or id of what the provider keeps for it."),
                           "By part (`identity`, `sandboxes`, `traces`): its organization, realm or tenant, and the like."),
     }),
     root_rules=[("self.metadata.name != 'default' && !self.metadata.name.startsWith('kube-') && !self.metadata.name.startsWith('loopstrata-')",
                  "an Org's name becomes a namespace: not a reserved one"),
                 ("self.metadata.name.matches('" + NAME + "') && size(self.metadata.name) <= 25 && !self.metadata.name.contains('--')",
                  "an Org's name is a DNS label of at most 25 characters, without '--'")],
     columns=[("Display name", ".spec.displayName"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

HOSTS = array(string("A hostname, or `*.` and a domain.",
                     pattern=HOST, max_length=253), "Hosts.", min_items=1, max_items=32)
DESTINATION = obj("Destinations.", {
    "hosts": HOSTS,
    "ports": array(integer("A port.", minimum=1, maximum=65535), "Ports; 443 for https, 80 for http, if none."),
}, required=("hosts",))

kind("EgressProfile", "egressprofiles", "Cluster",
     "Hosts a sandbox may reach besides the platform's own, and credentials added outside it. The security owner's.",
     obj("The profile.", {
         "internal": boolean("May name Services in the Org of the agent that uses it, and use plain http to them. No other host in the cluster.", default=False),
         "rules": array(obj("One rule: https or http, and optionally a credential.", {
             "https": DESTINATION,
             "http": DESTINATION,
             "credential": obj("A header whose value the egress gateway replaces with a credential.", {
                 "header": string("The header.", pattern=r"^[A-Za-z0-9-]+$"),
                 "prefix": string("Put before the credential, such as `Bearer `.", default=""),
                 "secret": secret_ref("Where the credential is, in the controller's namespace. The Secret also names the Agent's Org and the rule's hosts. `{agent}` in its name is the Agent's name."),
             }, required=("header", "secret")),
         }, rules=[
             ("has(self.https) != has(self.http)", "a rule sets exactly one of https and http"),
             ("!has(self.credential) || !(has(self.https) ? self.https.hosts : self.http.hosts).exists(h, h.startsWith('*'))",
              "no wildcard host on a rule that adds a credential: every matching host would receive it"),
         ]), "The rules.", min_items=1, max_items=64),
     }, required=("rules",), rules=[
         ("self.internal || self.rules.all(r, has(r.https))", "plain http only in a profile marked internal"),
         ("self.internal || self.rules.all(r, (has(r.https) ? r.https.hosts : r.http.hosts).all(h, !h.matches('[.](svc|local|localhost|internal)$')))",
          "hosts inside the cluster only in a profile marked internal"),
     ]),
     status("The profile's state.", {
         "usedBy": integer("How many Agents use it."),
     }),
     columns=[("Internal", ".spec.internal"), ("Used by", ".status.usedBy")])

kind("Model", "models", "Cluster",
     "A model, at a provider's API. How an agent uses it is the Agent's to say, and no key is ever in a Model.",
     obj("The model.", {
         "provider": name("One of the Platform's `providers`: the service that serves it. Calls still go through the gateway in `use.models`."),
         "upstream": string("The model's name at the provider; the Model's name if none.", min_length=1, max_length=253),
         "api": string("The format it's called in, an open name: `openai-chat`, `openai-responses`, `anthropic-messages`, `openai-embeddings`. "
                       "One ending in `-embeddings` is an embedding model, for services such as the knowledge base.",
                       pattern=NAME, max_length=63, default="openai-chat"),
         "price": obj("What a million tokens cost, in the Platform's `currency`. A budget in money needs it: without a price, calls would seem free.", {
             "input": number("Prompt tokens.", minimum=0),
             "cachedInput": number("Prompt tokens read from the provider's cache; as `input` if none.", minimum=0),
             "output": number("Answer tokens, reasoning included. 0 for an embedding model.", minimum=0),
         }, required=("input", "output")),
     }, required=("provider",)),
     status("The model's state.", {}),
     root_rules=[("self.metadata.name.matches('" + NAME + "')", "a Model's name is a DNS label")],
     columns=[("Provider", ".spec.provider"), ("Upstream", ".spec.upstream")])

BACKEND_CREDENTIAL = obj("A key the gateway adds, for a backend that doesn't take the caller's token.", {
    "header": string("The header.", pattern=r"^[A-Za-z0-9-]+$", max_length=128, default="Authorization"),
    "prefix": string("Put before the key.", default="Bearer "),
    "secret": secret_ref("The key, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org."),
}, required=("secret",))

kind("Tool", "tools", "Namespaced",
     "A capability published on the Org's tool gateway: `<tool>.<operation>` in these resources, `<tool>_<operation>` to models: a business API's operations, an MCP server, a Knowledge's search, a Memory or the code sandbox.",
     obj("The tool.", {
         "description": string("What it does: models read it to choose tools.", min_length=1, max_length=1024),
         "backend": obj("What serves it: exactly one.", {
             "openapi": obj("A business API, from its OpenAPI document.", {
                 "url": string("The OpenAPI document; operations are its operationIds.", pattern=URL),
                 "credential": BACKEND_CREDENTIAL,
             }, required=("url",)),
             "mcp": obj("An existing MCP server.", {
                 "url": string("Its address.", pattern=URL),
                 "credential": BACKEND_CREDENTIAL,
             }, required=("url",)),
             "knowledge": obj("A Knowledge's search. Set by the controller only.", {
                 "name": name("The Knowledge."),
             }, required=("name",)),
             "memory": obj("A Memory's operations. Set by the controller only.", {
                 "name": name("The Memory."),
             }, required=("name",)),
             "codeSandbox": obj("Generated code, run by the provider in `use.code`.", {
                 "language": string("The language, one the driver offers.", pattern=NAME, max_length=63, default="python"),
                 "hosts": array(string("A hostname.", pattern=HOST),
                                "What the generated code may reach; nothing if empty.", unique=True),
                 "keep": string("How long its data is kept: `none`, or for one conversation.",
                                enum=["none", "session"], default="none"),
                 "timeout": duration("A run's time limit; the driver has a longest one.", default="30s"),
                 "route": string("How calls reach it: through the gateway in `use.tools`, or `direct`ly from the agent's sandbox, which saves a hop. "
                                 "The provider in `use.code` then checks the user's role and the agent's grant itself, so its driver must be able to.",
                                 enum=["gateway", "direct"], default="gateway"),
             }),
         }, rules=[
             ("[has(self.openapi), has(self.mcp), has(self.knowledge), has(self.memory), has(self.codeSandbox)].filter(x, x).size() == 1",
              "a backend sets exactly one of openapi, mcp, knowledge, memory and codeSandbox"),
         ]),
         "actsAs": string("Whose identity the backend sees: the user's, or the agent's own (the same for every user). "
                          "A run nobody asked for can use only `agent` tools.",
                          enum=["user", "agent"], default="user"),
         "operations": mapping(obj("An operation.", {
             "backendName": string("Its name at the backend, where that has a dot or another character not allowed here.", min_length=1, max_length=128),
             "description": string("Overrides the backend's description.", max_length=1024),
             "effect": string("What it does to the business: reads, changes something that can be undone, or changes something that can't. "
                              "When nobody asked, an `irreversible` one needs a person's approval (AccessPolicy `approvals`).",
                              enum=["read", "reversible", "irreversible"]),
             "undo": string("The operation of this Tool that undoes it.", pattern=OPERATION, max_length=63),
         }, required=("effect",), rules=[
             ("!has(self.undo) || self.effect == 'reversible'", "only a reversible operation has an undo"),
         ]), "The operations published, by the backend's name for them.", min_props=1,
             key_rule={"rule": "self.all(k, size(k) <= 63 && k.matches('" + OPERATION + "'))",
                       "message": "operation names are letters, digits, _ and -: give others a name here, and theirs in backendName"}),
     }, required=("description", "backend", "operations"), rules=[
         ("self.operations.all(k, !has(self.operations[k].undo) || self.operations[k].undo in self.operations)",
          "undo names an operation of this Tool"),
         ("!((has(self.backend.openapi) && has(self.backend.openapi.credential)) || (has(self.backend.mcp) && has(self.backend.mcp.credential))) || self.actsAs == 'agent'",
          "a backend given a key can't tell users apart: it needs actsAs: agent"),
         ("!has(self.backend.codeSandbox) || !has(self.backend.codeSandbox.route) || self.backend.codeSandbox.route != 'direct' || self.operations.all(k, self.operations[k].effect == 'read')",
          "route: direct is for read operations only: the gateway is what holds a call for approval"),
     ]),
     status("The tool's state.", {
         "found": array(string("An operation's name."), "The operations the backend offers."),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "')", "a Tool's name is a DNS label: no dots, which separate tool and operation"),
                 ("self.spec.operations.all(k, size(self.metadata.name) + size(k) <= 63)",
                  "<tool>_<operation> is at most 64 characters: model APIs refuse longer names")],
     columns=[("Acts as", ".spec.actsAs"), ("Published", '.status.conditions[?(@.type=="Published")].status')])

GIT = obj("A folder in a git repository.", {
    "repo": string("The repository.", pattern=HTTPS_URL),
    "path": string("The folder.", default="."),
    "ref": string("A branch, tag or commit.", default="main"),
    "credential": secret_ref("A token, if the repository is private, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org."),
}, required=("repo",))

kind("Knowledge", "knowledges", "Namespaced",
     "Documents agents may search. The controller keeps a dataset in step with the sources and publishes the Tool `knowledge-<name>` with one operation, `search`.",
     obj("The knowledge.", {
         "description": string("What it holds: becomes the search tool's description.", min_length=1, max_length=1024),
         "sources": array(obj("Where documents come from: exactly one.", {
             "git": GIT,
             "bucket": obj("A prefix in an S3-compatible bucket.", {
                 "url": string("The bucket: `https://<endpoint>/<bucket>`.", pattern=HTTPS_URL),
                 "prefix": string("The prefix.", default=""),
                 "credential": secret("Its access keys, in the controller's namespace: the keys `accessKeyId` and `secretAccessKey`. Its annotation `loopstrata.org/org` must name the Org."),
             }, required=("url", "credential")),
         }, rules=[("has(self.git) != has(self.bucket)", "a source sets exactly one of git and bucket")]),
             "The sources.", min_items=1),
         "embeddingModel": name("The Model that embeds them, granted to the service `knowledge-base`; the knowledge base's own if none."),
         "config": free("The knowledge base driver's own settings, such as how documents are split. Checked against the schema it publishes."),
         "refresh": duration("How often sources are checked for changes; at least 5m.", default="1h"),
     }, required=("description", "sources"),
         rules=[("duration(self.refresh) >= duration('5m')", "refresh is at least 5m")]),
     status("The knowledge's state.", {
         "dataset": string("The dataset's id in the knowledge base."),
         "documents": integer("Documents ingested."),
         "sourceRevisions": array(string("A source's revision: a commit, or the bucket's newest change."),
                                  "Each source's revision last ingested."),
         "tool": string("The Tool published: `knowledge-<name>`."),
     }),
     root_rules=[("size(self.metadata.name) <= 47", "knowledge-<name>_search is at most 64 characters: model APIs refuse longer names")],
     columns=[("Documents", ".status.documents"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

# What a Memory's Tool offers, and the effect of each. All act as the user: a memory is always one person's.
MEMORY_OPERATIONS = {"recall": "read", "remember": "reversible", "forget": "irreversible"}

kind("Memory", "memories", "Namespaced",
     "What agents remember about each user from one conversation to the next. The controller publishes the Tool `memory-<name>` with the operations "
     "`recall`, `remember` and `forget`, which reach only the memories of the user asking.",
     obj("The memory. Agents granted its Tool share it: what one learns about a user, the others know.", {
         "description": string("What belongs in it, and what doesn't: becomes part of the tool's description, which models go by.", min_length=1, max_length=1024),
         "retain": duration("How long a memory is kept after it was written. Applies to those already stored too.", default="2160h"),
         "entries": integer("Memories kept for each user. Once there are this many, `remember` is refused until one is forgotten or expires. The driver has a most.",
                            minimum=1, default=200),
     }, required=("description",)),
     status("The memory's state.", {
         "tool": string("The Tool published: `memory-<name>`."),
         "users": integer("Users it holds memories of."),
         "entries": integer("Memories stored, all users together."),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "') && size(self.metadata.name) <= 48",
                  "a Memory's name is a DNS label of at most 48 characters: memory-<name>_remember is at most 64, and model APIs refuse longer names")],
     columns=[("Users", ".status.users"), ("Entries", ".status.entries"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])


def operations(desc):
    return array(string("An operation: `<tool>.<operation>`.", pattern=OPERATION_REF, max_length=128), desc, unique=True)


BUDGET = obj("A ceiling, all users together.", {
    "modelTokensPerDay": integer("Model tokens a day.", minimum=1),
    "costPerMonth": integer("What its model calls may cost in a calendar month (UTC), in the Platform's `currency`. Every Model granted needs a `price`.", minimum=1),
    "warnAt": WARN_AT,
    "then": name("The Model every call goes to once it's spent; it must be granted too. If none, calls are refused."),
}, rules=[("has(self.modelTokensPerDay) || has(self.costPerMonth)", "a budget sets modelTokensPerDay, costPerMonth or both")])
BUDGET_RULE = ("!has(self.budget) || !has(self.budget.then) || (has(self.models) && self.budget.then in self.models)",
               "a budget's fallback model is granted too")

SET = obj("Rights that agents share.", {
    "tools": operations("Operations, none of them `irreversible`: an agent is granted those by name, so a set withholds them."),
    "models": names("Models."),
    "egress": names("EgressProfiles."),
}, rules=[("has(self.tools) || has(self.models) || has(self.egress)", "a set holds tools, models or egress")])

AGENT_GRANT = obj("What an Agent is granted: its sets, and what's listed here.", {
    "sets": names("Sets of this policy's `sets`.", max_items=16),
    "roles": roles("The roles that may use this Agent; every role of the Org if none. `agent-proxy` checks it.", min_items=1),
    "tools": operations("Operations."),
    "models": names("Models."),
    "egress": names("EgressProfiles, besides the Org's `defaultEgress`, which needs no grant."),
    "perUser": rate("Per user of this agent; the Org's `limits.perUser` if none."),
    "budget": BUDGET,
}, rules=[("has(self.sets) || " + BUDGET_RULE[0], BUDGET_RULE[1])])

SERVICE_GRANT = obj("What a platform service is granted.", {
    "tools": operations("Operations."),
    "models": names("Models."),
    "rate": rate("For the service as a whole."),
    "budget": BUDGET,
}, rules=[BUDGET_RULE])

kind("AccessPolicy", "accesspolicies", "Namespaced",
     "Who may use which operation, and what each agent and service is granted, in one Org. One, named `default`. The security owner's.",
     obj("The policy. A call is allowed when the user's role may use the operation, the agent is granted it, and the business API agrees the data is the user's.", {
         "roles": mapping(roles("Roles."), "For each operation `<tool>.<operation>`, the roles that may use it through any agent.",
                          key_rule={"rule": "self.all(k, k.matches('" + OPERATION_REF + "'))",
                                    "message": "keys are <tool>.<operation>"}),
         "sets": mapping(SET, "Rights several agents share, by a name of your choice. Agents name them; a set can't name another.", max_props=64,
                         key_rule={"rule": "self.all(k, size(k) <= 63 && k.matches('" + NAME + "'))", "message": "set names are DNS labels"}),
         "agents": mapping(AGENT_GRANT, "For each Agent, by name, what it's granted and who may use it.",
                           key_rule={"rule": "self.all(k, k.matches('" + NAME + "'))", "message": "keys are Agent names"}),
         "services": mapping(SERVICE_GRANT, "For each platform service (`eval-runner`, `loop-runner`, the knowledge base), what it's granted. "
                             "What agents use while an Eval tests them counts against `eval-runner`'s budget, not theirs.",
                             key_rule={"rule": "self.all(k, k.matches('" + NAME + "'))", "message": "keys are names"}),
         "approvals": mapping(obj("Who approves it.", {
             "by": roles("The roles that may approve.", min_items=1),
             "within": duration("Refused if nobody decides in this time.", default="72h"),
         }, required=("by",)), "Operations that need a person's approval, call by call, when nobody asked: in a Loop or a scheduled run. "
                               "An `irreversible` operation that isn't listed is refused there.",
             key_rule={"rule": "self.all(k, k.matches('" + OPERATION_REF + "'))",
                       "message": "keys are <tool>.<operation>"}),
         "loops": mapping(obj("Who may start it.", {
             "startedBy": roles("The roles that may start it.", min_items=1),
         }, required=("startedBy",)), "For each Loop that people start, by name, who may.",
             key_rule={"rule": "self.all(k, k.matches('" + NAME + "'))", "message": "keys are Loop names"}),
     }, rules=[
         ("!has(self.agents) || self.agents.all(a, !has(self.agents[a].sets) || (has(self.sets) && self.agents[a].sets.all(s, s in self.sets)))",
          "an agent's sets are sets of this policy"),
         ("!has(self.services) || !('eval-runner' in self.services) || !has(self.services['eval-runner'].budget) || !has(self.services['eval-runner'].budget.then)",
          "eval-runner's budget has no then: another model would give an Eval another result"),
     ]),
     status("The policy's state.", {
         "hash": string("The hash of the version in force: at the gateways, and at a code sandbox reached directly."),
         "agents": mapping(obj("What an agent may use, its sets included.", {
             "tools": operations("Operations."),
             "models": names("Models."),
             "egress": names("EgressProfiles, besides the Org's `defaultEgress`."),
         }), "Each agent's rights in full, by its name."),
         "withheld": array(string("`<set>: <tool>.<operation>`."),
                           "Irreversible operations in a set, which it doesn't grant: list them under the agents that need them."),
         "unenforceable": array(string("A setting, and the driver that can't enforce it."),
                                "Why `Enforceable` is false. Nothing is published then: the version before stays in force."),
         "unknown": array(string("An operation, Model, EgressProfile, role, Agent or Loop named but not found."),
                          "References to nothing: allowed, reported."),
     }),
     root_rules=[("self.metadata.name == 'default'", "one AccessPolicy per Org, named default")],
     columns=[("Published", '.status.conditions[?(@.type=="Published")].status')])

ARCHETYPES = ["service", "session", "task"]
GATE = ["Pending", "Running", "Passed", "Failed", "Errored"]

# What a revision in an Agent's status has.
REVISION = {
    "number": integer("Its number, counting from 1. A revision that returns keeps its number."),
    "image": string("Its image."),
    "hash": string("The hash of what makes it a revision: `image`, `settings`, `resources` and `port`. Equal hashes are the same revision. "
                   "The number before the `-` says how it was made."),
    "template": string("The template its sandboxes are made from, and the start of their names. It changes without a new revision when the platform's part does, "
                       "such as a gateway's address."),
}
# What one that has sandboxes has too. An old revision gets no message, so the history doesn't have these.
REACHED = {
    "port": integer("Where it listens. `spec.port` can already be the next revision's.", minimum=1024, maximum=65535),
    "sandboxes": names("`service`: its sandboxes that have started and are ready. `agent-proxy` sends nothing to any other, and without a `port` nothing at all. "
                       "A name leaves the list before its sandbox is stopped.", max_items=20),
}

kind("Agent", "agents", "Namespaced",
     "An agent: how it runs, what it needs, and how it's released and reached.",
     obj("The agent.", {
         "archetype": string("How it runs.", enum=ARCHETYPES, default="service"),
         "image": string("Its image, by digest. It meets the contract in docs/AGENT-GUIDE.md, whatever framework is inside.", pattern=DIGEST_IMAGE),
         "port": integer("Where it listens in its sandbox.", minimum=1024, maximum=65535, default=8080),
         "resources": obj("Its sandbox's limits.", {
             "cpu": quantity("CPU.", "1"),
             "memory": quantity("Memory.", "1Gi"),
         }, default={}),
         "replicas": integer("`service`: sandboxes of the revision serving, sharing its requests; 1 if none.", minimum=1, maximum=20),
         "settings": free("Given to the agent as `AGENT_SETTINGS` (JSON, at most 30 KiB). Free-form."),
         "needs": obj("What it needs. Checked against the AccessPolicy; grants nothing.", {
             "tools": array(string("An operation: `<tool>.<operation>`.", pattern=OPERATION_REF, max_length=128), "Operations.", unique=True),
             "models": names("Models."),
         }, default={}),
         "fallback": mapping(name("The Model that answers instead."),
                             "For a Model in `needs`, the one that answers when its provider fails. Both are in `needs`, so both must be granted. "
                             "Only one step: the second has no fallback of its own in that call.", max_props=16),
         "egress": names("EgressProfiles, for hosts besides the platform's own; the Org's `defaultEgress` if none. Any other must be granted in the AccessPolicy."),
         "idle": duration("`session`: suspend a sandbox after this long without a message. Its files are stored then, so a crash loses those changed since."),
         "retain": duration("`session`: delete a suspended sandbox, and the conversation's history, after this long."),
         "task": obj("`task`: a run's limits and its result.", {
             "result": string("The folder holding the result.", pattern=r"^/workspace(/.*)?$", default="/workspace/out"),
             "retain": duration("How long a finished run, its history included, is kept.", default="24h"),
             "timeout": duration("A run's time limit, all its attempts together; a run over it is stopped, and has failed. Waiting for an approval doesn't count.", default="1h"),
             "attempts": integer("How often a run that acts as the agent itself is tried, if its sandbox crashes. More than 1 only where repeating it is "
                                 "harmless: every operation in `needs` is `read`, and it has no egress of its own. A run a person started isn't tried again: "
                                 "their token went with the sandbox.", minimum=1, maximum=5, default=1),
             "input": inputs("What a run is given besides its goal, by name; all are required. From the person starting it, "
                             "the webhook's JSON body, or the Loop's `input`."),
         }),
         "schedule": obj("`task`: what starts its runs, instead of a person. They act as the agent itself.", {
             "cron": string("A cron schedule, in UTC.", pattern=r"^(\S+\s+){4}\S+$"),
             "webhook": boolean("Started by `agent-proxy`'s `/trigger/<org>/<agent>`."),
             "goal": string("The run's goal.", min_length=1, max_length=4096),
         }, required=("goal",), rules=[
             ("has(self.cron) != (has(self.webhook) && self.webhook)", "a schedule sets exactly one of cron and webhook: true"),
         ]),
         "evals": array(obj("An Eval. It runs against every new revision.", {
             "name": name("The Eval."),
             "blocks": boolean("The gate: a revision must pass it before it gets traffic. Otherwise it only reports.", default=False),
             "minPass": integer("The pass rate it needs, in percent.", minimum=1, maximum=100, default=100),
             "cron": string("Also run it against the revision serving, on this schedule, in UTC. Only reports.",
                            pattern=r"^(\S+\s+){4}\S+$"),
         }, required=("name",)), "`service` and `session`: the Evals that test it.", max_items=16),
         "card": obj("`service` and `session`: its A2A card, which tells clients what it does.", {
             "description": string("What it does, for people.", pattern=VISIBLE, max_length=1024),
             "skills": array(obj("A skill.", {
                 "name": string("Its name.", pattern=VISIBLE),
                 "description": string("What it does.", pattern=VISIBLE),
             }, required=("name",)), "Its skills."),
         }),
     }, required=("image",), rules=[
         ("!has(self.fallback) || (has(self.needs.models) && self.fallback.all(m, m in self.needs.models && self.fallback[m] in self.needs.models))",
          "fallback names Models in needs, on both sides"),
         ("!has(self.fallback) || self.fallback.all(m, self.fallback[m] != m)", "a Model is not its own fallback"),
         ("!has(self.idle) || self.archetype == 'session'", "idle is for session agents"),
         ("!has(self.retain) || self.archetype == 'session'", "retain is for session agents; tasks set task.retain"),
         ("!has(self.task) || self.archetype == 'task'", "task is for task agents"),
         ("!has(self.schedule) || self.archetype == 'task'", "schedule is for task agents"),
         ("!has(self.replicas) || self.archetype == 'service'", "replicas is for service agents"),
         ("!has(self.schedule) || !has(self.schedule.cron) || !has(self.task) || !has(self.task.input) || self.task.input.size() == 0",
          "a cron run has no input: nobody gives it one"),
         ("!has(self.evals) || self.archetype in ['service', 'session']", "evals is for service and session agents"),
         ("!has(self.evals) || self.evals.all(e, self.evals.filter(f, f.name == e.name).size() == 1)", "an Eval is listed once"),
         ("!has(self.card) || self.archetype in ['service', 'session']", "card is for service and session agents"),
     ]),
     status("The agent's state.", {
         "endpoint": string("Where it's reached: `https://<agent-proxy's host>/<org>/<agent>`."),
         "identityClient": string("Its client's id in the identity provider."),
         "audience": string("The audience, or scope, a client asks for in a token to call it. The identity provider's driver decides its form."),
         "missingGrants": array(string("An operation or Model in `needs`, or an EgressProfile, that the AccessPolicy doesn't grant."),
                                "Why `Granted` is false."),
         "heldBy": names("The Holds stopping it, its Org's included. `Ready` is false while there's one."),
         "revisions": obj("Its revisions.", {
             "current": obj("The revision serving.", {
                 **REVISION,
                 **REACHED,
                 "since": string("When it started serving (RFC 3339)."),
                 "returned": boolean("It served before and came back, without passing its Evals again."),
                 "replacing": array(obj("A sandbox that must go.", {
                     "sandbox": name("Its name."),
                     "since": string("Since when it must go (RFC 3339)."),
                 }), "Sandboxes that must go, since a host or a credential was taken away. A connection from before can still be open there. "
                     "Also those of earlier revisions."),
             }),
             "candidate": obj("A revision being released, or the newest one that didn't pass.", {
                 **REVISION,
                 **REACHED,
                 "gate": string("The result of the Evals that block, together.", enum=GATE),
             }),
             "history": array(obj("A revision before the current one.", {
                 **REVISION,
                 "gate": string("What the Evals that block said.", enum=GATE),
                 "since": string("When it last started serving (RFC 3339). None if it never did."),
                 "until": string("When it last stopped serving (RFC 3339)."),
                 "ready": boolean("Its template and snapshot are kept, so it can return at once. The newest one that served is."),
             }), "The last ten, newest first. One that passed and served can return without passing again.", max_items=10),
         }),
         "evals": array(obj("An Eval's newest result.", {
             "name": string("The Eval."),
             "revision": integer("The Agent's revision it tested."),
             "source": string("The Eval's own revision: its ConfigMap's hash, or the specification's commit."),
             "state": string("Its result. `Errored` says something about the eval, not the agent, and never counts as a pass.", enum=GATE),
             "passRate": number("The pass rate, in percent."),
             "failed": array(string("A case's or behaviour's id."), "What failed."),
             "finishedAt": string("When (RFC 3339)."),
         }), "The newest result of each Eval."),
         "sandboxes": obj("`session` and `task`: its sandboxes.", {
             "running": integer("Running."),
             "suspended": integer("Suspended."),
             "crashed": integer("Crashed, and not dealt with yet."),
             "lastCrash": obj("The newest crash.", {
                 "sandbox": string("The sandbox's name."),
                 "at": string("When (RFC 3339)."),
                 "message": string("Why, as the sandboxes' driver says."),
                 "outcome": string("What became of it. `Restored`: a session, from its last snapshot and its history. `Retried`: a run, from its start. "
                                   "`Failed`: a run with no attempt left.", enum=["Restored", "Retried", "Failed"]),
             }),
         }),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "') && size(self.metadata.name) <= 30 && !self.metadata.name.contains('--')",
                  "an Agent's name is a DNS label of at most 30 characters, without '--' (it names clients and sandboxes)")],
     columns=[("Archetype", ".spec.archetype"),
              ("Revision", ".status.revisions.current.number"),
              ("Ready", '.status.conditions[?(@.type=="Ready")].status')],
     short=["ag"])

kind("Eval", "evals", "Namespaced",
     "A test of agents: fixed questions with exact checks, or whole conversations graded by a model. Agents list the Evals that test them.",
     obj("The eval.", {
         "description": string("What it tests.", min_length=1, max_length=1024),
         "cases": obj("Single questions, each with facts the answer must or must not contain. Checked by code, without a model.", {
             "configMap": name("A ConfigMap in the Org's namespace, with `golden.yaml`, `redteam.yaml` or both."),
         }, required=("configMap",)),
         "conversations": obj("Conversations of several turns with simulated people, graded from their traces by an eval framework.", {
             "driver": driver("The framework's driver.", default="metis"),
             "specification": obj("The folder with the specification, in the framework's own format.", {
                 "git": GIT,
             }, required=("git",)),
             "models": obj("The Models the framework itself uses, granted to the service `eval-runner`.", {
                 "persona": name("Plays the people."),
                 "judge": name("Grades the conversations. Never a Model the tested Agent needs: a model is lenient with itself."),
             }, required=("persona", "judge")),
             "mustPass": array(string("A behaviour's id.", pattern=r"^[A-Za-z0-9][A-Za-z0-9._-]*$", max_length=63),
                               "Behaviours of which every graded run must pass, whatever the overall rate: that rate is an average, and hides a single failure.",
                               unique=True),
         }, required=("specification", "models")),
         "users": array(obj("A test user.", {
             "name": string("Its name in the identity provider, as a case's `user` or a persona's `metadata.user` gives it.",
                            pattern=r"^[A-Za-z0-9][A-Za-z0-9._@-]*$", max_length=100),
             "role": string("Its role.", pattern=ROLE, max_length=128),
             "credential": secret_ref("Its password, in the controller's namespace. Its annotation `loopstrata.org/org` must name the Org."),
         }, required=("name", "role", "credential")),
             "Who asks. Tools really run, so these users must own only test data.", min_items=1, max_items=32),
         "timeout": duration("A run's time limit; a run over it is `Errored`.", default="1h"),
         "retain": duration("How long a run's report is kept.", default="720h"),
     }, required=("description", "users"), rules=[
         ("has(self.cases) != has(self.conversations)", "an eval sets exactly one of cases and conversations"),
         ("self.users.all(u, self.users.filter(v, v.name == u.name).size() == 1)", "user names are unique"),
     ]),
     status("The eval's state. Results are in the status of the Agents it tests.", {
         "source": string("Its revision: the ConfigMap's hash, or the specification's commit."),
         "usedBy": integer("How many Agents list it."),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "')", "an Eval's name is a DNS label")],
     columns=[("Used by", ".status.usedBy"), ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

kind("Loop", "loops", "Namespaced",
     "A business process run by agents: its goal, how it's measured, its stages, and when a person decides. Grants nothing.",
     obj("The loop. Each iteration runs the stages in order, then measures the targets; it ends when they're met.", {
         "goal": string("What it's for, in words: given to every stage's agent.", min_length=1, max_length=4096),
         "targets": array(obj("A measure the goal is met by.", {
             "name": name("Its name."),
             "operation": string("The operation that measures it, with no arguments: `<tool>.<operation>`, with effect `read`, on a Tool that acts as the agent. "
                                 "Called as the service `loop-runner`.", pattern=OPERATION_REF, max_length=128),
             "field": string("The number in its result, as a dotted path.", pattern=r"^[A-Za-z_][A-Za-z0-9_.]*$", max_length=128, default="value"),
             "min": number("Met at this or more."),
             "max": number("Met at this or less."),
         }, required=("name", "operation"), rules=[
             ("has(self.min) || has(self.max)", "a target sets min, max or both"),
         ]), "How the goal is measured, independently of the agents. All must be met; none means one pass through the stages is enough.",
             max_items=16),
         "scope": names("What it acts on, as names the Org agrees on. Loops sharing one never run at the same time.", max_items=16),
         "priority": integer("Which of the Loops waiting for the same scope goes first: the higher.", minimum=0, maximum=100, default=50),
         "trigger": obj("What starts a run: exactly one.", {
             "cron": string("A cron schedule, in UTC.", pattern=r"^(\S+\s+){4}\S+$"),
             "webhook": boolean("Started by `agent-proxy`'s `/trigger/<org>/loops/<loop>`; its JSON body is the input."),
             "person": boolean("Started by a person the AccessPolicy's `loops` allows. The run still acts as the agents, not as them."),
         }, rules=[
             ("[has(self.cron), has(self.webhook) && self.webhook, has(self.person) && self.person].filter(x, x).size() == 1",
              "a trigger sets exactly one of cron, webhook: true and person: true"),
         ]),
         "input": inputs("What a run is given, by name; all are required."),
         "stages": array(obj("A stage: one run of one Agent.", {
             "name": name("Its name."),
             "agent": name("A `task` Agent of the Org, without a `schedule`. It gets the goal, the inputs it declares and the results of the stages before it."),
             "goal": string("This stage's part of the goal.", min_length=1, max_length=4096),
             "pause": boolean("Wait for a person to accept its result before going on.", default=False),
         }, required=("name", "agent", "goal")), "The stages, in order.", min_items=1, max_items=16),
         "budget": obj("What one run may spend. Out of budget with targets unmet, it asks a person.", {
             "iterations": integer("Passes through the stages.", minimum=1, maximum=20, default=1),
             "time": duration("Running time; waiting for a person doesn't count.", default="1h"),
             "modelTokens": integer("Model tokens, all stages together.", minimum=1),
         }, default={}),
         "escalate": obj("Who decides at a pause, when a stage fails, and when the budget is spent.", {
             "to": roles("The roles that may decide.", min_items=1),
             "within": duration("The run is stopped if nobody decides in this time.", default="72h"),
         }, required=("to",)),
         "suspended": boolean("Starts no run, and stops the current one before its next stage.", default=False),
     }, required=("goal", "trigger", "stages", "escalate"), rules=[
         ("self.stages.all(s, self.stages.filter(t, t.name == s.name).size() == 1)", "stage names are unique"),
         ("!has(self.targets) || self.targets.all(s, self.targets.filter(t, t.name == s.name).size() == 1)", "target names are unique"),
         ("!has(self.trigger.cron) || !has(self.input) || self.input.size() == 0", "a cron run has no input: nobody gives it one"),
     ]),
     status("The loop's state. Each run's record is in the database in `use.state`.", {
         "missing": array(string("An Agent, operation, role or grant."), "Why `AgentsReady` or `Granted` is false."),
         "heldBy": names("The Holds stopping it: its own, its Org's, or an Agent's in its stages. `Ready` is false while there's one."),
         "targets": array(obj("A target, as last measured.", {
             "name": string("Its name."),
             "value": number("The value."),
             "met": boolean("Whether it's met."),
             "measuredAt": string("When (RFC 3339)."),
         }), "The targets."),
         "lastRun": obj("The newest run.", {
             "id": string("Its id."),
             "state": string("Its state.", enum=["Queued", "Running", "Waiting", "Done", "Stopped", "Failed"]),
             "stage": string("The stage it's at."),
             "iteration": integer("The pass it's on, counting from 1."),
             "startedAt": string("When it started (RFC 3339)."),
             "finishedAt": string("When it finished (RFC 3339)."),
         }),
     }),
     root_rules=[("self.metadata.name.matches('" + NAME + "')", "a Loop's name is a DNS label")],
     columns=[("Suspended", ".spec.suspended"), ("Last run", ".status.lastRun.state"),
              ("Ready", '.status.conditions[?(@.type=="Ready")].status')])

kind("Hold", "holds", "Namespaced",
     "An emergency stop for an Agent, a Loop or the whole Org. It lives outside git, takes effect at once, and can only stop things.",
     obj("The hold. It can't be changed: delete it to let things go on, and create another if needed.", {
         "agent": name("The Agent to stop. It needn't exist yet."),
         "loop": name("The Loop to stop."),
         "org": boolean("Stops every Agent, Loop and Eval of the Org."),
         "reason": string("Why, for whoever finds it stopped.", min_length=1, max_length=1024),
         "by": string("Who created it: their username in Kubernetes, which policies/holds.yaml checks.", min_length=1, max_length=256),
         "until": string("When it ends by itself (RFC 3339, in UTC); the controller deletes it then. If none, when someone deletes it.", pattern=TIME),
     }, required=("reason", "by"), rules=[
         ("[has(self.agent), has(self.loop), has(self.org) && self.org].filter(x, x).size() == 1", "a Hold stops exactly one of agent, loop and org: true"),
         ("self == oldSelf", "a Hold can't be changed: delete it and create another"),
     ]),
     status("The hold's state.", {
         "since": string("When `agent-proxy` began refusing (RFC 3339)."),
         "sandboxes": integer("Sandboxes it suspended or stopped."),
     }),
     columns=[("Agent", ".spec.agent"), ("Loop", ".spec.loop"), ("Org", ".spec.org"), ("By", ".spec.by"), ("Reason", ".spec.reason")])

# Each kind's conditions, in the order the controller works through them; `Ready` sums them up.
CONDITIONS = {
    "Platform": ["DriversFound", "ConfigValid", "Reachable", "GatewaysDeployed", "Ready"],
    "Org": ["NamespaceReady", "IdentityReady", "SandboxesReady", "TracesReady", "AuditReady", "Ready"],
    "EgressProfile": ["Valid", "Ready"],
    "Model": ["Available", "Ready"],
    "Tool": ["OperationsFound", "Published", "Ready"],
    "Knowledge": ["DatasetReady", "Ingested", "ToolPublished", "Ready"],
    "Memory": ["StoreReady", "ToolPublished", "Ready"],
    "AccessPolicy": ["Enforceable", "Published", "Ready"],
    "Agent": ["IdentityReady", "Granted", "Recoverable", "GatewaysReady", "RevisionReady", "GatePassed", "Ready"],
    "Eval": ["SourceReady", "Granted", "Ready"],
    "Loop": ["StateReady", "AgentsReady", "Granted", "Ready"],
    "Hold": ["InForce", "Stopped", "Ready"],
}
