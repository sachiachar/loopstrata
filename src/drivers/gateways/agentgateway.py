from model import NAME, integer, obj, string

from ..base import describe

# Built in part, in Go: src/controller/drivers/gateways/agentgateway/. Written against agentgateway 1.8.1.
# `org-issuers`: each rule checks the issuer and the agent together. A run with hand-made rules showed this on 17 Dec 2026, and the driver's own rules
# on 18 Dec 2026, with a stand-in issuer: tests/agentgateway/README.md. The other features aren't rendered, so resources that need them are refused. `signs`: an api-key only.
# The controller needs no Secret: it writes the gateway's configuration in Kubernetes, with the rights in policies/controller-agentgateway.yaml.
DRIVER = describe(
    "agentgateway", "An open-source gateway for models and MCP tools, in the cluster. Its rules are Kubernetes resources, and each copy reports which it uses.",
    config=obj("Its settings.", {
        "namespace": string("The namespace of its Gateway. The driver writes its routes and policies there, and the controller needs rights there.",
                            pattern=NAME, max_length=63, default="loopstrata-gateways"),
        "gateway": string("The name of its Gateway, of the class `agentgateway`.", pattern=NAME, max_length=63, default="gateway"),
        "port": integer("The port of the Gateway's listener, on each copy.", minimum=1, maximum=65535, default=80),
    }),
    features=["org-issuers"], signs=["api-key"])
