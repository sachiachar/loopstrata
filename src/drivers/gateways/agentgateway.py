from model import NAME, integer, obj, string

from ..base import describe

# Built in part, in Go: src/controller/drivers/gateways/agentgateway/. Written against agentgateway 1.8.1.
# `org-issuers`: each rule checks the issuer and the agent together. A run with hand-made rules showed this on 17 Dec 2026, and the driver's own rules
# on 18 Dec 2026, with a stand-in issuer: tests/agentgateway/README.md. `openapi`: each Tool gets a small agentgateway of its own, and only if the provider's
# config has `openapi`. Without it, the driver leaves the Tool out and says why. `rate-limits` and `budgets`: the driver has them only if the config has `counter`,
# since each copy of the gateway counts its own calls: docs/decisions/0016-shared-counter-for-limits.md. The other features aren't rendered, so resources that need
# them are refused.
# `signs`: an api-key only. An `mcp` Tool can have a key too, but an `openapi` Tool can't yet: the driver leaves it out and says why.
# The controller needs no Secret: it writes the gateway's configuration in Kubernetes, with the rights in policies/controller-agentgateway.yaml,
# and for `openapi` Tools in policies/controller-openapi.yaml.
DRIVER = describe(
    "agentgateway", "An open-source gateway for models and MCP tools, in the cluster. Its rules are Kubernetes resources, and each copy reports which it uses.",
    config=obj("Its settings.", {
        "namespace": string("The namespace of its Gateway. The driver writes its routes and policies there, and the controller needs rights there.",
                            pattern=NAME, max_length=63, default="loopstrata-gateways"),
        "gateway": string("The name of its Gateway, of the class `agentgateway`.", pattern=NAME, max_length=63, default="gateway"),
        "port": integer("The port of the Gateway's listener, on each copy.", minimum=1, maximum=65535, default=80),
        "counter": obj("Where all copies of the gateway count together, for limits and for budgets in tokens: Envoy's `ratelimit`. counter.yaml, beside the driver, installs one. Without this setting, the driver enforces neither, so what needs them is refused.", {
            "namespace": string("Its namespace. It isn't the Gateway's, where the controller can read Secrets, or an Org's.", pattern=NAME, max_length=63),
            "service": string("The name of its Service.", pattern=NAME, max_length=63, default="ratelimit"),
            "port": integer("The port of its Service, for gRPC.", minimum=1, maximum=65535, default=8081),
        }, required=["namespace"]),
        "openapi": obj("For Tools with an `openapi` backend. Each gets a small gateway of its own, which turns the calls into calls of its API. Without this setting, the driver leaves these Tools out.", {
            "namespace": string("A namespace for the small gateways only. It holds no Secrets, and isn't an Org's or the Gateway's. policies/controller-openapi.yaml makes one, with the controller's rights.", pattern=NAME, max_length=63),
            "image": string("The image of agentgateway, with its digest, in the version that the Gateway runs: `<image>@sha256:<digest>`. Another image gives each Tool a new small gateway.",
                            pattern=r"^[a-z0-9][a-zA-Z0-9._:/-]*@sha256:[0-9a-f]{64}$", max_length=512),
            "toolsPerOrg": integer("The most `openapi` Tools that one Org can have here, since all Orgs share the namespace. Of more, the first by name are served.", minimum=1, maximum=1000, default=20),
        }, required=["namespace", "image"]),
    }),
    features=["openapi", "org-issuers", "rate-limits", "budgets"], feature_settings={"rate-limits": "counter", "budgets": "counter"}, signs=["api-key"])
