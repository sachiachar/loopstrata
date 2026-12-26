### Fixed

- agentgateway's driver leaves out a Model or a Tool of an Org when so many agents may use it that their rule is longer than agentgateway takes. The AccessPolicy then isn't `Published`, and says why. Other Orgs keep theirs. Before, the driver sent the rule as it was ([#157](https://github.com/sachiachar/loopstrata/issues/157)).
