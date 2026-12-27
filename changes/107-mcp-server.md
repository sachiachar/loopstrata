### Added

- [An MCP server](src/assistant/README.md) for AI tools, such as Claude Code: `describe`, `read` and `draft`. It says what kinds and drivers there are, and which of them the controller has code for. For a change it gives the errors, the effect in words, the rights it adds, and who decides each part. It saves nothing ([issue 107](https://github.com/sachiachar/loopstrata/issues/107)).

### Changed

- `check_resource` refuses a namespace that isn't a valid name, such as one with `../` in it. A namespace becomes part of a file's path.
- The console refuses YAML with aliases, or with the same field twice, and says on which line.
- In the console, a draft with several Tools opens each of them to the roles that were chosen, and not only the first. A new agent that every role may use says so in the draft's effect. A policy that the console makes itself is checked before it's shown.
- The [design pages](docs/design/index.html) say that the identity broker is built, and that a test agent called a model and a tool through it.
