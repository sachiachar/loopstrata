### Fixed

- The controller reads a Tool's OpenAPI document again only when a spec changes, after a fault, or [every 10 minutes](docs/CONTROLLER.md#what-wakes-a-loop).
  Before, each change of the Platform's status had it read the documents of every Tool of every Org, such as when one Org's rights were deployed at a gateway.
