### Added

- The controller [keeps the trimmed copy](docs/CONTROLLER.md#keeping-the-copy) of a Tool's OpenAPI document in a ConfigMap of its own namespace. It deletes the copy when the document changes or is refused, and when the Tool is gone. No gateway gets the copy yet.

### Security

- The controller checks each trimmed copy again, and doesn't trust the reader. It applies the same rules, and must get the same bytes. An answer that has no copy, or one that fails, gives `NoAnswer`.
- The reader reads the keys of an OpenAPI document by their exact names. Before, a key such as `operationid` could hide that two operations have the same `operationId`.
- A server's address in the copy has nothing of the query in the document's own address. That query can be a token.
