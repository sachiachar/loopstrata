### Added

- agentgateway's driver serves Tools with an `openapi` backend. Each gets [a small gateway of its own](.claude/skills/driver-agentgateway/SKILL.md#openapi-tools), which has only the approved operations.
  Set `openapi` in the provider's `config` to switch it on. The admission policies for the small gateways' namespace aren't built yet.

### Changed

- If a Tool doesn't go live at a gateway, the gateways' loop sends the same configuration again, after 30 seconds and then later and later ([how](docs/CONTROLLER.md#a-tool-that-doesnt-go-live)).
- [The driver contract](docs/DRIVERS.md#what-a-driver-must-do): a driver may name a Tool in `Live.Left` once nobody reaches more of it than the deploy gives. Before, nobody could reach it at all.
- The gateways' loop reads each kept OpenAPI document only once, and not at each look.
