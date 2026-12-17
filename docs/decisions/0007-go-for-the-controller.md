# 0007. The controller is written in Go

| Status | Date |
|---|---|
| Accepted | 16 Dec 2026 |

## The problem

The first plan was a controller in Python, with the library kopf. The reason was to reuse a demo's Python code. Then the design asked for two replicas, and for loops that compare what's wanted with what's there. There was no code of the controller yet.

## The decision

**The controller is in Go, with [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime).** The schema, its checks for CI and the console stay in Python.

## What we refused

| Instead | Why not |
|---|---|
| Python with kopf | It's made for handlers of events, and not for loops that look again. Its docs say to run one replica, since two on the same objects collide |

Two rows of [the comparison](../CONTROLLER.md#why-go) decided it: the loops and the two replicas. Substrate's client is a Go package too. That helps, but any language can call its API.

## What follows

- A queue for each kind, retries and the election of a leader come with the library.
- **The checks must exist in two languages.** [0011](0011-shared-cases-for-two-languages.md) says how they stay the same.
- **Whoever changes a check needs both languages.**
- **controller-runtime keeps a copy of all Secrets by default.** The controller must turn that off.
- Both libraries were read in their docs, and not run, when we decided. On 17 Dec 2026, only the controller's checks were built.

## Links

- **Issue:** none
- **Pull request:** [#23](https://github.com/sachiachar/loopstrata/pull/23)
- **Details:** [Why Go](../CONTROLLER.md#why-go), [src/controller/](../../src/controller/README.md)
