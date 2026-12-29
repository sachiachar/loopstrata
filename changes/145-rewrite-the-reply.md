### Added

- `agent-proxy` [checks an agent's reply and writes it again](docs/AGENT-PROXY.md#the-reply), as it does with a message. It refuses names that start with `loopstrata.org/`, a key twice, a file's address, and more than 40,000 values or 100 levels. The user then gets `AgentFailed` ([#145](https://github.com/sachiachar/loopstrata/issues/145)).
- `agent-proxy` refuses [hidden text](docs/AGENT-PROXY.md#hidden-text) in a message and in a reply: the characters U+E0000 to U+E007F. The API server refuses them in an Agent's `card` ([#145](https://github.com/sachiachar/loopstrata/issues/145)).

### Changed

- A reply must have A2A 1.0's form: exactly one `message` or `task`, with its required fields. Before, any JSON passed. Install the new [agents.loopstrata.org.yaml](crds/agents.loopstrata.org.yaml) too ([#145](https://github.com/sachiachar/loopstrata/issues/145)).
