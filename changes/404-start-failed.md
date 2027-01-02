### Fixed

- A version of an agent that can't start, such as one with a wrong image, now says so: `RevisionReady` is false with the reason `StartFailed`. The controller waits longer after each try, up to 5 minutes. Before, the status said `Waiting`, and it tried every few seconds.
