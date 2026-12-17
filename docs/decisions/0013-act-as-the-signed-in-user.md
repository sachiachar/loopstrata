# 0013. An agent acts as the signed-in user, and the gateways check each call

| Status | Date |
|---|---|
| Accepted | 11 Dec 2026 |

## The problem

An agent calls models and tools for a user. Something must decide whose rights count for such a call. Substrate runs sandboxes, and doesn't know what an agent or its user is.

## The decision

- **An agent acts only as the signed-in user.** If nobody asked, as in a run on a schedule, it acts as itself.
- **An agent holds no model key and no API key.** It signs in with identity tokens.
- **It reaches models and tools only through the gateways.** They check each call.
- **The rights aren't in the agent's own file.** The security owner writes them in the AccessPolicy. An Agent only says what it needs.

## What we refused

| Instead | Why not |
|---|---|
| Pass the user's token on unchanged, as kagent can | Not written down at the time. The [comparison with kagent](../LANDSCAPE.md#kagent-compared-with-loopstratas-design) only names it as a difference |
| Give each agent a key | Not written down at the time. [#36](https://github.com/sachiachar/loopstrata/issues/36) says later that the agent would hold a secret, and no call would show the user |
| Let the agent check the rights itself | Not written down at the time |

## What follows

- **A call for a user needs three yeses.** The user's role may use the operation, and the agent is granted it. For data, the business API must also agree that it's the user's.
- **Some backends take only an API key.** The gateway adds it, and the backend sees the same key for everyone. [Such a Tool](../API.md#tool) must act as the agent.
- **A knowledge base's search acts as the agent too.** Everyone who is granted it sees the same documents.
- **Without a gateway, nothing that uses it works.**
- This decision doesn't say where the user's token is. At first it was inside the sandbox. [0008](0008-identity-broker-outside-the-sandbox.md) moved it out.
- On 17 Dec 2026, none of this was built.

## Links

- **Issue:** none
- **Commits:** [the first design](https://github.com/sachiachar/loopstrata/commit/4286909), [the AccessPolicy](https://github.com/sachiachar/loopstrata/commit/c198075). There was no pull request in this repository yet.
- **Details:** [Who acts, and as whom](../API.md#who-acts-and-as-whom), [How a call is checked](../API.md#how-a-call-is-checked)
