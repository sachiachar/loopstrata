# 0020. Each Org names a trace store of its own

| Status | Date |
|---|---|
| Accepted | 30 Dec 2026 |

## The problem

A trace store keeps what an Org's agents did. The Platform listed all trace stores among its `providers`, and an Org chose one with `use.traces`. With a store for each Org:

- **The Platform changed for each new Org.**
- **The Platform takes 64 providers at most.** That also limited the number of Orgs.
- **One Org's store that was down made the whole Platform not `Ready`,** though the other Orgs went on.

## The decision

- **Each Org has a trace store of its own.** With Langfuse, that's a server of its own, with its own databases and bucket.
- **The Org describes it in `traces`,** in the shape of a provider. It's optional. `use.traces` is gone, on the Platform and on the Org.
- **What's wrong with a store shows in that Org's `TracesReady`,** and never on the Platform.
- **Two Orgs can't use one store with the same key.** The driver still checks whose project the key opens.
- **All other parts stay on the Platform,** since Orgs can share them.

## What we refused

| Instead | Why not |
|---|---|
| Keep the list on the Platform, and choose from it on each Org | The three problems stay |
| Allow both places | Two ways to say one thing, and two places to look |
| Let an Org describe any provider of its own | Nothing needs that yet |
| One Langfuse for all Orgs, with a project for each | Not written down at the time. One fact speaks against it: whoever runs or breaks into that server reaches every Org's traces |

## What follows

**Good**
- A new Org needs no change to the Platform.
- A store that's down concerns one Org only.
- Nobody gets a new right. Only the platform's own people write an Org, and the store's Secret stays in the controller's namespace.

**Bad**
- **It was a breaking change.** Each install had to move its stores, together with the new controller. An Org's key could be missing for a moment.
- **Each Org costs more.** Its Langfuse needs a PostgreSQL, a ClickHouse, a Valkey and a bucket, and somebody must update and back up each.
- **A store that's down can show later:** the controller looks at an Org every 10 minutes if all is well, and looked at the Platform each minute.
- **`traces` decides where an Org's data goes.** So the security owner must approve each change to it.
- **The controller doesn't enforce a server for each Org.** Two Orgs can still name one Langfuse, each with its own project and key. That's for tests only.

**On 31 Dec 2026,** the controller had run with a real Langfuse and this field. Two servers, one for each Org, and the move of a running install hadn't been tried in this repository.

## Links

- **Issue:** [#343](https://github.com/sachiachar/loopstrata/issues/343)
- **Pull request:** [#346](https://github.com/sachiachar/loopstrata/pull/346)
- **Details:** [an Org's traces](../API.md#traces), [the key for traces](../CONTROLLER.md#the-key-for-traces), [how to move an install](https://github.com/sachiachar/loopstrata/blob/ff9e7dac70d203a3e36d8654e9e28dfbff09765c/changes/343-traces-on-the-org.md), [what may be done with its key](0019-prove-that-agents-only-send-traces.md)
