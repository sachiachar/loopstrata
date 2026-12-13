"""What each driver says about itself: what it serves, its settings and what it can enforce.

These describe the drivers the design is written against, so that `generate.py` can check a Platform
the way the controller will. None is built yet. DRIVERS.md has the contract; a driver made elsewhere
ships the same description in its own package.
"""
from model import URL, duration, mapping, obj, string

# What not every product can do. A resource that needs one its driver lacks is refused, never
# weakened. Anything else in the contract is required of every driver.
FEATURES = {
    "rate-limits": ("models", "`perUser` and `rate` limits"),
    "budgets": ("models", "daily budgets with a fallback, and an Org's `limits.modelTokensPerDay`"),
    "fallback": ("models", "an Agent's `fallback`"),
    "openapi": ("tools", "Tools with an `openapi` backend"),
    "approvals": ("tools", "AccessPolicy `approvals`"),
    "org-issuers": ("models, tools", "an Org with its own identity provider behind a shared gateway"),
    "org-projects": ("traces", "several Orgs sharing one trace store"),
    "suspend": ("sandboxes", "`session` agents"),
    "code-sessions": ("code", "a `codeSandbox` with `keep: session`"),
}

GUARD = ["off", "monitor", "block"]


# The keys a provider's Secret holds: sets to choose from, or none where no Secret is needed.
API_KEY = [["api-key"]]
OAUTH = [["client-id", "client-secret"], ["client-id", "username", "password"]]   # client credentials, or a service account


def described(parts, url=True, config=None, features=(), keys=(), **more):
    return {"parts": parts, "url": url, "config": config or obj("None.", {}), "features": list(features), "keys": list(keys), **more}


def auth_of(provider):
    """How the model gateway signs in to a model service: its `config.auth`, or the driver's only way."""
    return provider.get("config", {}).get("auth") or DRIVERS.get(provider["driver"], {}).get("auth")


def keys_of(provider):
    """The sets of keys its Secret may hold; empty if it needs no Secret."""
    d = DRIVERS[provider["driver"]]
    return d["keys_by_auth"][auth_of(provider)] if "keys_by_auth" in d else d["keys"]


# `parts` are those of the Platform's `use`, and two that other resources name: `model-api` (a Model's
# provider) and `evals` (an Eval's framework). `auth` is how a model service is signed in to, unless its
# `config.auth` says otherwise, and `signs` the ways a model gateway can. `read_api` is how a trace store is read, and `reads` those an eval framework can.
DRIVERS = {
    "casdoor": described(["identity"], keys=OAUTH),
    "akamai-ai-api-manager": described(
        ["models", "tools"],
        config=obj("Its settings.", {
            "project": string("The project to deploy to.", min_length=1),
            "environment": string("The project's environment.", default="main"),
            "batch": duration("Changes within this window become one deploy.", default="60s"),
            "firewall": obj("Firewall for AI.", {
                "prompt": string("On every prompt.", enum=GUARD, default="block"),
                "answer": string("On every answer.", enum=GUARD, default="block"),
            }, default={}),
        }, required=("project",)),
        # As designed. `approvals` isn't checked on the product yet: COMPATIBILITY.md.
        features=["rate-limits", "budgets", "fallback", "openapi", "approvals"], signs=["api-key", "oauth"],
        keys=[["deploy-key"]]),   # and `tunnel-token`, if it reaches backends through a tunnel
    "anthropic": described(["model-api"], url=False, auth="api-key", keys=API_KEY),
    "openai-compatible": described(["model-api"], auth="api-key", keys_by_auth={"api-key": API_KEY, "oauth": OAUTH, "none": []}, config=obj("Its settings.", {
        "auth": string("How the gateway signs in: with a fixed key, with a token it gets for itself at `tokenUrl` and renews, or not at all.",
                       enum=["api-key", "oauth", "none"], default="api-key"),
        "tokenUrl": string("`oauth`: where the gateway exchanges the credential for a token.", pattern=URL),
        "scope": string("`oauth`: the scope to ask for, if the service needs one."),
        "audience": string("`oauth`: the audience to ask for, if the service needs one."),
    }, rules=[
        ("(self.auth == 'oauth') == has(self.tokenUrl)", "auth: oauth needs a tokenUrl, and only it has one"),
        ("self.auth == 'oauth' || (!has(self.scope) && !has(self.audience))", "scope and audience are for auth: oauth"),
        ("!has(self.tokenUrl) || self.tokenUrl.startsWith('https://')", "tokenUrl is https: the credential is sent to it"),
    ])),
    "ragflow": described(["knowledge"], keys=API_KEY, resource_config=obj("A Knowledge's settings.", {
        "method": string("How documents are split.", enum=["naive", "qa", "manual", "paper", "book", "laws", "table"], default="naive"),
        "tokens": {"type": "integer", "description": "Tokens a chunk.", "minimum": 64, "maximum": 8192, "default": 512},
    })),
    "langfuse": described(["traces"], features=["org-projects"], keys=[["public-key", "secret-key"]], read_api="langfuse-v4"),
    # Any store that takes OpenTelemetry over HTTP. It only sends: no projects to keep, nothing to read back.
    "otlp": described(["traces"], read_api=None, config=obj("Its settings. Each key of the credential's Secret is a header too.", {
        "headers": mapping(string("The value."), "Headers that aren't secret, such as a project's name."),
    })),
    "substrate": described(["sandboxes"], url=False, features=["suspend"]),
    "postgresql": described(["state"], url=False, keys=[["url"]], config=obj("Its settings.", {
        "retain": duration("How long finished runs and decisions are kept.", default="8760h"),
    })),
    "akamai-functions": described(["code"], features=["code-sessions"], keys=API_KEY, languages=["python", "typescript"], longest="30s"),
    "metis": described(["evals"], url=False, model_api="openai-chat", reads=["langfuse-v4"]),
}
