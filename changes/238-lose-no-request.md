### Fixed

- A new replica of `agent-proxy` is ready only when it has asked [each identity provider for its keys](docs/AGENT-PROXY.md#keys-and-their-rotation) once. Before, it refused good tokens with `NotSignedIn` for a moment after each start. An identity provider that doesn't answer still stops no other Org ([#238](https://github.com/sachiachar/loopstrata/issues/238)).
