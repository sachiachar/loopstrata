### Added

- `agent-proxy` [chooses a sandbox](docs/AGENT-PROXY.md#choosing-a-sandbox) and sends it the message, once, in [src/proxy/sandboxes/](src/proxy/sandboxes/). It asks `/healthz` first, and each sandbox again every 15 seconds. Each request has a tunnel of its own. A request ends with `Interrupted` if [its sandbox dies](docs/AGENT-PROXY.md#when-a-request-ends-early), and doesn't wait for 5 minutes. No program calls it yet.
