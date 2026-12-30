### Fixed

- The agent for `agent-proxy`'s [tests with a real Substrate](tests/cluster/README.md#agent-proxys-own-code) replies in A2A 1.0's form. The proxy refused its old reply since it checks each one. A test in CI now shows if the two don't fit ([#330](https://github.com/sachiachar/loopstrata/issues/330)).
