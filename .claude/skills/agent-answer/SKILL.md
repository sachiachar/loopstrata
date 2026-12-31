---
name: agent-answer
description: The simplest type of agent for Loopstrata, a service that answers each message with one call to a model, with no tools and no memory. Use when building or changing an agent that only answers questions, explains, rewrites, classifies or summarises text from the message itself.
---

# An agent that answers

One message comes in, one call goes to the model, and one answer goes back. The archetype is `service`. Do the steps of [add-agent](../add-agent/SKILL.md). This skill adds what's special for this type.

## When to choose it

- All that the answer needs is in the message, the prompt or the model.
- Each message stands alone. The agent forgets it at once.
- If it must look something up, act or remember, choose [agent-tools](../agent-tools/SKILL.md).

## How to build it

1. Copy [the complete agent](../../../docs/AGENT-GUIDE.md#a-complete-agent). It's this type.
2. **Choose the library by the Model's [`api`](../../../docs/API.md#model).** It says which format the address takes. A vendor's own library works if you can set its address and its headers.
3. Give the library the key `none`. Check in a test that it sends `Authorization: Bearer none`. Some send a key in another header, and need another setting.
4. Make a client for each message, or pass the header with each call. Never put one user's `Loopstrata-Request` in a client that all share.
5. Limit the length of the answer. If the model stops for another reason than its end, decide what the user gets.
6. Treat an empty answer as an error. A model can refuse, and then there's no text.
7. Send [the traces](../../../docs/AGENT-GUIDE.md#traces): one span for the message, and one inside it for the model.

In the Agent, `needs` names the one model, and no tools. More than one of `replicas` is safe, since the agent keeps nothing.

## Watch out for

- **Say in the prompt what the agent can't do.** Without tools it sees no orders and no accounts. It may invent them if the prompt doesn't say so.
- **A trace store shows an empty question and answer.** That's right. They stay out, except [in an Eval](../../../docs/AGENT-GUIDE.md#traces).
- **A switch of your own that puts the text in traces is only for made-up users.** Everyone who can open the trace store can read it. Leave it off by default.
- **Without `traceparent`, each trace stands alone.** Then nobody can link it to the request.
- The identity broker's own errors, such as a 429, come as an answer from the model's address. Give the user one word, and don't try again at once.

## Not built or checked

- Users get no stream in version 1, so a long answer comes at once, at the end.
- Tried with Python and one model service only. No agent of this type has had real users.
