### Fixed

- The test of a gateway that refuses every configuration no longer fails by chance. It moved the clock before the controller had saved the time of the next try ([#227](https://github.com/sachiachar/loopstrata/issues/227)).
