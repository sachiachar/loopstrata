### Changed

- The three rules for every driver are final: mark objects, log decisions, and send a credential only to the hosts that its Secret names. [Decision 0015](docs/decisions/0015-mark-objects-log-decisions.md) has the first two, and [0009](docs/decisions/0009-secrets-name-their-hosts.md) the third. agentgateway's driver doesn't write the decision log yet ([issue 276](https://github.com/sachiachar/loopstrata/issues/276)).
