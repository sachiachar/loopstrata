### Added

- Every 10 minutes, the controller looks for sandboxes, templates and identity clients that no Agent has any more, and removes them. They're left if a person removed an Agent's finalizer. An Agent that's made again under that name no longer waits for a person to delete the earlier one's Secret ([#396](https://github.com/sachiachar/loopstrata/issues/396)).
