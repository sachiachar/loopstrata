### Added

- `agent-proxy` and the identity broker have metrics now, at `/metrics` on port 9090: [the proxy's](docs/AGENT-PROXY.md#logs-and-metrics) and [the broker's](docs/IDENTITY-BROKER.md#metrics). They show refusals, the load, the time that each adds, and how old its view of the cluster is. They name no user. Nothing collects them yet ([#282](https://github.com/sachiachar/loopstrata/issues/282)).
- To collect them, give the collector's namespace the label `loopstrata.org/collects-metrics: "true"`. The NetworkPolicies of both programs let in only such namespaces ([#282](https://github.com/sachiachar/loopstrata/issues/282)).
