### Added

- The controller starts a `service` Agent once it has its rights: [what is built](docs/CONTROLLER.md#what-is-built-of-an-agent). It releases a new version beside the one that serves, and switches when the new one answers. It makes a crashed sandbox again. It was tested with stand-ins for the products, and no agent ran.
- The controller limits what each sandbox may reach, before all its other steps for an Agent. A host that's taken away goes also if the Agent isn't `Granted` any more.
- The controller asks each replica of `agent-proxy` [where it sends requests](docs/AGENT-PROXY.md#the-address-for-the-controller), before it deletes an earlier version's sandboxes.
- An agent gets `OTEL_EXPORTER_OTLP_HEADERS`, with the headers that [the platform fills in](docs/AGENT-GUIDE.md#what-youre-given).

### Changed

- **Before you upgrade:** the controller needs two new flags, `--identity-broker` and `--agent-proxy`. It doesn't start without them. Install [policies/agent-proxy-rights.yaml](policies/agent-proxy-rights.yaml) again too, and take the new volume from [deployment.yaml](src/controller/deployment.yaml).
- The names of the keys in an Org's Secret `traces` have the store's host in them. So a new store's key can't go to the store before.
