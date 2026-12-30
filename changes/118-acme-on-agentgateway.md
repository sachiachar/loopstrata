### Changed

- The example customer in [examples/acme/](examples/acme/) uses agentgateway for models and tools, with a shared counter for its limits and budgets. Its model service `in-house` takes a key, and not OAuth. The example has no firewall and no masking any more, since agentgateway's driver has neither. The console's demo keeps all of these, with Acme's own gateways ([#118](https://github.com/sachiachar/loopstrata/issues/118)).
