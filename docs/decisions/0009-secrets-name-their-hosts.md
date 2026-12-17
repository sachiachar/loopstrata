# 0009. A Secret names the hosts that may get it

| Status | Date |
|---|---|
| Merged, and open for objections in [#32](https://github.com/sachiachar/loopstrata/issues/32) until at least 24 Dec 2026 | 16 Dec 2026 |

## The problem

The Platform has the address of each product. Somebody could change an address to their own server. The controller would then send the product's credential there.

## The decision

- **Each Secret that a person makes lists its hosts,** in the annotation `loopstrata.org/hosts`.
- **The controller compares the hosts each time before it uses the value.** If the host isn't listed, it sends nothing.
- **Nobody can change the list later,** except the controller on the Secrets that it made.

## What we refused

| Instead | Why not |
|---|---|
| Write the hosts beside the product's address | Whoever changes one could change the other |

## What follows

- Only a person who knows the value can make the Secret again with other hosts.
- **A new host needs a new Secret,** and the person who makes it needs the value.
- **The hosts aren't enough alone.** Another project at the same host can belong to somebody else. So the security owner must also approve each change of the Platform.
- An address that's fixed in a driver's code needs no entry.
- The policy for the annotation is tested on a real API server. On 17 Dec 2026, the controller's comparison wasn't built.

## Links

- **Issue:** [#32](https://github.com/sachiachar/loopstrata/issues/32). It also asks about the owner mark and the decision log.
- **Pull requests:** [#22](https://github.com/sachiachar/loopstrata/pull/22) for the policy, [#23](https://github.com/sachiachar/loopstrata/pull/23) for the design
- **Details:** [Where a Secret may be sent](../CONTROLLER.md#where-a-secret-may-be-sent)
