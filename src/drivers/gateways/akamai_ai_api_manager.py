from model import duration, obj, string

from ..base import describe

GUARD = ["off", "monitor", "block"]

# `signs` is how a model gateway can sign in to model services.
# As designed. `approvals` isn't checked on the product yet: COMPATIBILITY.md.
DRIVER = describe(
    "Akamai AI API Manager", "AI Gateway for models and MCP Gateway for tools, with Firewall for AI.",
    config=obj("Its settings.", {
        "project": string("The project to deploy to.", min_length=1),
        "environment": string("The project's environment.", default="main"),
        "batch": duration("Changes within this window become one deploy.", default="60s"),
        "firewall": obj("Firewall for AI.", {
            "prompt": string("On every prompt.", enum=GUARD, default="block"),
            "answer": string("On every answer.", enum=GUARD, default="block"),
        }, default={}),
    }, required=("project",)),
    features=["rate-limits", "budgets", "fallback", "openapi", "approvals"], signs=["api-key", "oauth"],
    keys=[["deploy-key"]], keys_note="`tunnel-token` too, if it reaches backends through a tunnel")
