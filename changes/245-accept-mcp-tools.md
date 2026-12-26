### Added

- The controller accepts Tools with an `mcp` backend. It asks [the reader](docs/CONTROLLER.md#the-tools-of-an-mcp-server) which tools the MCP server offers, and gives an approved Tool to the gateway. No such Tool has run with a real gateway and the controller together yet ([issue 245](https://github.com/sachiachar/loopstrata/issues/245)).

### Changed

- An accepted AccessPolicy records [the kind of each Tool's backend](docs/CONTROLLER.md#tool), and the whole address of an MCP server. If one of these changes, nobody gets the Tool until the AccessPolicy changes. A policy that was accepted before grants no `mcp` Tool: change it once after the upgrade.
