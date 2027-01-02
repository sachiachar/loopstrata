# 0019. The driver proves that agents can only send traces

| Status | Date |
|---|---|
| Replaced by [0023](0023-one-address-for-a-trace-store.md) | 31 Dec 2026 |

## The problem

An Org's agents send traces to a store with a key. The key is added outside the sandbox, so no agent sees it. But it's added to [each request to that store's host](../CONTROLLER.md#secrets). If the key can read, an agent that somebody tricks can read the traces of all the Org's users.

So [#37](https://github.com/sachiachar/loopstrata/issues/37) let a key that can read be used only behind a service of ours, which nobody built. The controller refused such a key.

Langfuse can make a key at its start, but that key can always read. A key that can't read was made by hand, for each new Org.

## The decision

- **A key that can read is allowed only if the address that agents use accepts new traces and nothing else.** Any gateway can do that. It needn't be ours.
- **The driver proves it, and trusts no setting.** An empty trace must be accepted. Each other call that the driver tries must be refused. If it can't tell, the answer is no.
- **It proves it again each minute.** If a call gets through, the controller takes the key from the Org.
- **The driver asks the store itself at a second address,** which agents can't reach. There it checks whose project the key opens.
- **A key that can't read needs no gateway,** as before.

## What we refused

| Instead | Why not |
|---|---|
| A service of ours in front of the store, as in #37 | A gateway can do that work |
| Let an admin say that the address is closed | One wrong answer would open all traces |
| Make a key that can't read, with the call that Langfuse's own page uses | Langfuse doesn't document that call, so an update can break it. It also needs an admin who signs in with a password |
| Write the key into Langfuse's database | Langfuse doesn't support that, and an update can break it |
| Buy Langfuse's licence, whose API makes keys with a chosen role | It costs money. It stays possible later |
| Make each key by hand | It works, and is still possible. But each new Org waits for a person |

## What follows

**Good**
- [A script](../../src/controller/drivers/traces/langfuse/new-key.sh) makes the key, and nobody sees it.
- Behind such an address, an agent can do less than with Langfuse's key that can't read. That key can also read prompts and add scores.
- A gateway that somebody opens by mistake is found.

**Bad**
- **The proof is a sample.** The driver can't try every call. A gateway that lists what to refuse can pass and still have a hole.
- **For about a minute, agents could read,** if somebody opens the gateway. In the test on 30 Dec 2026, the key was gone after 59 seconds.
- **The list of calls must follow the product.** A new version of Langfuse can have a new way to read.
- **A refusal can come from the store and not from the gateway.** On 30 Dec 2026, a run with a real Langfuse found one such case, at its MCP address. The driver now knows it.
- **Each Langfuse with such a key needs a gateway** and an address that agents can't reach. The controller can't check that agents can't reach it.

**On 31 Dec 2026,** only the driver for Langfuse could prove this. It had run with agentgateway in front, by itself, and not with a Gateway and an HTTPRoute.

## Links

- **Issues:** [#344](https://github.com/sachiachar/loopstrata/issues/344), and before it [#37](https://github.com/sachiachar/loopstrata/issues/37)
- **Pull request:** [#347](https://github.com/sachiachar/loopstrata/pull/347)
- **Details:** [the key for traces](../CONTROLLER.md#the-key-for-traces), [the run on LKE](../../tests/langfuse/README.md#results), [how to set up Langfuse](../../.claude/skills/driver-langfuse/SKILL.md#set-it-up-for-an-org)
