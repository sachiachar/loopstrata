### Fixed

- An OpenAPI Tool is `Published` only once each copy of agentgateway reaches its small gateway, and agentgateway has the keys of the Org's issuer. Before, calls could fail for up to 25 s after that. A Tool that's taken away and comes back at once stays `NotLive` until DNS has its new address, which can take a minute ([#224](https://github.com/sachiachar/loopstrata/issues/224)).
