# 0014. Each OpenAPI Tool gets a checked document and a gateway of its own

| Status | Date |
|---|---|
| Accepted | 26 Dec 2026 |

## The problem

A Tool with an `openapi` backend gives agents a business API as tools. The tool gateway must turn its OpenAPI document into tools. Four things stood in the way:

- **agentgateway 1.8.1 can't do it with its Kubernetes resources.** Only its standalone mode reads an OpenAPI document, from a file.
- **One bad document fails that whole file.** In a shared file, one Org's mistake stops other Tools, and perhaps other Orgs.
- **The driver contract had no place for a document,** and no way to go on without one Tool that doesn't start.
- **An Org's team can change its document at any time.** An approved `read` could become a `DELETE`, with nobody asked.

## The decision

The maintainer decided these on 22, 25 and 26 Dec 2026.

- **The driver gets a checked copy of the document,** and never its address. The reader makes the copy, with only the operations that the Tool names. The controller checks it again and keeps it. `Tool.API` and `Accepted.Documents` carry it, for any product.
- **At agentgateway, each `openapi` Tool gets a small gateway of its own,** behind the first one. The first gateway still checks the token, the grant and the role of each call.
- **The small gateways run in a namespace of their own, without Secrets.** Whoever installs Loopstrata makes it. Admission policies limit what the controller may start there.
- **An AccessPolicy approves where each call goes:** the document's one server, and each operation's method and path. If one changes, nobody gets the operation until the policy changes.
- **A new policy version waits a minute at most for a document that isn't read yet.** The version before stays in force meanwhile.
- **A deploy can go live without a Tool that doesn't start.** The driver names it in `Live.Left`. It may do so only once nobody reaches more of that Tool than this deploy gives.
- **A Tool stays live if its document can't be read any more,** from the last checked copy. There's no time limit.

## What we refused

| Instead | Why not |
|---|---|
| Wait for agentgateway to support it in Kubernetes | On 25 Dec 2026, neither `v1.9.0-alpha.1` nor `main` had it |
| Raw config in the first gateway | All Orgs' documents would share one process, and each change restarts it |
| One small gateway for all Orgs, or for each Org | One bad document stops the other Tools in it. One for each Org stays the fallback, if one for each Tool costs too much |
| The small gateways in the first gateway's namespace | It holds the model keys, and a Deployment there could mount them |
| Approve only the document's hash | Each small change would need a new approval |
| Fill in the method and path later, from the first copy that's read | It approves what nobody could have seen |
| A policy that doesn't wait for a document | Most first installs would need a second change of the policy |
| Take a Tool away when its document can't be read | The reader serves all Orgs. If it's down, their working Tools would stop |

## What follows

**Good**
- Each Tool fails alone. Other Tools and other Orgs go on.
- An approved operation can't move to another method, path or server.
- A fault of the reader, or of the server with the document, stops no call.

**Bad**
- **More parts run.** Each Tool has a pod, a Service, a ConfigMap and a NetworkPolicy. An idle small gateway used 20 MB. Many at once weren't tried.
- **Each small gateway has one copy only.** If its node fails, that Tool stops until Kubernetes starts it again.
- **Each call takes a second hop.** For half of the calls, both gateways together added about 1 to 2 ms, on 25 Dec 2026.
- **The cluster must enforce NetworkPolicy.** Without it, a sandbox could call a small gateway without the first gateway's checks.
- **A small gateway's network reaches the Org's whole namespace,** and not only the one API. Its file names only that API.
- **The security owner must read the document.** No status shows the approved methods and paths. The other parts, such as parameters and descriptions, aren't approved.
- **To approve the same names again,** the security owner must change something in the policy. [#123](https://github.com/sachiachar/loopstrata/issues/123) is open for that.
- **A team can't stop a Tool by turning off its document.** It deletes the Tool, or the security owner changes the policy. While the document can't be read, nobody sees a change of it.
- **Some APIs are left out:** over TLS, outside the Org's own namespace, or with a document that isn't OpenAPI 3.0.

**Built and run by 26 Dec 2026.** The whole path ran on a real cluster, for two Orgs with a real Keycloak. A test played the agent. Not run: a real agent, a document that changes with the loops, and load. That a Tool stays live was tested with stand-ins only. Just after a first start, calls or the status can be wrong for some seconds: [#224](https://github.com/sachiachar/loopstrata/issues/224).

## Links

- **Issue:** [#84](https://github.com/sachiachar/loopstrata/issues/84). Also [#176](https://github.com/sachiachar/loopstrata/issues/176) for the approval, [#197](https://github.com/sachiachar/loopstrata/issues/197) for `Live.Left` and the small gateways, and [#214](https://github.com/sachiachar/loopstrata/issues/214) for a document that can't be read
- **Pull requests:** [#166](https://github.com/sachiachar/loopstrata/pull/166), [#174](https://github.com/sachiachar/loopstrata/pull/174), [#182](https://github.com/sachiachar/loopstrata/pull/182), [#190](https://github.com/sachiachar/loopstrata/pull/190), [#205](https://github.com/sachiachar/loopstrata/pull/205), [#221](https://github.com/sachiachar/loopstrata/pull/221), [#225](https://github.com/sachiachar/loopstrata/pull/225) and [#232](https://github.com/sachiachar/loopstrata/pull/232)
- **Details:** [Tool](../CONTROLLER.md#tool), [The trimmed copy](../CONTROLLER.md#the-trimmed-copy), [Waiting for a document](../CONTROLLER.md#waiting-for-a-document), [Gateways](../CONTROLLER.md#gateways), [the driver's skill](../../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools) and [0004](0004-one-driver-contract.md)
