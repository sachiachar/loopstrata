# 0004. Every product behind one driver contract

| Status | Date |
|---|---|
| Accepted | 13 Dec 2026 |

## The problem

The first API had a kind for each gateway, and each kind held settings of one product. An Org's traces went to Langfuse. But companies use different products, and a contract written around one product fits only that product.

## The decision

- **Loopstrata reaches every outside product through a driver.** The Platform names each product in the same way.
- **Nothing about one product goes in the API.** It goes in that product's driver, or in the driver's own settings.
- **A driver says what its product can enforce.** If a resource needs more, it's refused with the reason.

## What we refused

| Instead | Why not |
|---|---|
| The kinds AIGateway and MCPGateway | The Platform's list of providers replaced them. A new product then needs a driver, and no change to the API |
| To apply a resource in part, if the product can't do all of it | A limit that looks set but isn't enforced is worse than none |
| A process of its own for each driver | Not refused for ever. It's worth adding once people want drivers that they didn't review |

## What follows

- Another vendor's product changes the Platform, and not everyone's resources.
- **A driver is trusted code.** It runs in the controller and reads its product's Secret.
- **Drivers are compiled in** (since 16 Dec 2026). To use one made elsewhere, you build the controller's image with it.
- **The API server can't check a driver's settings.** Our own checks do.
- **The contract becomes fixed only later.** Each part must first work with two different products. On 17 Dec 2026, no driver was built.

## Links

- **Issue:** none. [#32](https://github.com/sachiachar/loopstrata/issues/32), [#33](https://github.com/sachiachar/loopstrata/issues/33), [#34](https://github.com/sachiachar/loopstrata/issues/34), [#37](https://github.com/sachiachar/loopstrata/issues/37), [#39](https://github.com/sachiachar/loopstrata/issues/39) and [#41](https://github.com/sachiachar/loopstrata/issues/41) propose changes to the contract, and not to this decision.
- **Commit:** [the open data model](https://github.com/sachiachar/loopstrata/commit/0183dc7)
- **Details:** [DRIVERS.md](../DRIVERS.md), [GOVERNANCE.md](../../GOVERNANCE.md#no-vendor-comes-first)
