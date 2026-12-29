"""What the driver descriptions share: the modules, the optional features, and the helpers that build a description."""
from model import obj, string

# The modules a platform is made of: a folder here for each, with a file for each provider's driver. `parts` are those of
# the Platform's `use`, and two that other resources name: `model-api` (a Model's provider) and `evals` (an Eval's framework).
MODULES = {
    "identity": (["identity"], "Users sign in, and agents get their tokens."),
    "gateways": (["models", "tools"], "Every model call and tool call is checked."),
    "model_services": (["model-api"], "They serve the models, behind the gateway."),
    "knowledge": (["knowledge"], "Documents agents may search."),
    "memory": (["memory"], "What agents remember about each user."),
    "code": (["code"], "Generated code runs, apart from the agent."),
    "sandboxes": (["sandboxes"], "Agents run."),
    "history": (["history", "audit"], "Conversations and runs are recorded, to outlive a crash. For an audit too, if an Org asks for it."),
    "state": (["state"], "Runs of Loops, and people's decisions."),
    "traces": (["traces"], "What agents did, step by step."),
    "evals": (["evals"], "Whole conversations are played and graded."),
}

# What not every product can do. A resource that needs one its driver lacks is refused, never
# weakened. Anything else in the contract is required of every driver.
FEATURES = {
    "rate-limits": ("models", "`perUser` and `rate` limits"),
    "budgets": ("models", "daily budgets, and an Org's `limits.modelTokensPerDay`"),
    "budget-switch": ("models", "a budget's `then`, another Model once it's spent"),
    "cost-budgets": ("models", "budgets in money, `costPerMonth`"),
    "usage": ("models", "reporting what was used, which `warnAt` needs"),
    "fallback": ("models", "an Agent's `fallback`"),
    "openapi": ("tools", "Tools with an `openapi` backend"),
    "approvals": ("tools", "AccessPolicy `approvals`"),
    "org-issuers": ("models, tools, code", "an Org with its own identity provider, or an issuer of its own, behind a shared gateway or a shared code sandbox reached directly"),
    "org-projects": ("traces", "several Orgs sharing one trace store"),
    "suspend": ("sandboxes", "`session` agents"),
    "code-sessions": ("code", "a `codeSandbox` with `keep: session`"),
    "direct": ("code", "a `codeSandbox` with `route: direct`"),
}

# The keys a provider's Secret holds: sets to choose from, or none where no Secret is needed.
API_KEY = [["api-key"]]
OAUTH = [["client-id", "client-secret"], ["client-id", "username", "password"]]   # client credentials, or a service account

# Any S3-compatible bucket, at `https://<endpoint>/<bucket>`. The keys are named as in a Knowledge's bucket.
BUCKET_KEYS = [["accessKeyId", "secretAccessKey"]]
BUCKET = obj("Its settings.", {
    "prefix": string("What every object's name starts with, if the bucket holds other things too.", pattern=r"^[A-Za-z0-9][A-Za-z0-9._/-]*/$", max_length=256),
    "region": string("The region requests are signed for.", min_length=1, default="us-east-1"),
})


def enforces(driver, feature, config):
    """Whether a driver can do it with this provider's config, and the setting that's missing if that's all it lacks."""
    if feature not in driver["features"]:
        return False, None
    setting = driver.get("feature_settings", {}).get(feature)
    return (False, setting) if setting and setting not in (config or {}) else (True, None)


def describe(title, about, parts=None, url=True, config=None, features=(), keys=(), keys_note=None, **more):
    """A driver's description, for one module.

    `title` and `about` are for people, `parts` those of the module it serves (all, if not given), `url` whether it needs
    one, `config` the schema of its settings, `features` what it can enforce, `keys` the sets of keys its Secret may hold.
    `more` is what its module asks for besides: DRIVERS.md says what. `feature_settings` is for the features that the driver
    has only if its provider's config sets something: `{feature: setting}`.
    """
    return {"title": title, "about": about, "parts": parts, "url": url, "config": config or obj("None.", {}), "features": list(features),
            "keys": list(keys), **({"keys_note": keys_note} if keys_note else {}), **more}
