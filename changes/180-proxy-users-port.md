### Added

- `agent-proxy` has [its port for users](docs/AGENT-PROXY.md#what-it-offers-to-clients). It lets only the edge in, checks the token and the role, limits each user, and gives the agent's card. Refusals have A2A's form, and those about a right are in the decision log. **It sends no message to an agent yet,** and answers `NotReady`: the request's id isn't built.
