### Added

- The controller's [loop for AccessPolicies](docs/CONTROLLER.md#accesspolicy). It accepts a version only if the gateways can enforce all of it, and keeps it in `policy-<org>`. A version that's refused leaves the one before in force. If an AccessPolicy is deleted, its rights stay for now. It was tested with a stand-in for the gateway, and stopped after each write.
- A grant holds only for what was accepted. The record has the uid of each Agent and Tool. It also has each Tool's host, and [each operation's effect and name at the backend](docs/CONTROLLER.md#tool). What's made again, added or changed since gets nothing until the AccessPolicy changes. The message of `Enforceable` names it.
- If `policy-<org>` is lost, the loop [makes it again](docs/CONTROLLER.md#a-lost-record) from a gateway's record.
- `Published` of an AccessPolicy and of a Tool with an `openapi` backend, from the gateways' records. It's `False` if the gateway refused the change, or if its driver left a part of it out.
- The reason `TooLarge`: a policy of more than 400 KiB, or whose rules [don't fit in a gateway's record](docs/CONTROLLER.md#what-it-stores).

### Changed

- The controller may write the status of AccessPolicies.
- The gateways' loop uses `policy-<org>` only if it has the Org's owner mark. A refused change in `live-<org>--<provider>` also names its policy record.
- If an Org's rules grow too large for its record, the gateways' loop leaves out that Org's change only. The other Orgs' changes go live.
- The controller's tests wait less for the API server. The Go job in CI may take 30 minutes, and the documented command for the controller's tests has `-timeout 25m`.
