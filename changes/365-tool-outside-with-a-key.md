### Added

- A Tool with an `mcp` backend can have a key, and can then be at a public host, such as a vendor's MCP server. agentgateway's driver adds the key in the header that the Tool names, and never sends the user's token there. A Platform admin makes the key's Secret in the controller's namespace, and it names the Org ([how](docs/CONTROLLER.md#the-key-of-a-tool)). Without that, the Tool isn't `Published`, with `CredentialMissing`. An `openapi` Tool with a key is still left out ([#365](https://github.com/sachiachar/loopstrata/issues/365)).
