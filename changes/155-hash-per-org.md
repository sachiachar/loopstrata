### Changed

- A change of one Org no longer writes the gateway rules of every other Org. agentgateway's driver gives each Org's rules a hash of their own. The route that says which configuration a copy uses keeps the hash of the whole. With 16,000 objects, a deploy without one Org takes 1.6 s, and took 14 s ([#155](https://github.com/sachiachar/loopstrata/issues/155)).
- The response header `x-loopstrata-config` at agentgateway has the hash of the Org's own part, and no longer that of the whole configuration.
