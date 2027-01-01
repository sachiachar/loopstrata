### Changed

- The key of an EgressProfile was tried on a real cluster, and [the results](tests/cluster/README.md#the-key-of-an-egressprofile) are written down. The server that the tests call outside the cluster no longer gives back a token of its host, Vercel ([#377](https://github.com/sachiachar/loopstrata/issues/377)).
