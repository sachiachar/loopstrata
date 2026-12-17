# 0008. The identity broker is outside the sandbox

| Status | Date |
|---|---|
| Merged, and open for objections in [#36](https://github.com/sachiachar/loopstrata/issues/36) until at least 24 Dec 2026 | 16 Dec 2026 |

## The problem

When an agent calls a model or a tool, the call must carry a token for the right user. Until then, the design had the *identity shim*: a small proxy inside each sandbox that held the user's token. So the token was where the agent is.

## The decision

- **A service outside every sandbox adds the token:** the identity broker. No token enters a sandbox.
- **The agent gets only a sealed id for each request.** It sends the id with each call. Only the broker can open it.
- **The broker decides no rights.** The gateways check each call.
- **There's no version inside the sandbox, not even as a fallback.** The maintainer decided this on 16 Dec 2026. If a test of the broker fails, the other ways in [Test first](../IDENTITY-BROKER.md#test-first) keep it outside too.

## What we refused

| Instead | Why not |
|---|---|
| A helper in the sandbox | The tokens would be where the agent is |
| Make the broker a part of `agent-proxy`, which receives users' requests | The proxy faces people. Whoever breaks into it would also get each agent's credential |
| Give each agent a key | The agent would hold a secret, and no call would show the user |

## What follows

- A sealed id is of no use from another sandbox, or after it has expired.
- An agent's image needs nothing of ours.
- **The broker is as sensitive as a key store.** Whoever breaks into it can act as every agent.
- **All agents share it.** If no replica answers, every agent's calls fail.
- **If an agent mixes up two requests, one user's call is made as the other.** The broker can't see that.
- On 17 Dec 2026, the broker wasn't built. By then, [a test program](../../tests/broker/README.md) had passed three of [the four tests](../IDENTITY-BROKER.md#test-first) on a real cluster. The one on encryption hadn't run.

## Links

- **Issue:** [#36](https://github.com/sachiachar/loopstrata/issues/36)
- **Pull requests:** [#23](https://github.com/sachiachar/loopstrata/pull/23), [#26](https://github.com/sachiachar/loopstrata/pull/26) for the test program
- **Builds on:** [0013](0013-act-as-the-signed-in-user.md), which says as whom an agent acts
- **Details:** [IDENTITY-BROKER.md](../IDENTITY-BROKER.md)
