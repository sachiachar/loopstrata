# 0023. The driver checks a trace store at the one address that agents use

| Status | Date |
|---|---|
| Accepted | 2 Jan 2027 |

It replaces [0019](0019-prove-that-agents-only-send-traces.md), and keeps most of it.

## The problem

An Org's agents send traces with a key that is added outside the sandbox. If the key can read, an agent that somebody tricks can read the traces of all the Org's users. So 0019 allowed such a key only if the address that agents use accepts new traces and nothing else.

The driver must also know whose project the key opens. That address refused this question. So each Org had a second address of the same store, `checkUrl`, only for the controller. Three things were wrong with it:

- Whoever read the Org had to learn why it has two addresses.
- Agents had to be kept away from the second one, and the controller couldn't check that.
- Nothing showed that both addresses led to the same store.

## The decision

- **A store has one address,** for the agents and for the driver's checks. `checkUrl` goes.
- **A key that can read is allowed only if that address lets two calls through, and refuses all else:** new traces, and whose project the key opens.
- **The driver proves it, and trusts no setting.** An empty trace must be accepted. Each other call that it tries must be refused. If it can't tell, the answer is no.
- **It proves it again each minute.** If a call gets through, the controller takes the key from the Org.
- **A key that can't read needs no gateway.**

## What we refused

| Instead | Why not |
|---|---|
| Keep `checkUrl` | The three points above. No release had it yet, so it was easy to remove |
| Put the second address in the key's Secret | It stays, and is harder to find |
| Work out the second address from the Org's name | Each platform would have to name its services in the same way |
| Make each key by hand, with a role that can't read | It works, and is still possible. But each new Org waits for a person |

What 0019 refused stays refused, for the same reasons.

## What follows

**Good**
- An Org names one address, and the Secret names one host.
- The project that the driver checks is the one that gets the traces.
- The controller needs no way to the store's own address.

**Bad**
- **An agent can read the details of its own Org's project:** ids, names, how long traces are kept, and `metadata`, which an admin can fill with any text.
- **The proof is a sample,** as before. The driver can't try every call.
- **The driver no longer tries the name of the store's own address at the gateway.** It doesn't know that name. It tries a made-up name instead. So a gateway that leads only one other name to the store isn't found.
- **For about a minute, agents could read,** if somebody opens the gateway.
- **The list of calls must follow the product,** as before.

**On 2 Jan 2027,** this had run with stand-ins only. The project call was tried once at a real Langfuse 4.107.0, with a script's key. It gave only the details above.

## Links

- **Issues:** [#398](https://github.com/sachiachar/loopstrata/issues/398), and before it [#344](https://github.com/sachiachar/loopstrata/issues/344)
- **Pull request:** [#420](https://github.com/sachiachar/loopstrata/pull/420)
- **Details:** [the key for traces](../CONTROLLER.md#the-key-for-traces), [how to set up Langfuse](../../.claude/skills/driver-langfuse/SKILL.md#set-it-up-for-an-org), [the runs with a real Langfuse](../../tests/langfuse/README.md#results)
