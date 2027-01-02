### Fixed

- `agent-proxy` no longer refuses an Org's users while its trace store is down. It looks at `AuditReady` only for an Org with an `audit` ([#402](https://github.com/sachiachar/loopstrata/issues/402)).
