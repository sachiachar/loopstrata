### Changed

- The driver `langfuse` asks everything at the one address that agents use. A gateway there lets two calls through, new traces and whose project the key opens, and refuses all else. [Decision 0023](docs/decisions/0023-one-address-for-a-trace-store.md) says why. It replaces 0019. It ran with stand-ins only. What the project call shows was tried with a real Langfuse 4.107.0 ([#398](https://github.com/sachiachar/loopstrata/issues/398)).
