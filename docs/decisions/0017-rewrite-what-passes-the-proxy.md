# 0017. `agent-proxy` rewrites each message and each reply, and refuses hidden text

| Status | Date |
|---|---|
| Accepted | 29 Dec 2026 |

## The problem

A user writes the message, and an Org's team writes the agent. Neither is trusted. Two programs can read one JSON text in two ways, for example if a name is there twice. A reply could also carry a name that is ours, `loopstrata.org/`, or characters that people can't see and a model can read.

`agent-proxy` already wrote each message again. It passed on a reply after a check of its size and its JSON only.

## The decision

- **`agent-proxy` never passes on the sender's bytes,** in either direction. It checks each value and writes the text again.
- **A2A 1.0's names pass, and others are left out.** A name that is ours in a `metadata`, a name twice, or a wrong form is refused.
- **The audit record will keep the rewritten text,** the same that the receiver gets.
- **Unicode's block Tags is refused** in the text of a message and of a reply, and in an Agent's `card`. No other hidden character is.
- **It checks the form, and never judges what a text says.**

## What we refused

| Instead | Why not |
|---|---|
| Check only the size of a reply | Our own names, hidden text and names that are there twice reach the user and the audit record |
| Let the app that shows the reply clean it | The audit record would still hold the agent's bytes |
| Leave it to a firewall for AI at the edge | For a reply, it comes after the audit record. An install may have no such product. It's still the place to judge what a text says |
| Refuse every character that nobody sees | Persian, Urdu, scripts of India and many emoji need some of them |

## What follows

**Good**
- The user, the agent and the audit record read the same text in the same way.
- An agent can't use the names in `metadata` that are the platform's.

**Bad**
- **An agent's reply must have A2A 1.0's form.** Before, any JSON passed. A new version of A2A needs a change here first.
- **A `service` agent can't give a file by its address.** It must send the content, and that fits only up to the limit of a reply.
- **The emoji of England, Scotland and Wales are refused,** since they use the block Tags.
- **Hidden text still passes** in `data`, `metadata`, and the names of files and artifacts.
- **Each reply is read once more.** One of 4 MiB took 3 to 40 ms on a laptop, and up to 19 MiB of memory.

**On 29 Dec 2026,** this was built and tested on one computer, and no agent on a cluster had answered through it. The audit record wasn't built. These points were still open:
- a `session` agent must send `loopstrata.org/last-turn` in its reply. The proxy doesn't serve such agents yet, and must take that name out when it does;
- [#146](https://github.com/sachiachar/loopstrata/issues/146), which binds a conversation's id to its user, was accepted and not built.

## Links

- **Issue:** [#145](https://github.com/sachiachar/loopstrata/issues/145)
- **Pull request:** [#324](https://github.com/sachiachar/loopstrata/pull/324)
- **Details:** [The message](../AGENT-PROXY.md#the-message), [the reply](../AGENT-PROXY.md#the-reply), [hidden text](../AGENT-PROXY.md#hidden-text)
