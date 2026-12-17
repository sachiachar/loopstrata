# 0001. An API of Kubernetes kinds, from one schema

| Status | Date |
|---|---|
| Accepted | 11 Dec 2026 |

## The problem

The first design had one file for each agent, `agent.yaml`, and a command that deployed it, `agentctl`. But an agent isn't alone. The identity provider, the knowledge base and the gateways must also learn about each new agent.
Substrate doesn't know what an agent, a customer or a knowledge base is.

## The decision

- **Loopstrata has Kubernetes kinds of its own,** such as Org, Agent and AccessPolicy. They live in git, and Argo CD applies them.
- **One controller reconciles them.** It sets up the other products to match.
- **[model.py](../../src/schema/model.py) is the only source of the schema.** The files that add our kinds to Kubernetes (CRDs) and the field reference are generated from it.

## What we refused

| Instead | Why not |
|---|---|
| `agent.yaml` and `agentctl` | Not written down as a comparison. The problem above is from the README of the same day |
| The kinds of kagent, a similar project | Its work on Substrate was a month old. Its open issues touched sign-in, waking an agent and traces. It ties no knowledge base or customer's identity to agents |
| Another source for the schema than Python | Not written down at the time |

## What follows

- The API server checks each resource. The rules are in CEL, a small language that it runs itself. So they need no service of ours beside it (a webhook).
- Argo CD shows each resource's conditions.
- **We build parts that kagent has already.** The roadmap says to compare again later.
- **The API server refuses some schemas that our own checks accept.** So the tests also need a real API server.
- **Not everything fits in a resource.** Sessions, runs and users [live elsewhere](../API.md#what-isnt-a-resource).
- A breaking change needs a new version of the API, and a conversion webhook.

## Links

- **Issue:** none. [#35](https://github.com/sachiachar/loopstrata/issues/35), [#42](https://github.com/sachiachar/loopstrata/issues/42) and [#43](https://github.com/sachiachar/loopstrata/issues/43) propose changes to fields, and not to this decision.
- **Commits:** [the kinds](https://github.com/sachiachar/loopstrata/commit/c198075), [the one source](https://github.com/sachiachar/loopstrata/commit/0d20066). There was no pull request in this repository yet.
- **Details:** [API.md](../API.md), [DATA-MODEL.md](../DATA-MODEL.md), [the comparison with kagent](../LANDSCAPE.md#what-to-do-with-this)
