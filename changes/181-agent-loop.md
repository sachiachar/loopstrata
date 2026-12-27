### Added

- The controller gives each `service` Agent [its account](docs/CONTROLLER.md#what-is-built-of-an-agent). It makes a client at the identity provider, and puts the credential in the identity broker's namespace. The Agent's status says whether the policy in force grants what it needs, and whether the live gateways and the broker have it. **No agent starts yet.**
- The controller writes [`routes-<org>`](docs/IDENTITY-BROKER.md#what-the-controller-gives-it) for the identity broker: where an Org's gateways are, how to get a token for each, and its agents. This was tested with stand-ins for the products.

### Changed

- The controller has new rights: it reads an Agent again before it makes anything for it, writes its status, and writes Secrets and ConfigMaps in `loopstrata-broker`. **Install [policies/controller-rights.yaml](policies/controller-rights.yaml) and [policies/identity-broker-rights.yaml](policies/identity-broker-rights.yaml) again before an upgrade.**
