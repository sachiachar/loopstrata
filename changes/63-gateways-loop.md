### Added

- The controller's [gateways' loop](docs/CONTROLLER.md#what-the-gateways-loop-does-now) judges the Platform's `GatewaysDeployed`. It renders each gateway from what was accepted only, and deploys one configuration at a time. A gateway's configuration is live only when the driver says that each copy has it. One Org's change can make a deploy fail. Then the loop leaves out only that change, but still takes away the rights that it removes. A change that only takes rights away is never left out. If such a deploy fails, the loop sends it again, later and later. The records `live-<org>--<provider>` and `live--<provider>` say what's live and what's being deployed. So a restart in the middle of a deploy sends nothing twice. It was tested with a stand-in for the gateway, and stopped after each write. No loop writes `policy-<org>` yet, so no Org gets a right at a gateway.
- [The format of the records](docs/CONTROLLER.md#what-it-stores): JSON with names such as `org`, `token` and `agents`, and a test that fixes them. A Credential in JSON gives only its Secret's name and hosts, never a value.
- The provisional interface `Tokens`: an identity driver tells a gateway how to know an Org's tokens. Keycloak's driver has it, and wasn't tried with a real Keycloak.
- The two reasons `Deploying` and `NotLive`.

### Changed

- The controller's Role in `loopstrata-system` may get, list, create, update and delete ConfigMaps.
- A provider whose driver isn't a gateway's makes `GatewaysDeployed` `False`, with the reason `WrongPart`. The drivers' set doesn't check it.
- An Org whose AccessPolicy needs a feature that its gateway lacks, such as `rate-limits`, gets no rights at that gateway. Other Orgs aren't affected.
- The loop gives a gateway only Tools with an `openapi` backend. agentgateway's driver serves only `mcp` Tools. So no Tool reaches agentgateway until [issue 84](https://github.com/sachiachar/loopstrata/issues/84).
- `examples/acme` and the console's demo still use the earlier gateway driver. Issue 84 moves them to agentgateway. Until then, the controller gives the Platform of `examples/acme` `GatewaysDeployed` `False`, with `WrongPart`.
