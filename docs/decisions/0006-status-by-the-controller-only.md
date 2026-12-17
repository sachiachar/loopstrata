# 0006. Only the controller writes status

| Status | Date |
|---|---|
| Accepted | 16 Dec 2026 |

## The problem

An Agent's status says which revision serves users. It also says which older revision may return without its Evals, the tests of an agent. So a person who can write status could put an untested version in front of users.

## The decision

**Status is a security boundary.** Only the controller can write the status of our kinds. An admission policy, a rule in the Kubernetes API server, refuses everyone else.

## What we refused

| Instead | Why not |
|---|---|
| Kubernetes' own rights (RBAC) alone | For status alone, not written down at the time. In general, RBAC can't set all the limits that the design needs |
| To keep these facts in another place than status | Not written down at the time. [0003](0003-no-database.md) says why there's no database |

## What follows

- One write to status moves users to another revision.
- **The policies must be installed before the controller.** If its service account has another name, the files must be changed first.
- **A cluster admin can change the policies.** Nothing here protects against that person.
- **To restore status from a backup, a cluster admin must remove the policies for that time.**
- The policy is tested on a real API server, with the controller's account played by a test. On 17 Dec 2026, there was no controller to run.

## Links

- **Issue:** none. [#35](https://github.com/sachiachar/loopstrata/issues/35) proposes two more fields in status, and not another writer.
- **Pull request:** [#22](https://github.com/sachiachar/loopstrata/pull/22)
- **Details:** [What the admission policies refuse](../CONTROLLER.md#what-the-admission-policies-refuse), [controller.yaml](../../policies/controller.yaml)
