# 0016. The gateways count limits together, in a shared counter

| Status | Date |
|---|---|
| Accepted | 29 Dec 2026 |

## The problem

An AccessPolicy and an Org can limit the requests and the model tokens of a user, an agent, a service or an Org. The gateway enforces that. But it runs in 2 to 10 copies, and agentgateway 1.8.1 counts its local limits in each copy alone. A limit of 20 requests can then become 200. Its local limits also have no unit for a day.

## The decision

- **All copies of agentgateway count in one place.** For each call, they ask [Envoy's `ratelimit`](https://github.com/envoyproxy/ratelimit), which keeps its counts in [Valkey](https://github.com/valkey-io/valkey).
- **Both are new parts of an install,** if a gateway with agentgateway's driver must enforce limits or budgets in tokens.
- **Without a counter, the driver refuses these limits,** with the reason. It never counts in each copy instead.
- **If the counter doesn't answer, the call is refused.**

## What we refused

| Instead | Why not |
|---|---|
| agentgateway's local limits | Each copy counts alone, and there's no limit for a day |
| agentgateway's own budgets, in a shared database | In 1.8.1, they work only for API keys in a configuration file. Our agents have tokens, and our driver writes Kubernetes resources |
| Redis, in place of Valkey | [From version 8](https://github.com/redis/redis/blob/unstable/LICENSE.txt), its licence is RSALv2, SSPLv1 or AGPLv3. Valkey's, BSD-3-Clause, is on the [CNCF's allowlist](https://github.com/cncf/foundation/blob/main/policies-guidance/allowed-third-party-license-policy.md), and `ratelimit`'s own CI tests it with Valkey too |

## What follows

**Good**
- A limit means the same with 2 copies and with 10.
- One counter serves requests for each minute and tokens for each day. A day is a day in UTC.

**Bad**
- **An install has two more parts** to run, update and watch.
- **When the counter is down, the calls that need it are refused.** So it must be as available as the gateways.
- **If Valkey loses its data, the counts start again at 0.** An agent can then use its budget twice on that day.
- **A budget can be passed.** Tokens are counted after the answer, so calls in progress go on. If that report fails, its tokens are never counted.
- **Some mistakes let calls through without an error,** such as a claim that a token lacks. [The driver's skill](../../.claude/skills/driver-agentgateway/SKILL.md#limits-and-the-shared-counter) lists them. The driver must prevent each one that it can.
- **It can't move an agent to a cheaper Model** when a budget is spent (`budget.then`). That needs another part, and an issue of its own.

**On 29 Dec 2026,** nothing of this was built or run. It comes from the code of agentgateway 1.8.1 and of `ratelimit` at [f69b44c](https://github.com/envoyproxy/ratelimit/tree/f69b44c). These points were still open:
- how a gateway's configuration names its counter;
- who installs the two, and in which namespace;
- whether Valkey keeps its data over a restart;
- how one Org's counts stay apart from another's. The names of the counts must hold the Org's uid, as [0015](0015-mark-objects-log-decisions.md) asks of other objects.

## Links

- **Issue:** [#119](https://github.com/sachiachar/loopstrata/issues/119), with [the findings](https://github.com/sachiachar/loopstrata/issues/119#issuecomment-8173582703) and [the decision](https://github.com/sachiachar/loopstrata/issues/119#issuecomment-8173793303)
- **Pull request:** [#310](https://github.com/sachiachar/loopstrata/pull/310)
- **Details:** [Budgets](../API.md#budgets), [the driver's skill](../../.claude/skills/driver-agentgateway/SKILL.md#limits-and-the-shared-counter)
