### Added

- An agent reads [the Tool's own words](docs/CONTROLLER.md#tool) in place of the backend's. agentgateway's driver replaces the server's instructions with the Tool's `description`, and an operation's description if the Tool has one. Before, the gateway didn't get these fields ([issue 246](https://github.com/sachiachar/loopstrata/issues/246)).
- [The run with two customers](tests/two-customers/README.md#results) has an MCP server for each Org, a stand-in that speaks both forms of the protocol.
