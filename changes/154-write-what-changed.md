### Changed

- agentgateway's driver writes only the objects that differ, 16 at a time. It wrote or read each object one after the other. With 4,000 objects, a deploy without one Org took 1.6 s, and 6.7 s before ([#154](https://github.com/sachiachar/loopstrata/issues/154)).

### Fixed

- A right that's taken away leaves the gateway also when a deploy has too many objects to finish in time. The driver removes what's gone before it writes anything. Before, some routes of an Org that left stayed until a later deploy.
