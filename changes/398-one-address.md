### Changed

- The driver `langfuse` asks everything at the one address that agents use. A gateway there lets two calls through, new traces and whose project the key opens, and refuses all else. [Decision 0023](docs/decisions/0023-one-address-for-a-trace-store.md) says why. It replaces 0019. It [ran on a real cluster](tests/langfuse/README.md#one-address-on-2-january-2027) with Langfuse 4.107.0 and agentgateway 1.8.1. A gateway that somebody opens was tried with stand-ins only ([#398](https://github.com/sachiachar/loopstrata/issues/398)).
