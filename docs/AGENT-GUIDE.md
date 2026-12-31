<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Guide for agent developers

How to build an agent that runs on Loopstrata. It's a web server in a container image, in any language and with any framework.
If a coding agent helps you, let it start with [the skill add-agent](../.claude/skills/add-agent/SKILL.md).

**Status: design.** Nothing here runs yet. Names marked **(new)** are proposals, and can still change. Version 1 runs `service` agents only.

## What you do, and what you don't

| You | Loopstrata |
|---|---|
| Answer messages | Signs people in, and checks who may use your agent |
| Choose the prompt, the model and the tools | Checks every call to a model or a tool |
| Keep personal data out of logs and traces | Holds every key and token |
| Write the tests | Runs them before a new version gets traffic |

So your agent needs no sign-in page, no API key, no rate limits and no list of who may do what.

```mermaid
flowchart LR
    user(["user"]) --> proxy["agent-proxy<br/>checks the user"]
    subgraph sandbox["your agent's sandbox"]
        agent["your agent"]
    end
    proxy -- "message" --> agent
    agent -- "MODEL_URL, MCP_URL" --> broker["identity broker<br/>adds the user's token"]
    broker --> gw["gateways<br/>check each call"] --> out["models, tools"]
```

## The five rules

1. **Answer on your port:** `/healthz`, `/readyz` and `/message:send`.
2. **Call models and tools only at `MODEL_URL` and `MCP_URL`.** Nothing else is open, unless an [EgressProfile](API.md#egressprofile) adds it.
3. **Copy the header `Loopstrata-Request`** from the request to each call that you make for it, and add `Authorization: Bearer none`.
4. **Never print what people say,** or what a model or a tool answers. [Traces](#traces) leave it out too, except in the sandbox that the platform makes for an Eval with test users.
5. **Keep nothing about one user where another user's request can reach it.**

## A complete agent

This is a whole `service` agent. [A test](../tests/schema/test_agent_guide.py) runs it against a model that isn't real.

```python
import asyncio
import json
import logging
import os
import uuid

import httpx
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse

settings = json.loads(os.environ["AGENT_SETTINGS"])
log = logging.getLogger("agent")
app = FastAPI()


@app.get("/healthz")
@app.get("/readyz")
def ready():
    return {"ok": True}


@app.post("/message:send")
async def send(request: Request):
    message = (await request.json())["message"]
    question = " ".join(part["text"] for part in message["parts"] if "text" in part)
    try:
        # 4 minutes for everything, 5 s to connect: a call can hang without an error.
        # It asks for no stream, so it hears nothing until the whole answer is ready: the silence may last as long.
        async with asyncio.timeout(240), httpx.AsyncClient(timeout=httpx.Timeout(240, connect=5)) as client:
            answer = await client.post(
                os.environ["MODEL_URL"] + "/chat/completions",
                headers={"Loopstrata-Request": request.headers["Loopstrata-Request"], "Authorization": "Bearer none"},
                json={"model": settings["model"], "messages": [{"role": "user", "content": question}]},
            )
            answer.raise_for_status()
            text = answer.json()["choices"][0]["message"]["content"]
    except Exception as problem:
        log.error("model call failed: %s", type(problem).__name__)  # the kind of error, never its text
        slow = isinstance(problem, (TimeoutError, httpx.TimeoutException))
        return JSONResponse({"error": "ModelTooSlow" if slow else "ModelFailed"}, status_code=504 if slow else 502)
    return {"message": {"messageId": str(uuid.uuid4()), "role": "ROLE_AGENT", "parts": [{"text": text}]}}
```

The resource that runs it is in [API.md](API.md#agent). Its `needs` must name each model and tool that you call.

## The contract

### What you're given

| Variable | Holds |
|---|---|
| `AGENT_SETTINGS` | Your Agent's `settings`, as JSON |
| `MODEL_URL` | The address for models. Use the format in the Model's [`api`](API.md#model) |
| `MCP_URL` | The address for tools and knowledge, as one MCP server. It lists only what your agent is granted and the user's role allows. A tool's name there is `<tool>_<operation>` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Where to send traces |
| `OTEL_EXPORTER_OTLP_HEADERS` **(new)** | Headers for the traces, such as `Authorization=none`. The platform replaces each value outside your sandbox. OpenTelemetry's libraries send them by themselves |
| `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT` **(new)** | `NO_CONTENT`: leave out what was said. [Why](#traces) |
| `OTEL_SERVICE_NAME` **(new)** | Your Agent's name, for your traces |
| `LOOPSTRATA_REVISION` | Your version's hash |
| `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `NODE_EXTRA_CA_CERTS` **(new)** | A file with the certificate authorities to trust. Each `https` connection from the sandbox ends at the platform's own egress gateway, so your libraries must use this file. OpenSSL, Go, Python's `requests` and Node read these variables. Java doesn't. Python's `httpx` does, but not with `trust_env=False` |

### What every agent does

| | |
|---|---|
| `GET /healthz` | Answers 200 while the process works. Don't call a model or a tool here |
| `GET /readyz` | Answers 200 when your agent can take a message |
| The header `Loopstrata-Request` **(new)** | Copy it to each call to `MODEL_URL` and `MCP_URL`. It tells the [identity broker](IDENTITY-BROKER.md) for whom the call is. Don't read it, keep it or log it. It's of no use outside your sandbox. It can have 11.5 KiB, so your web server must accept that. By default, Gunicorn, Tomcat, Jetty and nginx [refuse it](../tests/cluster/README.md#long-headers) |
| The header `traceparent` **(new)** | The trace that your traces for this request belong to. OpenTelemetry's libraries for web servers continue it by themselves. It comes from the platform, never from the user |
| The header `Authorization: Bearer none` **(new)** | Send it with each of these calls, exactly so. The platform replaces it with proof of which sandbox calls. If your library wants an API key, give it the key `none`, and check that it sends this header |
| A refusal, such as 403 or 429 | Tell the user that you can't do it. Don't try again at once, and don't look for another way |
| A call that gives no answer | End it yourself: [set time limits](#time-limits) |
| `SIGTERM` | `service`: finish the requests that you have, then exit. Others: don't exit, since a process that has can't be suspended |

### Time limits

**A call can hang for ever, without an error.** On a test cluster the identity broker died suddenly, and [982 open calls just stayed silent](IDENTITY-BROKER.md#when-a-replica-ends). So set limits of your own on each call to a model, a tool or another host. Many HTTP libraries have none unless you set them.

| Limit | Set it to |
|---|---|
| To connect | 5 seconds |
| Silence: the time without a byte | 60 seconds for a model that streams. Without a stream, nothing comes until the whole answer is ready, so allow as long as that takes. For a slow tool, the longest time that its work takes |
| The whole request, with all its calls | 4 minutes. The platform ends it after 5 minutes, or sooner if it's set so. Stay a minute below that: you need time to answer. For a `task`, stay below `task.timeout` |

These numbers are proposals, and not measurements. Set all three. A limit on silence alone doesn't end a call that sends a byte now and then.

When a limit is reached:

| The call | Do |
|---|---|
| Only reads, or asks a model | Try once more at most, if there's time. The new call can reach another replica. A model call costs money again |
| Changes something, or you aren't sure | **Don't repeat it.** It may have worked. If a tool can show the present state, look there first |

**Tell the user what you know.** If a read or the model took too long, say so, and that they can ask again. If a change got no answer, say that you don't know if it was made, and where they can check. Don't say that it failed.

How you say it depends on the case, since the platform [passes on only one word](AGENT-PROXY.md#what-it-offers-to-clients) of an error:

| What happened | Answer with |
|---|---|
| Nothing was changed, and the user can ask again | An error with one word, such as `ModelTooSlow` in the example. The front end says what it means. [An Eval](API.md#eval) then tries again, and doesn't count it as a bad answer |
| A change got no answer, or you want to explain | A normal reply, with status 200 and a `message`. The text of an error never reaches the user |

### `service` and `session`: answering messages

Answer [A2A](https://a2a-protocol.org/latest/specification/) 1.0's `POST /message:send`, as in the example. Answer with a `message`, or with a `task` that has ended. Nobody can ask for a task later.

**The platform [checks your reply and writes it again](AGENT-PROXY.md#the-reply)** **(new)**. If it refuses the reply, the user gets `AgentFailed`. So:

- Send plain JSON, not compressed, with the type `application/json`. It can have 4 MiB, 40,000 values and 100 levels.
- Use only A2A 1.0's names, in its spelling. Other names are left out.
- Send a file's content as `raw`. A `service` agent can't send its address as `url`.
- Don't use names that start with `loopstrata.org/` in `metadata`. Only a `session` agent has one, below.
- Don't send [hidden characters](AGENT-PROXY.md#hidden-text). A model can write them, for example in the flags of England, Scotland and Wales.

**A message's `contextId` names the conversation (new).** Each message has one. [The platform gives each user ids of their own](AGENT-PROXY.md#the-conversations-id), so no two users share one.

- If you keep something for a conversation, keep it under this id. Don't take an id from `metadata`, or from what the user wrote.
- Don't refuse it, and don't make one of your own. In your reply you can leave it out: the user gets the right one.
- A `service` agent gets no `taskId` and no `referenceTaskIds`.

**In version 1, [users get no stream](AGENT-PROXY.md#streaming-and-time).** Finish within the longest request, 5 minutes at most.

**You don't serve an agent card.** `agent-proxy` does **(new)**, from your Agent's `card`. Only the platform knows your address and how people sign in, and a change of the card doesn't restart your agent.

A `session` agent has a sandbox for each conversation, so it can keep files and memory. It does one thing more. After a crash, a message can bring the turns that were lost, in its metadata as `loopstrata.org/history`. Add
them to the conversation, and name the last turn you know as `loopstrata.org/last-turn` **(new)** in your reply's metadata. [How it works](ARCHITECTURE.md#when-a-sandbox-crashes).

### `task`: doing one job

| | |
|---|---|
| `POST /run` **(new)** | Takes `{"goal": "...", "input": {...}}`. Answer 202 at once, then work |
| `GET /status` | Answers `{"state": "running"}`, `done` or `failed` **(new)**. For `failed`, add a `reason`: one word, such as `ModelFailed` |
| `GET /result` | Answers the files in the folder `task.result`, as a tar file **(new)** |

### Try it on your own computer

Your agent needs nothing of ours to run. Set `MODEL_URL` and `MCP_URL` to test servers, and send any value as `Loopstrata-Request`. [The example's test](../tests/schema/test_agent_guide.py) does this.

## Personal data

Assume that every message holds some. The design keeps it in few places, and your agent must not add another.

| Place | Put there | Never put there |
|---|---|---|
| **Logs:** everything that you print | The kind of error, counts, times, the trace's id | Messages, prompts, answers, a tool's arguments or results, names, email addresses, tokens |
| **Errors that you return** | One word, such as `ModelFailed` | The text of an exception. It can quote the data |
| **Traces** | Steps, names of tools and models, tokens used, times | What was said. [See below](#traces) |
| **Addresses and headers** | Ids that mean nothing elsewhere | Names, email addresses. Addresses are logged on the way |
| **The image, `settings` and the prompt** | What's the same for everybody | Keys, personal data, examples from real customers |
| **Files** | `session` and `task`: what the work needs | `service`: anything of one user. Its sandbox is shared |
| **Tests** | People and orders that you made up | A real customer's data |

- **Everything that you print is kept.** Substrate copies it, unchanged, to the cluster's logs. Nothing masks it there.
- **Check your libraries too.** Many HTTP and model libraries print whole requests at the level `DEBUG`. Keep it off.
- **Ask for less.** If the order's number is enough, don't ask a tool for the whole customer.
- **To remember something about a user, use a [Memory](API.md#memory).** People can see and delete what's in it.
- **[Masking](ARCHITECTURE.md#masking) at the gateway is a second net.** It finds patterns such as card numbers, but not names or street addresses.

### Traces

Send OpenTelemetry, with its [conventions for generative AI](https://github.com/open-telemetry/semantic-conventions-genai):

| Span | One for each |
|---|---|
| `invoke_agent <agent>`, with `gen_ai.conversation.id` | Turn or run. It's your first span, in the trace that `traceparent` names |
| `chat <model>` | Call to a model |
| `execute_tool <tool>` | Call to a tool. A knowledge search is one too |

If a step fails, set `error.type` to one word. For a call that a gateway didn't allow, the word is `refused`.

**Leave out what was said.** Those conventions leave it out unless it's asked for, with the variable `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT`. Check that your library follows it: some are older, or use a switch of their own.

An [Eval](API.md#eval) that grades conversations has to read them. So it tests a sandbox of its own, with that variable set to `SPAN_ONLY` **(new)**, and only test users talk to it. You change nothing for it.

### What an auditor needs

Risk and audit teams must be able to see what your agent did. **That isn't your agent's task.** The platform makes [an audit record](ARCHITECTURE.md#the-audit-record) outside your sandbox, if the Org asks for one. So don't keep one of your own, and don't write
what was said into a log or a trace "for the audit": there it's unprotected, and proves nothing.

Do this instead: pass on `Loopstrata-Request` with every call. It links the call to the right request in that record.

## Before you release

- [ ] I searched the logs of a test conversation for what the user wrote, and found nothing.
- [ ] I did the same in its traces.
- [ ] Two test users asked at the same time, and neither saw the other's data.
- [ ] A refused call gives the user a clear answer.
- [ ] If a model or a tool never answers, the request ends within 4 minutes, with [a word or a message](#time-limits). A change isn't made twice.
- [ ] `needs` names only the models and tools that the agent uses.
- [ ] A blocking Eval covers what the agent must do, and what it must refuse.

## What others see of your agent

[Seeing what an agent does](ARCHITECTURE.md#seeing-what-an-agent-does) says what the platform knows without your help, and what only your traces can tell.
