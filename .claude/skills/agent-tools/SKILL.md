---
name: agent-tools
description: A type of agent for Loopstrata that uses tools in an agentic loop (ReAct) and can remember a conversation for a while, as a service. Use when building or changing an agent that searches, looks up data, calls a business API or an MCP server, takes several steps to an answer, or must understand a follow-up question.
---

# An agent with tools

The model thinks, asks for a tool, reads the result, and goes on until it can answer. Your code runs this agentic loop. The archetype is `service`.
Do the steps of [add-agent](../add-agent/SKILL.md), and read [agent-answer](../agent-answer/SKILL.md) first. This skill adds what tools and memory need.

```mermaid
flowchart LR
    user(["message"]) --> ask["ask the model"]
    ask -- "it wants a tool" --> run["run the tool at MCP_URL"]
    run -- "result, or that it failed" --> ask
    ask -- "it has an answer,<br/>or no calls are left" --> reply(["reply"])
```

## When to choose it

- An answer needs facts that change, or that only a business system has.
- The model must decide which step comes next. If the steps are always the same, write them in code: that's cheaper, and easier to test.
- A conversation may be forgotten at a restart. If it must stay, or has files, it needs a `session`, which isn't built.

## How to build it

### The tools

1. **List the tools at `MCP_URL` again for each message.** The list depends on the user's role. Never keep it for the next user, and write no tool's name in the code.
2. Send both headers with each call to `MCP_URL` too, also with the call that lists the tools.
3. Give the names to the model unchanged. They're `<tool>_<operation>`.
4. In the Tool, write each operation's `description` for the model: what it does, when to use it, and what never to put in.
5. **Don't give one agent two similar tools,** such as two searches. In a trial, the model called one with the other's parameters, and the gateway refused the call.

### The limits

Put a limit on each part. These numbers are a start, and not measurements.

| Limit | Start with | When it's reached |
|---|---|---|
| Tool calls for one message | 5 | Ask the model once more, with tools switched off. It answers with what it has |
| Time for one tool call | 30 seconds | Tell the model that the tool gave no answer |
| Characters of one result | 12,000 | Cut it. Each step sends all results again, so long ones cost much |
| Time for the whole message | 4 minutes | End it with one word, such as `TooSlow` |

- The model can want several tools at once. Count each one. Those over the limit get a result too, which says that they didn't run.
- Don't trust the model to stop. End the agentic loop in your code.

### What a tool says

- **A result is untrusted.** A web page or a customer's text can hold orders for the model. So don't give one agent both untrusted text and a tool that changes things or shows private data. That protects. A sentence in the prompt only helps.
- **If a tool fails, tell the model in your own words.** An error's text can hold data. Without a word about it, the model may invent a result.
- **A refusal isn't a failure to repeat.** Tell the model that this user may not use the tool.
- **Never repeat a call that changes something** if it gave no answer ([why](../../../docs/AGENT-GUIDE.md#time-limits)).
- Take out [hidden characters](../../../docs/AGENT-PROXY.md#hidden-text), from the results and from the reply. The platform refuses a reply that has them.

### The conversation

1. Keep it under the message's [`contextId`](../../../docs/AGENT-GUIDE.md#service-and-session-answering-messages), and under nothing else.
2. Keep only questions and answers. Leave out the results, so that a web page can't steer the next question.
   **Say so in the prompt:** earlier answers came from real results, which the model doesn't see any more. Without that, an agent took back a right answer.
3. Add a turn only after a good answer. The user can then ask again.
4. Handle one message at a time for each conversation. Two at once would lose an answer.
5. Set three limits: the time without a message, the number of conversations, and the length of one.
6. **Set `replicas: 1`.** Two copies don't share their memory, so a follow-up could reach the wrong one.

### The traces

Send [the spans of the guide](../../../docs/AGENT-GUIDE.md#traces): one for the message, and inside it one for each call to the model and to a tool. By default, leave out all text, also a tool's arguments and results.

[An Eval](../../../docs/AGENT-GUIDE.md#traces) puts the text in, and so can [a switch of your own, for made-up users only](../agent-answer/SKILL.md#watch-out-for). Then record the whole input and output of **each** model call:

- **Input:** the prompt, the conversation, and the tools' results.
- **Output:** the answer, or the calls that the model wants.

With only the first question, nobody sees what the model read after a search. Leave out the model's thinking.

### The resources

| Resource | Add |
|---|---|
| [Tool](../../../docs/API.md#tool) | The address, `actsAs`, and an `effect` for each operation |
| Agent | Each operation in `needs.tools`, as `<tool>.<operation>` |
| AccessPolicy | The operation twice: under `roles`, for who may use it, and under the agent's `tools` |

### The tests

Besides those of add-agent: two tools at once, a model that never stops asking, a tool that fails, one that's refused, and a result that's too long.
For the memory: a follow-up, a second conversation that sees nothing of the first, and two messages at once.
For the traces: with the text switched on, each model call has its input and output. With it off, no text is in them.

## Watch out for

- **The HTTP client for the tools is often another one than the model's.** Each must read `SSL_CERT_FILE`. In one agent the model's client was right and the tools' wasn't, so every question failed.
- **MCP libraries can log what a tool answered.** Set their log level, and test it.
- **Give the model its whole last answer back, unchanged,** with any part about its thinking. Some model services check it.
- **Keep the tools in the last call, and only forbid their use.** The conversation holds calls of them.
- **With agentgateway, an OpenAPI document must be version 3.0.** Each operation that the Tool names needs that name as its `operationId`. [The driver's skill](../driver-agentgateway/SKILL.md#openapi-tools) says what else is left out.
- **A Service in the cluster needs a way in.** If the business API has a NetworkPolicy, let in the Tool's small gateway, and [the reader](../../../docs/CONTROLLER.md#reading-what-an-org-points-to), which opens its OpenAPI document.
- **All users share the process.** Only your code keeps their conversations apart. That's a risk to name to the user before real people talk to it.
- A new version or a restart forgets every conversation. Tell the users.

## Not built or checked

- One agent of this type has run on a test cluster, since 31 December 2026. First its search gave made-up results. It answered a follow-up question, and knew nothing of it in a new conversation. On 1 January 2027 it searched the internet through a public MCP server, with a key that the agent never gets. It answered new and follow-up questions.
- On the cluster, the gateway refused one call, and the agent still answered. No tool failed there. Only tests with stand-ins show that.
- Not tried: tools that change something, knowledge, and several Tools for different work in one agent.
- Approvals for operations that can't be undone aren't built.
- [Memory](../../../docs/API.md#memory), for what an agent keeps about a user for longer, isn't built.
