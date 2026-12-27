# 0002. Agents run in Substrate's sandboxes

| Status | Date |
|---|---|
| Accepted | 11 Dec 2026 |

## The problem

An agent must run apart from other agents, and reach only the hosts that it's allowed. A conversation's sandbox must also pause when it's idle, and wake again.

## The decision

- **Agents run in sandboxes of [Agent Substrate](https://github.com/agent-substrate/substrate),** with gVisor. The design is for version 1.0.1 exactly.
- **Substrate runs the sandboxes.** It isolates, suspends and resumes them, and limits where they connect.
- **Loopstrata decides** what runs, where requests go and who may act.

## What we refused

| Instead | Why not |
|---|---|
| Sandboxes that are small virtual machines (microVMs) | They need `/dev/kvm` on the nodes, which no Linode document promises |
| AX, Google's layer over Substrate | It's built for tasks, and not for agents that serve requests. Its API had no authentication yet |
| Another product for sandboxes | Not written down at the time. [Agent Sandbox](https://agent-sandbox.sigs.k8s.io/docs/getting_started/overview/) was read two days later. We didn't find limits by hostname, or credentials added outside the sandbox |

## What follows

- A credential can be added outside the sandbox, so the agent never holds it.
- **It needs a recent Kubernetes and a recent Linux kernel** ([the versions](../COMPATIBILITY.md#required)). On 11 Dec 2026, LKE Enterprise was too old for it.
- **The design works around [limits of 1.0.1](../COMPATIBILITY.md#what-substrate-does-that-the-design-works-around).** For example, a credential is added for a whole host, and not for a path.
- **Each new version of Substrate must be compared with the design.** 1.1 changes the rules for egress.
- Substrate was read in its docs and code, and not run, when we decided.

## Links

- **Issue:** none
- **Commit:** [the first design](https://github.com/sachiachar/loopstrata/commit/4286909). There was no pull request in this repository yet.
- **Details:** [ARCHITECTURE.md](../ARCHITECTURE.md#how-each-archetype-maps-to-substrate), [COMPATIBILITY.md](../COMPATIBILITY.md#required), [the driver's skill](../../.claude/skills/driver-substrate/SKILL.md)
