"""The agent in docs/AGENT-GUIDE.md: it must run as it's written there, keep the contract, and print nothing that people said."""
import asyncio
import json
import logging
import os
import re

import httpx
import pytest
from fastapi.testclient import TestClient

GUIDE = os.path.join(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))), "docs", "AGENT-GUIDE.md")
QUESTION = "I'm Ada Example, where is order 1234?"
MESSAGE = {"message": {"messageId": "1", "role": "ROLE_USER", "parts": [{"text": QUESTION}]}}


@pytest.fixture
def agent(monkeypatch):
    """The guide's agent, with a model that answers as `agent.model` says; `agent.calls` has what it was sent."""
    with open(GUIDE, encoding="utf-8") as f:
        code, = re.findall(r"```python\n(.*?)```", f.read(), re.S)
    monkeypatch.setenv("AGENT_SETTINGS", json.dumps({"model": "a-model"}))
    monkeypatch.setenv("MODEL_URL", "https://broker.example.net/model")
    assert code.count("asyncio.timeout(240)") == 1              # less than the longest request, which is 5 minutes
    names = {}
    exec(compile(code.replace("asyncio.timeout(240)", "asyncio.timeout(0.2)"), GUIDE, "exec"), names)
    client = TestClient(names["app"])
    client.calls = []
    client.model = lambda request: httpx.Response(200, json={"choices": [{"message": {"content": "It's on its way."}}]})

    def answer(request):
        client.calls.append(request)
        return client.model(request)

    real = httpx.AsyncClient

    def make(**kw):
        client.limits = kw["timeout"]
        return real(transport=httpx.MockTransport(answer), **kw)

    monkeypatch.setattr(httpx, "AsyncClient", make)
    return client


def test_it_answers_with_the_models_answer(agent):
    assert agent.get("/healthz").status_code == agent.get("/readyz").status_code == 200
    reply = agent.post("/message:send", json=MESSAGE, headers={"Loopstrata-Request": "r-1"})
    assert reply.status_code == 200
    assert reply.json()["message"]["role"] == "ROLE_AGENT"
    assert reply.json()["message"]["parts"] == [{"text": "It's on its way."}]


def test_each_call_says_which_request_its_for_and_never_whose_token(agent):
    for request_id in ("r-1", "r-2"):
        agent.post("/message:send", json=MESSAGE, headers={"Loopstrata-Request": request_id, "Authorization": "Bearer a-token"})
    assert [c.headers["Loopstrata-Request"] for c in agent.calls] == ["r-1", "r-2"]
    assert all(str(c.url) == "https://broker.example.net/model/chat/completions" for c in agent.calls)
    assert all(c.headers["Authorization"] == "Bearer none" for c in agent.calls)


@pytest.mark.parametrize("model", [
    lambda request: httpx.Response(403, text=f"refused: {QUESTION}"),
    lambda request: httpx.Response(200, text=f"not JSON: {QUESTION}"),
    lambda request: (_ for _ in ()).throw(httpx.ConnectError(f"no answer to: {QUESTION}")),
], ids=["refused", "nonsense", "unreachable"])
def test_a_failure_tells_nobody_what_was_said(agent, model, caplog, capfd):
    caplog.set_level(logging.INFO)
    agent.model = model
    reply = agent.post("/message:send", json=MESSAGE, headers={"Loopstrata-Request": "r-1"})
    assert (reply.status_code, reply.json()) == (502, {"error": "ModelFailed"})
    printed = caplog.text + "".join(capfd.readouterr())
    assert "model call failed" in printed
    assert "Ada" not in printed and "1234" not in printed


async def hang(request):
    await asyncio.sleep(60)


def silent(request):
    raise httpx.ReadTimeout(f"no answer to: {QUESTION}")


@pytest.mark.parametrize("model", [hang, silent])
def test_a_model_that_never_answers_gives_the_user_an_answer(agent, model, caplog, capfd):
    """When a broker dies suddenly, its calls hang without an error: docs/IDENTITY-BROKER.md."""
    agent.model = model
    reply = agent.post("/message:send", json=MESSAGE, headers={"Loopstrata-Request": "r-1"})
    assert (reply.status_code, reply.json()) == (504, {"error": "ModelTooSlow"})
    assert len(agent.calls) == 1                                # not repeated
    assert (agent.limits.connect, agent.limits.read) == (5, 240)     # no stream: the whole answer may take as long as the request
    printed = caplog.text + "".join(capfd.readouterr())
    assert "Ada" not in printed and "1234" not in printed
