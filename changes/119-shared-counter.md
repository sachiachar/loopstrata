### Added

- [Decision 0016](docs/decisions/0016-shared-counter-for-limits.md): agentgateway's copies will count limits and budgets together, with Envoy's `ratelimit` and Valkey. Without that counter, the driver refuses them. This isn't built yet ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
