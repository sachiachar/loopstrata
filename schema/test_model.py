"""Each rule rejects what it should. Run: uv run --no-project --with pyyaml,jsonschema,cel-python,pytest pytest schema"""
import copy
import glob
import os

import pytest
import yaml

from generate import ROOT, check_references, check_resource

EXAMPLES = [d for f in sorted(glob.glob(os.path.join(ROOT, "examples", "acme", "*.yaml")))
            for d in yaml.safe_load_all(open(f)) if d]


def example(kind, name):
    return copy.deepcopy(next(d for d in EXAMPLES if d["kind"] == kind and d["metadata"]["name"] == name))


def errors_after(kind, name, change):
    doc = example(kind, name)
    change(doc)
    return check_resource(doc, "test")


def test_examples_are_valid():
    docs = copy.deepcopy(EXAMPLES)
    assert [e for d in docs for e in check_resource(d, "test")] == []
    assert check_references(docs) == []


CASES = [
    ("Platform", "default", lambda d: d["metadata"].update(name="other"), "there is one Platform"),
    ("Platform", "default", lambda d: d["spec"]["identity"].update(provider="okta"), "is not one of"),
    ("Org", "acme", lambda d: d["metadata"].update(name="kube-acme"), "not a reserved one"),
    ("Org", "acme", lambda d: d["spec"].update(roles=[]), "should be non-empty"),
    ("EgressProfile", "acme-agent", lambda d: d["spec"]["rules"][0].update(http={"hosts": ["x.example.com"]}),
     "exactly one of https and http"),
    ("EgressProfile", "acme-agent", lambda d: d["spec"]["rules"][1]["https"].update(hosts=["*.example.com"]),
     "no wildcard host"),
    ("EgressProfile", "acme-agent", lambda d: d["spec"]["rules"].append({"http": {"hosts": ["x.example.com"]}}),
     "plain http only"),
    ("EgressProfile", "acme-agent", lambda d: d["spec"]["rules"].append({"https": {"hosts": ["orders.acme.svc"]}}),
     "inside the cluster only"),
    ("Model", "claude-haiku-4-5", lambda d: d["spec"].update(fallback="claude-haiku-4-5"), "not its own fallback"),
    ("Tool", "orders", lambda d: d["spec"]["backend"].update(mcp={"url": "https://x.example.com/mcp"}),
     "exactly one of openapi, mcp"),
    ("Tool", "orders", lambda d: d["metadata"].update(name="orders.v2"), "no dots"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update({"Bad-Name": {}}), "snake_case"),
    ("Tool", "code", lambda d: d["spec"]["backend"]["codeSandbox"].update(timeout="60s"), "stopped at 30s"),
    ("Knowledge", "policies", lambda d: d["spec"].update(refresh="1m"), "at least 5m"),
    ("Knowledge", "policies", lambda d: d["spec"]["sources"][0].update(bucket={"url": "https://b.example.com/k", "credential": {"name": "s", "key": "k"}}),
     "exactly one of git and bucket"),
    ("AccessPolicy", "default", lambda d: d["metadata"].update(name="extra"), "named default"),
    ("AccessPolicy", "default", lambda d: d["spec"]["roles"].update({"orders": ["customer"]}), "<tool>.<operation>"),
    ("AccessPolicy", "default", lambda d: d["spec"]["agents"]["supportagent"]["budget"].update(then="claude-sonnet-5-5"),
     "budget's fallback model is granted"),
    ("Agent", "supportagent", lambda d: d["spec"].update(runtime="harness"), "harness runtime runs only tasks"),
    ("Agent", "supportagent", lambda d: d["spec"].update(idle="15m"), "idle is for session"),
    ("Agent", "supportagent", lambda d: d["spec"].update(schedule={"cron": "0 2 * * *", "goal": "x"}), "a scheduled agent has a schedule"),
    ("Agent", "nightly-audit", lambda d: d["spec"].pop("schedule"), "a scheduled agent has a schedule"),
    ("Agent", "nightly-audit", lambda d: d["spec"]["schedule"].update(webhook=True), "exactly one of cron and webhook"),
    ("Agent", "code-review", lambda d: d["spec"].update(expose={"frontEnds": ["asksachi"]}), "expose is for service"),
    ("Agent", "supportagent", lambda d: d["spec"].update(image="registry.example.com/agent:latest"), "does not match"),
    ("Agent", "supportagent", lambda d: d["metadata"].update(name="a" * 31), "at most 30 characters"),
]


@pytest.mark.parametrize("kind,name,change,expected", CASES, ids=[f"{c[0]}:{c[3]}" for c in CASES])
def test_rule_rejects(kind, name, change, expected):
    errors = errors_after(kind, name, change)
    assert any(expected in e for e in errors), errors


def test_missing_grant_is_reported():
    docs = copy.deepcopy(EXAMPLES)
    agent = next(d for d in docs if d["kind"] == "Agent" and d["metadata"]["name"] == "supportagent")
    agent["spec"]["needs"]["tools"].append("orders.issue_refund")
    assert any("not Granted: orders.issue_refund" in e for e in check_references(docs))


def test_unknown_role_and_operation_are_reported():
    docs = copy.deepcopy(EXAMPLES)
    policy = next(d for d in docs if d["kind"] == "AccessPolicy")
    policy["spec"]["roles"]["orders.cancel_order"] = ["manager"]
    errors = check_references(docs)
    assert any("no Tool or Knowledge publishes" in e for e in errors)
    assert any("role manager" in e for e in errors)
