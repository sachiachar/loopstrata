### Added

- agentgateway's driver enforces `perUser` limits and daily budgets in tokens, for an agent and for an Org. All copies of the gateway count together. This needs the new setting `counter` in the provider's `config`, and a counter that [counter.yaml](src/controller/drivers/gateways/agentgateway/counter.yaml) installs. Without the setting, a policy with limits isn't `Enforceable`, and the reason names the setting. It ran [as programs](tests/agentgateway/README.md#limits-over-two-copies) and [on a cluster](tests/agentgateway/README.md#limits-on-a-cluster), with the driver alone. A stream that the caller stops early counts as 0 tokens ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
- A driver's description can say that a feature needs a setting, with `feature_settings`.

### Changed

- `budget.then` needs a feature of its own, `budget-switch`, and no longer `budgets`. `akamai-ai-api-manager` has both ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
