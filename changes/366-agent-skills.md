### Added

- Skills for coding agents that build an agent for Loopstrata: `add-agent` to choose the type and for the steps, `agent-answer` for one call to a model, and `agent-tools` for tools and a conversation. The guide for agent developers also warns of `trust_env=False` in Python's `httpx`, which ignores the platform's certificate authorities ([#366](https://github.com/sachiachar/loopstrata/issues/366)).
