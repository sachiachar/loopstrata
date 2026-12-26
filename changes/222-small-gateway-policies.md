### Added

- [policies/controller-openapi.yaml](policies/controller-openapi.yaml): the namespace of agentgateway's small gateways, the controller's rights there, and [what it may not start](docs/CONTROLLER.md#what-the-admission-policies-refuse).
  Install it if a provider's config has `openapi`. The driver's check refuses a namespace without the label `loopstrata.org/small-gateways: "true"`.

### Changed

- [controller-substrate.yaml](policies/controller-substrate.yaml) leaves out the namespace of the small gateways. Before, it refused every new Deployment by the controller, so it could make no small gateway.
