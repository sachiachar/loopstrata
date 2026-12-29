### Changed

- The driver contract has `Address` for the driver of a model service: the whole address where the model gateway calls it. A `url` on a provider of `anthropic` now has no effect at the gateway either ([#312](https://github.com/sachiachar/loopstrata/issues/312)).

### Fixed

- A Model of the driver `anthropic` gets its address at the gateway without a `url` on the provider. Before, agentgateway's driver left it out with `NotSupported`. It ran on LKE on 29 December 2026, with a real gateway and Anthropic's API ([#312](https://github.com/sachiachar/loopstrata/issues/312)).
- When a gateway's driver leaves something out, the status of the AccessPolicy and of the Agent says that the controller's log has the reason ([#312](https://github.com/sachiachar/loopstrata/issues/312)).
