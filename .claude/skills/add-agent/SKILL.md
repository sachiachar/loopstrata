---
name: add-agent
description: How to build an agent that runs on Loopstrata, from the choice of its type to a trial on a cluster, and how to add a skill for a new type of agent. Use when asked to create, design or port an agent for Loopstrata, to choose between service, session and task, or to write the Agent, Tool and AccessPolicy resources for one.
---

# Add an agent

An agent is a web server in a container image. Any language and any framework will do. [The guide for agent developers](../../../docs/AGENT-GUIDE.md) has the contract.
Read it first. This skill has the order of the work, and what went wrong before.

**An agent's code doesn't belong in this repository.** It goes in its team's own. Here are only the contract, [the examples](../../../examples/) and these skills.

## 1. Choose the type

Ask what the agent must do. Take the first row that fits.

| The agent | Type | Archetype | State |
|---|---|---|---|
| Answers a question with one call to a model | [agent-answer](../agent-answer/SKILL.md) | `service` | Ran on a test cluster, with made-up users |
| Looks things up or acts with tools, and can remember a conversation for a while | [agent-tools](../agent-tools/SKILL.md) | `service` | Starts on a test cluster. No question with a tool call has been answered there yet |
| Keeps files or a long memory for each conversation | None yet | `session` | **Not built.** The controller refuses it |
| Does one job and leaves a result, such as a harness | None yet | `task` | **Not built.** The controller refuses it |
| Works on a schedule, with nobody asking | None yet | `task` with a `schedule` | **Not built** |

- [API.md](../../../docs/API.md#agent) compares the archetypes. [COMPATIBILITY.md](../../../docs/COMPATIBILITY.md#archetypes-and-runtime-images) says which version brings each.
- **If the type isn't built, tell the user.** Don't imitate it with a `service`. All users share the sandbox of a `service`, so files of one user could reach another.
- **Choose the simplest type.** Add tools only when an answer needs them.

## 2. Write the code

Start from [the complete agent](../../../docs/AGENT-GUIDE.md#a-complete-agent). Then follow the skill of the type. These points are the same for all:

| Do | Because |
|---|---|
| Copy `Loopstrata-Request`, and send `Authorization: Bearer none`, with each call | Without them, the identity broker refuses the call |
| Let the HTTP client read `SSL_CERT_FILE` | In a sandbox, each `https` address shows a certificate of the platform. See [what goes wrong](#what-goes-wrong) |
| Set all three [time limits](../../../docs/AGENT-GUIDE.md#time-limits) | A call can hang for ever, without an error |
| Switch off the retries of the model's library, or count them in the time limit | A library can repeat a call by itself, and each call costs money |
| Return one word as an error, and log only the kind of the error | An error's text can quote what a user said |
| Set the log level of each library | Some print whole requests, or a tool's answer |
| Take the model's name and the prompt from `AGENT_SETTINGS` | A new prompt then needs no new image |

**Keep the code small.** Its team must be able to read all of it. Put traces in a file of their own.

## 3. Test it

Run the agent against stand-ins for the model and the tools. [The test of the guide's agent](../../../tests/schema/test_agent_guide.py) shows how. Test at least:

- an answer, and each header that the calls must have;
- a message without text;
- a model that fails, and one that never answers;
- two users at the same time;
- logs, output and traces: search them for the question and the answer, and find nothing.

**Let one test use TLS.** Give the stand-in a certificate whose authority is only in the file that `SSL_CERT_FILE` names. A test over plain `http` can't show the most common mistake.

## 4. Build the image

- Name each base image by its digest, and lock the libraries with their hashes.
- Use a user that isn't root. Leave out the shell and the build tools.
- Run the tests in the build, or before it. Then start the finished image once, and call `/readyz`.
- In the Agent, name the image by its digest. A tag is refused.
- Put no key in the image, in `settings` or in the prompt.

## 5. Write the resources

[The examples](../../../examples/acme/) have each kind. An agent needs:

| Resource | Says | Who decides |
|---|---|---|
| Model, Tool | What can be used. Often it's there already | The Platform admin for a Model, the API's owner for a Tool |
| Agent | The image, the settings, and `needs`: only what the code calls | The agent's team |
| AccessPolicy | Which roles may use the agent, and what the agent may use | The Org's security owner |

- **Apply the Agent and the Tool first, and the grant after.** A grant is for the one that exists then. One that's made later gets nothing ([why](../../../docs/API.md#how-a-call-is-checked)).
- **`needs` grants nothing.** The agent waits until the AccessPolicy allows each entry.
- Check the resources before you apply them. [The assistant](../../../src/assistant/README.md) does it, and it saves nothing.

## 6. Try it

1. Wait until the Agent is `Ready`. Its conditions say what's missing.
2. Ask a real question as a test user. `Ready` doesn't prove that a call to the model works.
3. Ask as a user without the role. The answer must be a refusal.
4. Do [the list before a release](../../../docs/AGENT-GUIDE.md#before-you-release).
5. Tell the user what you tried, and what you didn't.

## What goes wrong

| You see | Look at |
|---|---|
| Each question fails at once with `ConnectError`, and the broker has no line about it | The HTTP client doesn't trust the platform's certificate. In Python, `httpx` and `httpx2` ignore `SSL_CERT_FILE` with `trust_env=False`. Java never reads it |
| The Agent waits for a grant that's in the AccessPolicy | The Agent or the Tool is newer than the grant. The policy needs a new version |
| The agent never becomes `Ready`, and its image is right | It must listen on `port` on all addresses, not only on `127.0.0.1` |
| The web server refuses a message | The header `Loopstrata-Request` can have 11.5 KiB. Some servers [refuse that by default](../../../docs/AGENT-GUIDE.md#what-every-agent-does) |
| The user gets `AgentFailed`, and the agent answered | The platform [refused the reply](../../../docs/AGENT-PROXY.md#the-reply), for example for hidden characters |

## Add a skill for a new type

Write one when an agent of that type has been built, not before.

1. Make `.claude/skills/agent-<type>/SKILL.md`. Use [agent-answer](../agent-answer/SKILL.md) as the pattern, with the same four headings.
2. Write what the code can't say: when to choose the type, what to decide, and what went wrong. Link to the contract, and don't copy it.
3. Add its row in [step 1](#1-choose-the-type), with an honest state. "Ran" means that it answered on a cluster.
4. Move what's true for all types into this file.
5. Run `uv run pytest tests/drivers/test_skills.py`. It checks the header and each link.

When you learn something from an agent, put it in its skill in the same change.
