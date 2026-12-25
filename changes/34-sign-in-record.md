### Added

- An identity driver says [how a user's token is checked](docs/CONTROLLER.md#how-a-users-token-is-checked), as data. The controller writes it for each Org to the ConfigMap `signin-<org>`. It's for `agent-proxy`, which isn't built, so no program reads it yet. Keycloak's record was checked with tokens of a real Keycloak 26.8.3.

### Security

- The record of an earlier identity provider goes before all other steps. It also goes if the Org's place at the provider is another's.
