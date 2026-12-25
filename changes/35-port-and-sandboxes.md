### Added

- An Agent's status has `port` and `sandboxes`, for the revision that serves and for the candidate: where it listens, and which sandboxes have started ([reference](docs/REFERENCE.md#agent)). `agent-proxy` will send messages only there. Nothing writes these fields yet.
