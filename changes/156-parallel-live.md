### Changed

- agentgateway's driver asks up to 16 copies of the gateway at the same time which configuration they have, with one connection for each. It asked one after the other ([#156](https://github.com/sachiachar/loopstrata/issues/156)).

### Fixed

- A copy of a gateway that still has an earlier configuration of the controller's causes no new deploy. The gateways' loop waits for it, and `GatewaysDeployed` names it. After 30 seconds, and then later and later, it sends the live configuration again, in case somebody put the earlier one back ([#156](https://github.com/sachiachar/loopstrata/issues/156)).
