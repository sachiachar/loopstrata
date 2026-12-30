### Added

- `agent-proxy` gives each user [conversation ids of their own](docs/AGENT-PROXY.md#the-conversations-id). A `service` agent gets another `contextId` than the client sent, and the user gets their own back. So nobody gets into another user's conversation by its id. If the client sends none, the proxy makes one ([#146](https://github.com/sachiachar/loopstrata/issues/146)).

### Changed

- `agent-proxy` needs a new key, `--context-key`, and doesn't start without it. **Before an upgrade, add `context.key` to the Secret `agent-proxy`** ([how to make it](docs/AGENT-PROXY.md#the-conversations-id)). Keep the key: with another one, agents lose their users' conversations ([#146](https://github.com/sachiachar/loopstrata/issues/146)).
- A `service` agent no longer gets `taskId` and `referenceTaskIds`. A `contextId` of more than 256 bytes is refused with `TooLarge` ([#146](https://github.com/sachiachar/loopstrata/issues/146)).
