### Added

- A script makes the key of an Org's Langfuse, and nobody has to copy it: [new-key.sh](src/controller/drivers/traces/langfuse/new-key.sh). That key can read traces. So the driver `langfuse` has a new setting, `checkUrl`, and accepts such a key only if `url` accepts new traces and nothing else. The controller tries this each minute, and takes the key away if a call gets through. A key that can't read works as before. It [ran on LKE](tests/langfuse/README.md#results) with Langfuse 4.101.0 and agentgateway 1.8.1 ([#344](https://github.com/sachiachar/loopstrata/issues/344)).
