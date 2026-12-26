### Added

- [The request's id](docs/AGENT-PROXY.md#the-requests-id), in [src/requestid/](src/requestid/). `agent-proxy` seals the user's token into it for the identity broker, and signs it. It also names the sandbox, the Org, the Agent and the policy. So `agent-proxy` now sends a user's message to an agent, and gives back the reply. It needs two new flags, `--broker-key` and `--signing-key`. **This ran only with a program that played the router and the agent.** The broker, which opens the id, isn't built.
