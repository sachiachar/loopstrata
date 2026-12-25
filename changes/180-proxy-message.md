### Added

- `agent-proxy`'s [reading of a user's message](docs/AGENT-PROXY.md#the-message), in [src/proxy/message/](src/proxy/message/). It refuses what two programs could read in two ways, and writes the rest again. A file's `raw` must be valid base64, and the proxy never opens a file's `url`. No program calls it yet.
