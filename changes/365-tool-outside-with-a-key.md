### Added

- A Tool with an `mcp` backend can have a key, and can then be at a public host, such as a vendor's MCP server. agentgateway's driver adds the key in the header that the Tool names, and never sends the user's token there. A cluster admin allows the controller to read each key's Secret by its name ([how](docs/CONTROLLER.md#the-key-of-a-tool)). Without that, the Tool isn't `Published`, with `CredentialMissing`. It hasn't run with a real gateway yet. An `openapi` Tool with a key is still left out ([#365](https://github.com/sachiachar/loopstrata/issues/365)).
