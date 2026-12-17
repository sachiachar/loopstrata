# 0005. Hold, an emergency stop, is a kind of its own

| Status | Date |
|---|---|
| Accepted | 13 Dec 2026 |

## The problem

An agent does harm, and somebody must stop it now. All other changes go through git and a review, or wait for a gateway to deploy.

## The decision

- **A Hold is a resource that one person creates directly in the cluster.** It stops an Agent, a Loop or an Org.
- **It can only stop things.** It grants nothing and changes nothing, so it's safe outside git. No other resource of ours has this exception.
- **Nobody can edit it.** It names the person who created it, and why.
- **A team can't end another person's Hold** (added on 16 Dec 2026). That takes its creator, or somebody with the right `release`.

## What we refused

| Instead | Why not |
|---|---|
| Remove the agent in git | That takes a reviewed commit |
| Remove its rights | That takes a deploy of the gateway |
| Let Kubernetes' own rights (RBAC) alone say who may delete one | A right to delete is for every Hold in the namespace. A team could then end a Hold on its own agent |

## What follows

- `agent-proxy`, the only way in to an agent, refuses at once, even if the controller is down. The controller then suspends the sandboxes.
- **A Hold isn't in git.** Kubernetes' audit log keeps who created and deleted it.
- **If a part can't see the newest Holds, it must refuse what's new.** After 30 seconds without the API server, no agent gets a new request. The identity broker then refuses new calls too. [Requests already sent go on](../AGENT-PROXY.md#its-view-of-the-cluster).
- **Clusters don't share Holds.** Create one [in the Org's own cluster](../CONTROLLER.md#several-clusters).
- The policies are tested on a real API server. On 17 Dec 2026, the parts that obey a Hold weren't built.

## Links

- **Issue:** none
- **Commit:** [Hold](https://github.com/sachiachar/loopstrata/commit/5cf4bc5)
- **Pull request:** [#22](https://github.com/sachiachar/loopstrata/pull/22), for who may end one
- **Details:** [API.md](../API.md#hold), [CONTROLLER.md](../CONTROLLER.md#holds), [holds.yaml](../../policies/holds.yaml)
