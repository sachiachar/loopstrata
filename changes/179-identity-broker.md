### Added

- [The identity broker](docs/IDENTITY-BROKER.md), in [src/broker/](src/broker/). It checks which sandbox calls, and opens the request's id. Then it exchanges the user's token, and sends the call to the Org's model or tool gateway. So an agent needs no token. Its tests use stand-ins for Substrate, the identity provider and the gateway. **No agent can use it yet:** no loop writes its routes, and it has no image.
- [Its rights in Kubernetes](policies/identity-broker-rights.yaml). They let it read Holds, and its own namespace.

### Changed

- `agent-proxy` and the identity broker share one view of the cluster, in [src/controller/follow/](src/controller/follow/). Nothing changes for `agent-proxy`.
