### Added

- [limits.sh](tests/agentgateway/limits.sh) tries limits and budgets on a cluster, with a real agentgateway and [counter.yaml](src/controller/drivers/gateways/agentgateway/counter.yaml). It runs beside an installation, and removes its own parts. It [passed on LKE](tests/agentgateway/README.md#limits-on-a-cluster) on 29 December 2026 ([#119](https://github.com/sachiachar/loopstrata/issues/119)).

### Fixed

- When the API server refuses a resource, agentgateway's driver now names an admission policy as a possible cause too. Before, it named only the version of agentgateway ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
