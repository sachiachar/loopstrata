### Changed

- A right that's taken away in an AccessPolicy is deployed to the gateways at once. It took about a minute. It no longer waits for other changes, or for a deploy that a cut-off copy keeps open. [Issue 183](https://github.com/sachiachar/loopstrata/issues/183).

### Fixed

- An AccessPolicy that goes back to an earlier version isn't `Published` while a copy of the gateway can still have the version in between.
