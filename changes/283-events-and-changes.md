### Added

- The controller writes [Events](docs/CONTROLLER.md#events) on an Agent: a version starts, another version serves, a sandbox is replaced. A retry makes no new one ([#283](https://github.com/sachiachar/loopstrata/issues/283)).
- The controller's log has [a line for each change](docs/CONTROLLER.md#the-log-of-changes) that it makes at Keycloak, Substrate and agentgateway, with the resource and its generation ([#283](https://github.com/sachiachar/loopstrata/issues/283)).

### Changed

- The controller may create Events in an Org's namespace. Install [controller-rights.yaml](policies/controller-rights.yaml) again before the new version: without it, it works, but logs an error for each Event ([#283](https://github.com/sachiachar/loopstrata/issues/283)).
