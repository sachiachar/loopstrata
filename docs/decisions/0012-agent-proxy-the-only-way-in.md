# 0012. agent-proxy is the only way in, without streaming in version 1

| Status | Date |
|---|---|
| Merged. The part on streaming is open for objections in [#36](https://github.com/sachiachar/loopstrata/issues/36) until at least 24 Dec 2026 | 17 Dec 2026 |

The details in [To decide](../AGENT-PROXY.md#to-decide) are open too, above all [#34](https://github.com/sachiachar/loopstrata/issues/34) and [#35](https://github.com/sachiachar/loopstrata/issues/35).

## The problem

Something must check who asks, before a message reaches an agent. It must also choose the sandbox, and stop what's held. `agent-proxy` was the only way in from the first design, but nothing said how it works.

## The decision

- **Every user's request goes through `agent-proxy`.** It checks the token, the role and the Holds, and sends the message once.
- **It seals the user's token for [the identity broker](0008-identity-broker-outside-the-sandbox.md).** It holds no agent's credential.
- **Version 1 doesn't stream answers to users.** They get the whole answer at once.

## What we refused

| Instead | Why not |
|---|---|
| Streaming to users in version 1 | The contract asks an agent only for whole answers. An agent has no field to say that it can do more |
| Let the proxy start sandboxes in version 1 | Only the controller starts them, so the proxy needs no rights at Substrate |
| Another way in, beside the proxy | Not written down at the time |

## What follows

- One part refuses, for all agents, what's held or not allowed.
- **Evals, the tests of an agent, must come in here too.** The design recommends a port for the controller only. [To decide](../AGENT-PROXY.md#to-decide) still lists it as a question.
- **The proxy's own code keeps Orgs apart there.** Substrate's router lets it reach every Org's sandboxes.
- **A request lasts 5 minutes at most,** with Substrate 1.0.1. The user may see nothing until the end.
- **If the proxy hasn't seen the newest Holds and policies for 30 seconds, it refuses each new request.** [Requests already sent go on](../AGENT-PROXY.md#its-view-of-the-cluster).
- On 17 Dec 2026, nothing of it was built. The design comes from reading the code of Substrate's router, and not from running it.

## Links

- **Issue:** [#36](https://github.com/sachiachar/loopstrata/issues/36). [#34](https://github.com/sachiachar/loopstrata/issues/34) and [#35](https://github.com/sachiachar/loopstrata/issues/35) propose how the proxy checks a token and finds a sandbox. They don't change this decision.
- **Pull request:** [#31](https://github.com/sachiachar/loopstrata/pull/31)
- **Details:** [AGENT-PROXY.md](../AGENT-PROXY.md)
