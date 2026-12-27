### Added

- An install file for agentgateway, [gateway.yaml](src/controller/drivers/gateways/agentgateway/gateway.yaml). A copy that stops finishes its open calls, of up to 5 minutes, and an autoscaler adds and removes copies. With agentgateway's own settings, a copy cut them after 55 s ([#158](https://github.com/sachiachar/loopstrata/issues/158)).

### Fixed

- A copy of agentgateway that stops no longer holds back `Published`. Before, a deploy wasn't live until that copy had finished its open calls: up to 5 minutes with the new settings ([#158](https://github.com/sachiachar/loopstrata/issues/158)).
