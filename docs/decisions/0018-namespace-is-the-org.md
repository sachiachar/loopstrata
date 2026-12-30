# 0018. An Org's namespace is the Org

| Status | Date |
|---|---|
| Accepted | 11 Dec 2026 |

## The problem

Each Agent, Tool and AccessPolicy belongs to one Org. Something must say which. If that can be wrong, or a team can choose it, one Org reaches another's agents or data.

An Agent could have a field, such as `org: acme`. On 30 Dec 2026 we asked if this would hide Kubernetes better, and kept the namespace.

## The decision

- **The Org `acme` has one namespace, `acme`.** The controller makes it.
- **What is in that namespace belongs to that Org.** These kinds have no field for their Org.
- **A resource refers only to its own namespace,** or to a kind that all Orgs share: Platform, Org, Model and EgressProfile are cluster-wide.
- **The name isn't proof.** The namespace must have [the Org's owner mark](../CONTROLLER.md#the-owner-mark). Only the controller may set it.

## What we refused

The reasons weren't written down on 11 Dec. These are of 30 Dec 2026.

| Instead | Why not |
|---|---|
| Cluster-wide Agents with a field `org` | Kubernetes' rights and Argo CD's projects can be limited to a namespace, and not to a field's value. Each write would need a check of ours. A right to list Agents would show every Org's |
| A namespace, and a field `org` too | The two could disagree. If they must be the same, the field says nothing new |
| Several namespaces for one Org | Nobody needs it yet. If somebody does, the Org should list them, so that a team still can't choose its Org |

## What follows

**Good**
- An error in our own code isn't enough to give a team rights in another Org's namespace.
- Two Orgs can each have an Agent with the same name.
- An Org's Secrets are beside what uses them, and apart from other Orgs'.
- Users don't see the namespace as such. An agent's address has the Org's name.

**Bad**
- **An Org's name can't change,** since Kubernetes can't rename a namespace. Only `displayName` can.
- **An Org can't be split** into a namespace for each team, or for test and production.
- **People who write the YAML must know** that `namespace` means the Org.
- **The protection is only as good as the rights that are given.** An Argo CD project that may write to every namespace doesn't keep two teams apart. On 30 Dec 2026, no document here said how to limit it for each Org.

## Links

- **Issue:** [#327](https://github.com/sachiachar/loopstrata/issues/327), opened later. It also proposes how to limit Argo CD
- **Commit:** [the Org and its namespace](https://github.com/sachiachar/loopstrata/commit/f46be52). There was no pull request in this repository yet.
- **Details:** [the scope of each kind](../DATA-MODEL.md), [the kinds](../API.md), [what the admission policies refuse](../CONTROLLER.md#what-the-admission-policies-refuse)
