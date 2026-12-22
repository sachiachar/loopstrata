### Added

- The controller's [loop for AccessPolicies](docs/CONTROLLER.md#accesspolicy). It accepts a version only if the gateways can enforce all of it, and keeps it in `policy-<org>`. A version that's refused leaves the one before in force. If an AccessPolicy is deleted, its rights stay for now. It was tested with a stand-in for the gateway, and stopped after each write.
- A grant holds only for what was accepted. The record has the uid of each Agent and Tool. It also has each Tool's host and [`actsAs`](docs/CONTROLLER.md#tool), and each operation's effect and name at the backend. What's made again, added or changed since gets nothing until the AccessPolicy changes. The message of `Enforceable` names it. The host of an `mcp` backend is held to the record too. A change of only a Tool's `credential` still needs no approval.
- The loop reads the names of Agents and Tools from the API server, and not from its copy in memory. So a name that only that copy lacks is still recorded.
- If `policy-<org>` is lost, the loop [makes it again](docs/CONTROLLER.md#a-lost-record) from a gateway's record. If the records with the present spec differ, it takes none.
- `Published` of an AccessPolicy and of a Tool with an `openapi` backend, from the gateways' records. It's `False` if the gateway refused the change, or if its driver left a part of it out.
- The reason `TooLarge`: a policy of more than 400 KiB, or whose rules [don't fit in a gateway's record](docs/CONTROLLER.md#what-it-stores).

### Changed

- The controller may write the status of AccessPolicies.
- The gateways' loop uses `policy-<org>` only if it has the Org's owner mark. A refused change in `live-<org>--<provider>` also names its policy record.
- If an Org's rules grow too large for its record, the gateways' loop leaves out that Org's change only. The other Orgs' changes go live.
- The controller's tests wait less for the API server. The Go job in CI may take 30 minutes, and the documented command for the controller's tests has `-timeout 25m`.
- [With Argo CD](docs/CONTROLLER.md#with-argo-cd), Agents and Tools get no health check, and an AccessPolicy goes in a later sync wave than its Agents and Tools. So a Tool that isn't approved, or is broken, stops no wave. Argo CD then shows no health for Agents and Tools. This was read in Argo CD's code, and not tried on a cluster. The health check isn't written yet. The wave of Knowledges, Memories, Evals and Loops isn't settled. Nor is what to do when an earlier wave stops a change of the policy.
