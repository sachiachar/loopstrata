# 0022. A person puts every key in one place, and the controller does the rest

| Status | Date |
|---|---|
| Accepted | 1 Jan 2027 |

## The problem

A person must bring some keys to the cluster: a vendor's key for a Tool, a token for a git repository, or a credential for a provider. In the design, a provider's key was in the controller's namespace, and a key that an Org's resource names was in the Org's namespace.

The controller has no right to read an Org's own Secrets. So on 1 Jan 2027, a cluster admin had to allow each Tool's key by its name. That made work for cluster operations each time, also when a key was replaced.

## The decision

- **A Platform admin puts every key in the controller's namespace.** They already have the right to create a Secret there, and the controller already has the right to read it.
- **The resource in git names the Secret.** The review in git is the approval. Nobody gives the controller a right for a key.
- **A key that an Org's resource names is for one Org,** which its annotation `loopstrata.org/org` names. Without the right name, the controller doesn't use it.
- **The Secret still names its hosts,** as [0009](0009-secrets-name-their-hosts.md) says. Nobody can change either annotation later.
- **The controller makes all other Secrets itself:** copies for the gateways and the sandboxes, and the agents' credentials.

## What we refused

| Instead | Why not |
|---|---|
| A cluster admin allows each key's Secret by its name. This was built first | Each new key and each replaced key waits for cluster operations. It needs a Role and a RoleBinding for each key |
| A Platform admin makes that Role | Kubernetes lets nobody give a right that they don't have. So they would need the right to read the keys, or the right `escalate` |
| The controller may read all Secrets in an Org's namespace | It could then read secrets that have nothing to do with Loopstrata. The review in git doesn't limit a controller that somebody took over |
| One Secret for each Org, with all its keys | To replace one key, somebody must make it again with all of them. Its list of hosts would cover all keys, so one vendor's key could go to another vendor |
| No annotation for the Org, since git is reviewed | If the reviewers miss a mistake, one Org gets another's key, or one of the platform's |
| The controller gets the keys from a vault | It needs another product. A script can copy a key from a vault to the Secret |

## What follows

**Good**
- To add or replace a key, nobody needs a cluster admin.
- The controller needs no right on the Secrets that an Org's team makes.
- There's one rule to learn, and one place to look.

**Bad**
- **An Org's team can't enter its own key.** It must give the key to a Platform admin in a safe way, and that person sees it.
- **The controller's namespace holds more.** Whoever can read its Secrets has the keys of all Orgs too. No person may, except a cluster admin.
- **The names of all keys share one namespace.** So a name should start with the Org's.
- **A cluster admin still deletes old Secrets.** A Platform admin can't, because the answer to a deletion can hold the value.
- **An Org's keys stay when the Org is deleted.** A new Org of the same name could use them, so they must be deleted by hand.
- **On 1 Jan 2027, only Tools followed this rule,** besides providers and trace stores. A key in an EgressProfile was still in the Org's namespace ([#377](https://github.com/sachiachar/loopstrata/issues/377)). Keys for a Knowledge's sources and an Eval's users weren't built.
- **Run once on a real cluster, on 1 Jan 2027,** with one Org, one Tool and a real vendor. That another Org can't use the key was tested on an API server only.

## Links

- **Issue:** [#365](https://github.com/sachiachar/loopstrata/issues/365)
- **Pull request:** [#370](https://github.com/sachiachar/loopstrata/pull/370) built the earlier way, and [#372](https://github.com/sachiachar/loopstrata/pull/372) ran it on a cluster
- **Details:** [who puts a key where](../CONTROLLER.md#who-puts-a-key-where), [the key of a Tool](../CONTROLLER.md#the-key-of-a-tool), [where a Secret may be sent](../CONTROLLER.md#where-a-secret-may-be-sent), [a Platform admin's rights](../../policies/platform-admin.yaml)
