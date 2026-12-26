### Fixed

- A Model or an MCP Tool isn't called live while agentgateway has no keys for its Org's tokens. The AccessPolicy's `Published` is then `False`, with the new reason `KeysMissing`. Before, it could be `True` while each valid token got 401. Other Orgs go on as usual ([#252](https://github.com/sachiachar/loopstrata/issues/252)).

### Changed

- The driver contract: a gateway's `Live` can name an Org's Model that doesn't go live, as `Model <org>/<model>`, and not only a Tool ([#252](https://github.com/sachiachar/loopstrata/issues/252)).
