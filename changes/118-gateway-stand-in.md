### Changed

- The controller's test with the example customer [examples/acme/](examples/acme/) now deploys to a stand-in for agentgateway. The Platform becomes `Ready`, and the test checks that the gateway gets the example's limits, Models and operations. The Agent still waits, since it needs a Knowledge, whose loop isn't built ([#118](https://github.com/sachiachar/loopstrata/issues/118)).
