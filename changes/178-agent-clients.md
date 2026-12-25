### Added

- Keycloak's driver can give each agent a client of its own. With it, a user's token becomes a token for one gateway of the agent's Org, and for no other. No loop calls this yet, and the identity broker isn't built.

### Changed

- An agent's client at Keycloak has a part of the Agent's uid in its id. An Agent that's deleted and made again gets another id, audience and secret. The design now says that a deleted Agent's client is deleted, and not only disabled.
