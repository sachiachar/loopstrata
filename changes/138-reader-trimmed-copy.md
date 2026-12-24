### Added

- [The reader](docs/CONTROLLER.md#the-trimmed-copy) gives back a trimmed copy of a Tool's OpenAPI document, with its hash and its one server. The copy has only the Tool's operations and the components that they reference. The reader writes it again as JSON. Nothing keeps the copy yet.

### Changed

- The reader refuses a document that no gateway can serve safely. Examples are a header that a model could set and a `$ref` to another document. Another is more than one server, even on one host. The Tool's `OperationsFound` is then `False`, with the new reason `UnsafeDocument`. A copy of more than 960 KiB gives `TooLarge`.
- A document that a Tool accepted before can now be refused. Examples are a document with two servers, such as `/v1` and `/v2`, and one with a path item that's a `$ref`.
