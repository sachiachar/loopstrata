### Added

- **The first agent ran,** for two customers [on a real cluster](tests/two-customers/README.md#results). A signed-in user's request went through `agent-proxy` to a small test agent, and from there through the identity broker and agentgateway to a model and a tool. The model and the tools were stand-ins. No agent for real work has run yet.
- If an agent's program hangs or ends, [the controller makes its sandbox again](docs/CONTROLLER.md#what-is-built-of-an-agent). It waits until every replica of `agent-proxy` with a fresh view says that the agent doesn't answer.
- Manifests for [`agent-proxy`](src/proxy/README.md#in-a-cluster) and [the identity broker](src/broker/README.md#in-a-cluster). Their images aren't published yet.
- A test on a cluster of [what a suspend ends](tests/cluster/README.md#what-a-suspend-ends): it ended a sandbox's open connections.

### Changed

- The controller looks at an Agent that serves every 15 seconds, and not every minute. So it notices a crash sooner.

### Fixed

- Agents' traces are kept: Substrate's router marked most requests as not to be recorded. `agent-proxy` now sends the header `x-client-trace-id`, which stops that.
