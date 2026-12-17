# 0003. No database for the controller's own state

| Status | Date |
|---|---|
| Accepted | 11 Dec 2026 |

## The problem

The controller must remember things after a restart. It must know which revision of an agent may serve, and what each gateway allows now.

## The decision

- **Git holds what's wanted.** The resources' status and Substrate hold what's true.
- **A few ConfigMaps hold the rest** (added on 16 Dec 2026). A ConfigMap is a Kubernetes object for plain data. They have the AccessPolicy last accepted, and what's live at each gateway.
- **Loops and approvals are the exception** ([added on 13 Dec 2026](https://github.com/sachiachar/loopstrata/commit/0183dc7)). Their runs are many and can wait for days, so they get a database in version 4.

## What we refused

| Instead | Why not |
|---|---|
| A database | Not written down as a comparison. The first README says only that git and Substrate hold the state already |
| Status alone, without the ConfigMaps | Status has only a hash of the policy. If a new policy can't be enforced, the controller still needs the old one in full |

## What follows

- **Status must be in the backup.** Without it, an agent doesn't answer until its Evals, the tests of an agent, pass again.
- **Whoever can write status decides what serves.** So [0006](0006-status-by-the-controller-only.md) limits that to the controller.
- **A ConfigMap holds 1 MiB at most.** So an AccessPolicy of more than 400 KiB is refused.
- On 17 Dec 2026, none of this was built, and a restore wasn't tested.

## Links

- **Issue:** none
- **Commit:** [the first design](https://github.com/sachiachar/loopstrata/commit/4286909)
- **Pull request:** [#23](https://github.com/sachiachar/loopstrata/pull/23), for the ConfigMaps
- **Details:** [What the controller stores](../CONTROLLER.md#what-it-stores), [Backup and restore](../CONTROLLER.md#backup-and-restore)
