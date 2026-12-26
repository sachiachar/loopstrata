### Added

- [The run with two customers](tests/two-customers/README.md#results) has OpenAPI Tools too. On a real cluster, the controller read each Org's document and started the small gateways. Users with different roles then called the Org's own API ([issue 228](https://github.com/sachiachar/loopstrata/issues/228)).
  Each Org's calls stayed its own, and the refused calls reached no API. No agent ran: the test plays it.
