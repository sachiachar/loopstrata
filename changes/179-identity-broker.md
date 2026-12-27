### Added

- [The identity broker](docs/IDENTITY-BROKER.md), in [src/broker/](src/broker/). It checks which sandbox calls, and opens the request's id. Then it exchanges the user's token, and sends the call to the Org's model or tool gateway. So an agent needs no token. Its tests use stand-ins for Substrate, the identity provider and the gateway. **No agent can use it yet:** no loop writes its routes, and it has no image.
- [Its rights in Kubernetes](policies/identity-broker-rights.yaml). They let it read Holds, and its own namespace.
- agentgateway's driver says where each Model and an Org's Tools are. The identity broker needs these addresses ([#177](https://github.com/sachiachar/loopstrata/issues/177)).

### Changed

- **All Tools of an Org are at one address at agentgateway,** `/tools/<org>`. Before, each Tool had its own, `/tools/<org>/<tool>`, and that's gone. An agent sees only what it's granted. If one Tool's server fails, the others go on. The descriptions that an agent reads in place of the servers' instructions are those of its own Tools. **An Org's MCP servers need a form of the protocol in common:** with one of only 2025-06-18 and one of only 2026-07-28, a client can lose the Tools of the second ([#177](https://github.com/sachiachar/loopstrata/issues/177)).
- **Models see a tool as `<tool>_<operation>`,** with one underscore instead of two. So the names of a Tool, a Knowledge and a Memory may be one character longer.
- agentgateway's driver leaves out an operation whose name a model API would refuse: longer than 64 characters with the Tool's name, or with a dot in the backend's name.
- `agent-proxy` and the identity broker share one view of the cluster, in [src/controller/follow/](src/controller/follow/). Nothing changes for `agent-proxy`.
