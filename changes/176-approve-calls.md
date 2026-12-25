### Added

- An accepted AccessPolicy [records where each call of an OpenAPI Tool goes](docs/CONTROLLER.md#tool): the document's server, and each operation's method and path. They're taken from the trimmed copy that the controller keeps. A new version [waits a minute at most](docs/CONTROLLER.md#waiting-for-a-document) for a document that isn't read yet, and the version before stays in force meanwhile. No gateway serves these Tools yet.

### Security

- An Org's team can't turn an approved operation into another call any more by changing its OpenAPI document, such as a `GET` into a `DELETE`. Nobody gets such an operation until the AccessPolicy changes. After the upgrade, change each AccessPolicy that grants an OpenAPI Tool once: a record from before grants none of its operations.
