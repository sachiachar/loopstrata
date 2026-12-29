from model import array, duration, obj, string

from ..base import describe

GUARD = ["off", "monitor", "block"]
MASK = ["off", "monitor", "mask", "block"]

# `signs` is how a model gateway can sign in to model services.
# As designed. `approvals`, `cost-budgets` and `usage` aren't checked on the product yet: COMPATIBILITY.md and the driver's skill.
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
        # Off if not given: masking changes what an agent reads, so a person decides what may be hidden from it.
        "masking": obj("Personal data and secrets, found by their pattern in the gateway itself. Names and street addresses aren't found.", {
            "prompt": string("At the model gateway: in what agents send to models, tools' results included.", enum=MASK, default="off"),
            "answer": string("At the model gateway: in what models answer, the arguments of tool calls included.", enum=MASK, default="off"),
            "toolResult": string("At the tool gateway: in what tools return.", enum=MASK, default="off"),
            "types": array(string("A type, such as `finance-credit-card`, or a group of them, such as `pii`, `secret` or `id-sg`, as the product names them.",
                                  pattern=r"^[a-z][a-z0-9]*(-[a-z0-9]+)*$", max_length=63),
                           "What to look for.", min_items=1, max_items=64, unique=True),
        }, required=("types",), rules=[
            ("self.prompt != 'off' || self.answer != 'off' || self.toolResult != 'off'", "masking needs prompt, answer or toolResult: with all of them off, it does nothing"),
        ]),
    }, required=("project",)),
    features=["rate-limits", "budgets", "budget-switch", "cost-budgets", "usage", "fallback", "openapi", "approvals"], signs=["api-key", "oauth"],
    keys=[["deploy-key"]], keys_note="`tunnel-token` too, if it reaches backends through a tunnel")
