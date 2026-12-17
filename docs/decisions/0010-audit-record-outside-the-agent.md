# 0010. The audit record is made outside the agent

| Status | Date |
|---|---|
| Merged, and open for objections in [#38](https://github.com/sachiachar/loopstrata/issues/38) until at least 24 Dec 2026 | 16 Dec 2026 |

## The problem

An auditor asks what an agent did, for whom, and who allowed it. Traces can't prove that, since the agent writes them itself. A `service` agent, which keeps nothing between requests, doesn't even have a history.

## The decision

- **`agent-proxy` and the identity broker make the record.** Users' requests pass the first, and the agent's calls pass the second. No agent can change it or leave something out.
- **Each Org decides if it wants one.** Nothing is recorded without its `audit`.
- **No record, no answer.** If a record can't be written, the message or the call is refused.
- **Only the audit service can read it,** for a person with the role and a reason. Each look is recorded too.

## What we refused

| Instead | Why not |
|---|---|
| Use the agent's traces | The agent writes them |
| Go on if a record can't be written | Whoever stops the audit service could then act without being seen |
| Use the stored conversations | Agents in version 1 don't store any. More programs can open that storage |
| Let the gateways write it | They don't see the user's message, and each product writes in another form |

## What follows

- An agent's developers have nothing to do for it.
- **If the audit service is down, the agents of each Org with an `audit` stop.**
- **It can hold personal data,** if the Org asks for whole conversations. We checked no law.
- **It can't prove that no record was removed.** That needs a bucket that locks objects.
- On 17 Dec 2026, none of it was built. [#38](https://github.com/sachiachar/loopstrata/issues/38) proposes to correct four weak points.

## Links

- **Issue:** [#38](https://github.com/sachiachar/loopstrata/issues/38)
- **Pull request:** [#25](https://github.com/sachiachar/loopstrata/pull/25)
- **Details:** [The audit record](../ARCHITECTURE.md#the-audit-record)
