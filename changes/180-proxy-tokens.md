### Added

- `agent-proxy`'s [checks of a user's token and role](docs/AGENT-PROXY.md#tokens), in [src/proxy/](src/proxy/README.md). They use the record `signin-<org>` and the policy in force, so they know no identity product. They were tried with tokens of a real Keycloak 26.8.3. No program calls them yet.
