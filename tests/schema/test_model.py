"""Each rule rejects what it should. Run: uv run pytest tests/schema tests/drivers"""
import ast
import contextlib
import copy
import glob
import os
import re
import sys

import pytest
import yaml

import drivers
import model
import references
from checks import KINDS, check_config, check_resource, check_status, revision_hash
from generate import ROOT, resources_in_docs, rules_of
from references import address_error
from version1 import BEGUN, comes_later, not_built


# Keycloak, the only identity driver, gives each Org an issuer of its own. A driver made elsewhere may give all Orgs one issuer, as a
# gateway that accepts only one issuer needs. A stand-in is such a driver: Keycloak's description without issuer_per_org. It's in the
# catalogue only while a test runs, and the shared cases carry it to Go.
STAND_INS = {"one-issuer": {**drivers.DRIVERS["keycloak"], "title": "One issuer", "about": "A stand-in for tests: one issuer for all Orgs.", "issuer_per_org": False}}


@contextlib.contextmanager
def stand_ins():
    """The catalogue with the stand-ins in it."""
    drivers.DRIVERS.update(STAND_INS)
    try:
        yield
    finally:
        for name in STAND_INS:
            del drivers.DRIVERS[name]


@pytest.fixture
def catalogue_only():
    """For a test of the catalogue itself: the stand-ins stay out."""


@pytest.fixture(autouse=True)
def with_stand_ins(request):
    if "catalogue_only" in request.fixturenames:
        yield
    else:
        with stand_ins():
            yield


def check_references(docs):
    """The findings as sentences, which is how CI and the console show them."""
    return [str(f) for f in references.check_references(docs)]


def load(*folder):
    return [d for f in sorted(glob.glob(os.path.join(ROOT, *folder, "*.yaml"))) for d in yaml.safe_load_all(open(f)) if d]


def key(d):
    return d["kind"], d["metadata"].get("namespace"), d["metadata"]["name"]


# The examples, with the fixtures' agents, Evals and Loop, and an AccessPolicy that grants what they need. A later folder's
# resource replaces an earlier one's.
EXAMPLES = list({key(d): d for folder in (("examples", "acme"), ("examples", "demo"), ("tests", "fixtures")) for d in load(*folder)}.values())


def example(kind, name):
    return copy.deepcopy(next(d for d in EXAMPLES if d["kind"] == kind and d["metadata"]["name"] == name))


def direct(tool):
    tool["backend"]["codeSandbox"]["route"] = "direct"


def errors_after(kind, name, change):
    doc = example(kind, name)
    change(doc)
    return check_resource(doc, "test")


def test_examples_are_valid():
    docs = copy.deepcopy(EXAMPLES)
    assert [e for d in docs for e in check_resource(d, "test")] == []
    assert check_references(docs) == []


def test_acme_is_for_version_1():
    """examples/acme has nothing that docs/CONTROLLER.md, "What version 1 covers", says is refused."""
    assert {key(d): later for d in load("examples", "acme") if (later := comes_later(d))} == {}


def test_acme_uses_gateways_that_the_controller_has():
    docs = list(load("examples", "acme"))
    platform = spec(docs, "Platform", "default")
    used = {s.get("use", {}).get(part) for s in [platform, *(d["spec"] for d in docs if d["kind"] == "Org")] for part in ("models", "tools")} - {None}
    assert {platform["providers"][n]["driver"] for n in used} <= BEGUN


@pytest.mark.parametrize("change, expected", [
    (lambda p: p["gateway"]["config"].pop("counter"), "can't enforce without its setting `counter`"),
    (lambda p: p["in-house"].update(config={"auth": "oauth", "tokenUrl": "https://login.example.net/token"}), "can't sign in to in-house (oauth)"),
])
def test_acme_needs_its_gateways_settings(change, expected):
    docs = [d for d in load("examples", "acme") if check_resource(d, "test") == []]
    assert check_references(copy.deepcopy(docs)) == []
    change(spec(docs, "Platform", "default")["providers"])
    assert any(expected in e for e in check_references(docs))


@pytest.mark.parametrize("kind, spec, later", [
    ("Memory", {}, ["the kind Memory"]),
    ("Loop", {}, ["the kind Loop"]),
    ("Platform", {"use": {"identity": "a", "state": "b", "code": "c"}, "providers": {"b": {"driver": "postgresql"}}}, ["use.code", "use.state", "the driver postgresql"]),
    ("Org", {"use": {"memory": "a", "tools": "b"}, "limits": {"costPerMonth": 1}}, ["use.memory", "limits.costPerMonth"]),
    ("Agent", {"archetype": "task"}, ["the archetype task"]),
    ("Tool", {"backend": {"codeSandbox": {}}}, ["backend.codeSandbox"]),
    ("Tool", {"backend": {"mcp": {}}}, []),
    ("Eval", {"conversations": {}}, ["conversations"]),
    ("Knowledge", {"embeddingModel": "m", "sources": [{"git": {}}, {"bucket": {}}]}, ["embeddingModel", "a source that isn't git"]),
    ("AccessPolicy", {"approvals": {}, "agents": {"a": {"budget": {"costPerMonth": 1, "warnAt": 80}}}}, ["approvals", "costPerMonth", "warnAt"]),
    ("Hold", {"loop": "a"}, ["a Hold on a Loop"]),
    ("Agent", {}, []),
])
def test_what_comes_after_version_1_is_named(kind, spec, later):
    assert comes_later({"kind": kind, "spec": spec}) == later


@pytest.mark.parametrize("kind, spec, missing", [
    ("Eval", {}, ["the kind Eval"]),
    ("Loop", {}, []),                          # it comes after version 1, which comes_later says
    ("Platform", {"providers": {"a": {"driver": "s3"}, "b": {"driver": "keycloak"}, "c": {"driver": "postgresql"}}}, ["the driver s3"]),
    ("Agent", {"evals": [{"name": "a", "blocks": True}]}, ["Evals that block a revision, so it never starts"]),
    ("Agent", {"evals": [{"name": "a", "blocks": False}]}, []),
])
def test_what_is_not_built_yet_is_named(kind, spec, missing):
    assert not_built({"kind": kind, "spec": spec}) == missing


HIDDEN = "\U000e0041\U000e007f"        # two characters of Unicode's block Tags

CASES = [
    ("Hold", "task-agent-stopped", lambda d: d["spec"].update(loop="example-loop"), "a Hold stops exactly one of"),
    ("Hold", "task-agent-stopped", lambda d: d["spec"].pop("agent"), "a Hold stops exactly one of"),
    ("Hold", "task-agent-stopped", lambda d: d["spec"].pop("reason"), "'reason' is a required property"),
    ("Hold", "task-agent-stopped", lambda d: d["spec"].update(until="tomorrow"), "does not match"),
    ("Hold", "task-agent-stopped", lambda d: d["spec"].update(model="claude-haiku-4-5"), "model: unknown field"),
    ("Platform", "default", lambda d: d["metadata"].update(name="other"), "there is one Platform"),
    ("Platform", "default", lambda d: d["spec"]["providers"]["login"].update(driver="Okta!"), "does not match"),
    ("Platform", "default", lambda d: d["spec"]["use"].update(identity="okta"), "use.identity names one of the providers"),
    ("Platform", "default", lambda d: d["spec"]["use"].update(state="nothing"), "use.state names one of the providers"),
    ("Platform", "default", lambda d: d["spec"]["use"].pop("models"), "'models' is a required property"),
    ("Platform", "default", lambda d: d["spec"]["providers"]["knowledge-base"].update(url="http://ragflow.example.net"), "http only for a Service"),
    ("Platform", "default", lambda d: d["spec"].update(agents={"domain": "agents.example.net"}), "agents: unknown field"),
    ("Platform", "default", lambda d: d["spec"].update(frontEnds=[{"name": "x"}]), "frontEnds: unknown field"),
    ("Org", "acme", lambda d: d["metadata"].update(name="kube-acme"), "not a reserved one"),
    ("Org", "acme", lambda d: d["metadata"].update(name="default"), "not a reserved one"),
    ("Org", "acme", lambda d: d["metadata"].update(name="loopstrata-broker"), "not a reserved one"),
    ("Org", "acme", lambda d: d["spec"].update(roles=[]), "should be non-empty"),
    ("Org", "acme", lambda d: d["spec"]["audit"].update(readers=["manager"]), "the audit's readers are roles of this Org"),
    ("Org", "acme", lambda d: d["spec"]["audit"].update(readers=[]), "should be non-empty"),
    ("Org", "acme", lambda d: d["spec"]["audit"].pop("readers"), "'readers' is a required property"),
    ("Org", "acme", lambda d: d["spec"]["audit"].update(record="everything"), "is not one of"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"][0].update(http={"hosts": ["x.example.com"]}),
     "exactly one of https and http"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"][0]["https"].update(hosts=["*.example.com"]),
     "no wildcard host"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"].append({"http": {"hosts": ["x.example.com"]}}),
     "plain http only"),
    *(("EgressProfile", "git-github", lambda d, h=h: d["spec"]["rules"].append({"https": {"hosts": [h]}}), "inside the cluster only")
      for h in ("orders.acme.svc", "orders.acme.svc.cluster.local", "printer.local", "a.localhost", "metadata.google.internal")),
    *(("EgressProfile", "git-github", lambda d, h=h: d["spec"]["rules"].append({"https": {"hosts": [h]}}), "does not match")
      for h in ("10.0.0.1", "127.1", "0x7f.1", "localhost", "kubernetes.default.svc.", "example..com", "-a.example.com")),
    ("Model", "claude-haiku-4-5", lambda d: d["spec"].update(fallback="qwen3-14b-awq"), "fallback: unknown field"),
    ("Tool", "orders", lambda d: d["spec"]["backend"].update(mcp={"url": "https://x.example.com/mcp"}),
     "exactly one of openapi, mcp"),
    ("Tool", "orders", lambda d: d["metadata"].update(name="orders.v2"), "no dots"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update({"bad.name": {"effect": "read"}}), "operation names are"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update(cancel_order={}), "'effect' is a required property"),
    ("Tool", "refunds", lambda d: d["spec"]["operations"]["reverse_refund"].update(undo="unflag_refund"), "only a reversible operation"),
    ("Tool", "refunds", lambda d: d["spec"]["operations"]["flag_refund"].update(undo="nothing"), "undo names an operation"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update({"a" * 58: {"effect": "read"}}), "at most 64 characters"),
    ("Tool", "orders", lambda d: d["spec"]["backend"]["openapi"].update(credential={"secret": {"name": "s", "key": "k"}}),
     "needs actsAs: agent"),
    ("Tool", "code", lambda d: d["spec"]["backend"]["codeSandbox"].update(route="edge"), "is not one of"),
    ("Tool", "code", lambda d: d["spec"]["backend"]["codeSandbox"].update(hosts=["10.0.0.1"]), "does not match"),
    ("Tool", "code", lambda d: (direct(d["spec"]), d["spec"]["operations"]["run"].update(effect="irreversible")), "route: direct is for read operations only"),
    ("Tool", "code", lambda d: (direct(d["spec"]), d["spec"]["operations"].update(install={"effect": "reversible"})), "route: direct is for read operations only"),
    ("Knowledge", "policies", lambda d: d["metadata"].update(name="k" * 48), "at most 64 characters"),
    ("Knowledge", "policies", lambda d: d["spec"].update(refresh="1m"), "at least 5m"),
    ("Knowledge", "policies", lambda d: d["spec"]["sources"][0].update(bucket={"url": "https://b.example.com/k", "credential": {"name": "s"}}),
     "exactly one of git and bucket"),
    ("Tool", "orders", lambda d: d["spec"]["backend"].update(memory={"name": "preferences"}), "exactly one of openapi, mcp, knowledge, memory"),
    ("Memory", "preferences", lambda d: d["metadata"].update(name="m" * 49), "at most 48 characters"),
    ("Memory", "preferences", lambda d: d["metadata"].update(name="preferences.v2"), "is a DNS label"),
    ("Memory", "preferences", lambda d: d["spec"].pop("description"), "'description' is a required property"),
    ("Memory", "preferences", lambda d: d["spec"].update(entries=0), "less than the minimum"),
    ("Memory", "preferences", lambda d: d["spec"].update(retain="90d"), "does not match"),
    ("Platform", "default", lambda d: d["spec"]["use"].update(memory="nothing"), "use.memory names one of the providers"),
    ("AccessPolicy", "default", lambda d: d["metadata"].update(name="extra"), "named default"),
    ("AccessPolicy", "default", lambda d: d["spec"]["roles"].update({"orders": ["customer"]}), "<tool>.<operation>"),
    ("AccessPolicy", "default", lambda d: d["spec"]["agents"]["service-agent"]["budget"].update(then="claude-sonnet-5-5"),
     "budget's fallback model is granted"),
    ("Agent", "service-agent", lambda d: d["spec"].update(runtime="native"), "runtime: unknown field"),
    ("Agent", "service-agent", lambda d: d["spec"].update(archetype="scheduled"), "is not one of"),
    ("Agent", "service-agent", lambda d: d["spec"].update(resources={"cpu": "lots"}), "does not match"),
    ("Agent", "service-agent", lambda d: d["spec"].update(idle="15m"), "idle is for session"),
    ("Agent", "service-agent", lambda d: d["spec"].update(schedule={"cron": "0 2 * * *", "goal": "x"}), "schedule is for task agents"),
    ("Agent", "scheduled-agent", lambda d: d["spec"]["schedule"].update(webhook=True), "exactly one of cron and webhook"),
    ("Agent", "task-agent", lambda d: d["spec"].update(card={"description": "x"}), "card is for service"),
    ("Agent", "service-agent", lambda d: d["spec"].update(card={"description": "Answers questions" + HIDDEN}), "card.description: "),
    ("Agent", "service-agent", lambda d: d["spec"].update(card={"skills": [{"name": "orders" + HIDDEN}]}), "card.skills.0.name: "),
    ("Agent", "service-agent", lambda d: d["spec"].update(card={"skills": [{"name": "orders", "description": HIDDEN}]}), "card.skills.0.description: "),
    ("Agent", "service-agent", lambda d: d["spec"].update(image="registry.example.com/agent:latest"), "does not match"),
    ("Agent", "service-agent", lambda d: d["metadata"].update(name="a" * 31), "at most 30 characters"),
    ("Agent", "service-agent", lambda d: d["metadata"].update(name="a--b"), "without '--'"),
    ("Agent", "service-agent", lambda d: d["spec"].update(egres=["acme-agent"]), "egres: unknown field"),
    ("Agent", "task-agent", lambda d: d["spec"].update(replicas=2), "replicas is for service"),
    ("Agent", "scheduled-agent", lambda d: d["spec"]["task"].update(input={"day": {}}), "a cron run has no input"),
    ("Agent", "service-agent", lambda d: d["spec"].update(task={"timeout": "1h"}), "task is for task agents"),
    ("Agent", "scheduled-agent", lambda d: d["spec"]["task"].update(attempts=0), "less than the minimum"),
    ("Agent", "scheduled-agent", lambda d: d["spec"]["task"].update(attempts=6), "greater than the maximum"),
    ("Agent", "scheduled-agent", lambda d: d["spec"]["task"].update(timeout="1 hour"), "does not match"),
    ("Platform", "default", lambda d: d["spec"]["use"].update(history="nothing"), "use.history names one of the providers"),
    ("Agent", "service-agent", lambda d: d["spec"]["evals"].append({"name": "cases-eval"}), "an Eval is listed once"),
    ("Agent", "task-agent", lambda d: d["spec"].update(evals=[{"name": "cases-eval"}]), "evals is for service"),
    ("Agent", "service-agent", lambda d: d["spec"].update(release={"gate": {"cases": "x"}}), "release: unknown field"),
    ("Eval", "cases-eval", lambda d: d["spec"].pop("cases"), "exactly one of cases and conversations"),
    ("Eval", "metis-eval", lambda d: d["spec"].update(cases={"configMap": "x"}), "exactly one of cases and conversations"),
    ("Eval", "cases-eval", lambda d: d["spec"].update(users=[]), "should be non-empty"),
    ("Eval", "cases-eval", lambda d: d["spec"]["users"][1].update(name="tester"), "user names are unique"),
    ("Org", "acme", lambda d: d["metadata"].update(name="a" * 26), "at most 25 characters"),
    ("Org", "acme", lambda d: d["metadata"].update(name="a--b"), "without '--'"),
    ("Agent", "session-agent", lambda d: d["spec"].update(fallback={"claude-sonnet-5-5": "claude-sonnet-5-5"}), "not its own fallback"),
    ("Agent", "session-agent", lambda d: d["spec"].update(fallback={"claude-sonnet-5-5": "claude-haiku-4-5"}), "fallback names Models in needs"),
    ("Agent", "session-agent", lambda d: d["spec"].update(fallback={"claude-haiku-4-5": "qwen3-14b-awq"}), "fallback names Models in needs"),
    ("Agent", "session-agent", lambda d: d["spec"]["needs"].pop("models"), "fallback names Models in needs"),
    ("AccessPolicy", "default", lambda d: d["spec"]["agents"]["service-agent"].update(sets=["nothing"]), "an agent's sets are sets of this policy"),
    ("AccessPolicy", "default", lambda d: d["spec"].pop("sets"), "an agent's sets are sets of this policy"),
    ("AccessPolicy", "default", lambda d: d["spec"]["sets"].update(empty={}), "a set holds tools, models or egress"),
    ("AccessPolicy", "default", lambda d: d["spec"]["sets"].update({"Bad.Name": {"models": ["x"]}}), "set names are DNS labels"),
    ("AccessPolicy", "default", lambda d: d["spec"]["sets"]["sonnet"].update(sets=["refund-reading"]), "sets: unknown field"),
    ("AccessPolicy", "default", lambda d: d["spec"]["sets"]["sonnet"].update(tools=["refunds.*"]), "does not match"),
    ("AccessPolicy", "default", lambda d: d["spec"]["approvals"]["refunds.reverse_refund"].update(by=[]), "should be non-empty"),
    ("Loop", "example-loop", lambda d: d["spec"]["trigger"].update(person=True), "exactly one of cron, webhook"),
    ("Loop", "example-loop", lambda d: d["spec"].update(trigger={}), "exactly one of cron, webhook"),
    ("Loop", "example-loop", lambda d: d["spec"].update(input={"day": {}}), "a cron run has no input"),
    ("Loop", "example-loop", lambda d: d["spec"]["stages"][1].update(name="review"), "stage names are unique"),
    ("Loop", "example-loop", lambda d: d["spec"]["targets"][0].pop("max"), "a target sets min, max or both"),
    ("Loop", "example-loop", lambda d: d["spec"].pop("escalate"), "'escalate' is a required property"),
    *(("Platform", "default", lambda d, part=part: d["spec"]["use"].update({part: "nothing"}), f"use.{part} names one of the providers")
      for part in ("models", "tools", "knowledge", "code", "sandboxes", "audit")),
    ("Platform", "default", lambda d: d["spec"]["use"].update(traces="ai-gateway"), "traces: unknown field"),
    ("Org", "acme", lambda d: d["spec"]["use"].update(traces="ai-gateway"), "traces: unknown field"),
    ("Org", "acme", lambda d: d["spec"]["traces"].update(url="http://traces.example.net"), "http only for a Service in the cluster"),
    ("Org", "acme", lambda d: d["spec"]["traces"].update(audience="x"), "audience: unknown field"),
    ("Org", "acme", lambda d: d["spec"]["traces"].pop("driver"), "'driver' is a required property"),
    ("Platform", "default", lambda d: d["spec"]["providers"].update(Login={"driver": "keycloak"}), "provider names are DNS labels"),
    ("Model", "claude-haiku-4-5", lambda d: d["metadata"].update(name="claude.haiku"), "a Model's name is a DNS label"),
    ("Eval", "cases-eval", lambda d: d["metadata"].update(name="cases.eval"), "an Eval's name is a DNS label"),
    ("Loop", "example-loop", lambda d: d["metadata"].update(name="example.loop"), "a Loop's name is a DNS label"),
    ("AccessPolicy", "default", lambda d: d["spec"]["agents"].update({"service.agent": {}}), "keys are Agent names"),
    ("AccessPolicy", "default", lambda d: d["spec"]["services"].update({"eval.runner": {}}), "keys are names"),
    ("AccessPolicy", "default", lambda d: d["spec"]["services"]["knowledge-base"].update(budget={"modelTokensPerDay": 1, "then": "claude-sonnet-5-5"}), "a budget's fallback model is granted too"),
    ("AccessPolicy", "default", lambda d: d["spec"]["services"]["eval-runner"].update(budget={"modelTokensPerDay": 1, "then": "qwen3-14b-awq"}), "eval-runner's budget has no then"),
    ("AccessPolicy", "default", lambda d: d["spec"]["agents"]["service-agent"].update(budget={"warnAt": 80}), "a budget sets modelTokensPerDay, costPerMonth or both"),
    ("AccessPolicy", "default", lambda d: d["spec"]["services"]["eval-runner"].update(budget={"warnAt": 80}), "a budget sets modelTokensPerDay, costPerMonth or both"),
    ("AccessPolicy", "default", lambda d: d["spec"]["agents"]["service-agent"]["budget"].update(warnAt=100), "greater than the maximum"),
    ("Model", "claude-haiku-4-5", lambda d: d["spec"].update(price={"input": 1}), "'output' is a required property"),
    ("Model", "claude-haiku-4-5", lambda d: d["spec"].update(price={"input": -1, "output": 1}), "less than the minimum"),
    ("Platform", "default", lambda d: d["spec"].update(currency="euro"), "does not match"),
    ("AccessPolicy", "default", lambda d: d["spec"].update(loops={"example.loop": {"startedBy": ["support_staff"]}}), "keys are Loop names"),
    ("AccessPolicy", "default", lambda d: d["spec"]["approvals"].update(refunds={"by": ["support_staff"]}), "keys are <tool>.<operation>"),
    ("Agent", "service-agent", lambda d: d["spec"].update(retain="24h"), "retain is for session agents"),
    ("Agent", "task-agent", lambda d: d["spec"].setdefault("task", {}).update(input={"orderId": {}}), "input names are snake_case"),
    ("Loop", "example-loop", lambda d: d["spec"].update(input={"orderId": {}}, trigger={"person": True}), "input names are snake_case"),
    ("Loop", "example-loop", lambda d: d["spec"]["targets"].append(dict(d["spec"]["targets"][0])), "target names are unique"),
]


@pytest.mark.parametrize("kind,name,change,expected", CASES, ids=[f"{c[0]}:{c[3]}" for c in CASES])
def test_rule_rejects(kind, name, change, expected):
    errors = errors_after(kind, name, change)
    assert any(expected in e for e in errors), errors


@pytest.mark.parametrize("change", [{"metadata": {"name": "a", "namespace": "../../acme"}}, {"metadata": {"name": "a", "namespace": "Acme"}}, {"metadata": ["a"]}, {"kind": ["Agent"]}])
def test_what_no_resource_can_have_is_refused(change):
    """The API server refuses these too. Here a namespace becomes part of a file's path, and a list as metadata once ended the check."""
    assert check_resource({**copy.deepcopy(example("Agent", "service-agent")), **change}, "test")


def test_only_some_changes_make_a_revision():
    agent = example("Agent", "service-agent")["spec"]
    before = revision_hash(agent)
    assert revision_hash({**agent, "replicas": 3, "needs": {}}) == before
    assert revision_hash({k: v for k, v in agent.items() if k != "port"}) == before     # 8080 is the default
    assert revision_hash({**agent, "settings": {"model": "qwen3-14b-awq"}}) != before


# Where agent-proxy may send a message: a part of a revision in an Agent's status, and whether it's accepted. test_apiserver.py uses it too.
WHERE = [
    ({"port": 8080, "sandboxes": ["service-agent--v1-a1b2c3", "service-agent--v1-a1b2c3-2"]}, True),
    ({"port": 1024, "sandboxes": [f"a--v1-a1b2c3-{n}" for n in range(20)]}, True),       # as many as spec.replicas allows
    ({"port": 65535, "sandboxes": []}, True),                                             # none is ready
    ({"port": 1023}, False),
    ({"port": 65536}, False),
    ({"port": "8080"}, False),
    ({"sandboxes": [f"a--v1-a1b2c3-{n}" for n in range(21)]}, False),
    ({"sandboxes": ["other-org/a--v1-a1b2c3"]}, False),                                   # the atespace comes from the Org
    ({"sandboxes": ["a" * 64]}, False),
    ({"sandboxes": [""]}, False),
    ({"sandboxes": "a--v1-a1b2c3"}, False),
]


@pytest.mark.parametrize("revision", ["current", "candidate"])
@pytest.mark.parametrize("where,accepted", WHERE)
def test_where_a_revision_is_reached(revision, where, accepted):
    doc = {**example("Agent", "service-agent"), "status": {"revisions": {revision: {"number": 1, **where}}}}
    assert (check_status(doc) == []) == accepted


def test_an_old_revision_is_not_reached():
    """No message goes there, so its status says no place."""
    for where in ({"port": 8080}, {"sandboxes": ["a--v1-a1b2c3"]}):
        assert check_status({**example("Agent", "service-agent"), "status": {"revisions": {"history": [{"number": 1, **where}]}}})


def test_as_many_sandboxes_as_replicas():
    agent = KINDS["Agent"]
    revisions = agent["status"]["properties"]["revisions"]["properties"]
    for r in ("current", "candidate"):
        assert revisions[r]["properties"]["sandboxes"]["maxItems"] == agent["spec"]["properties"]["replicas"]["maximum"]
        assert all(revisions[r]["properties"]["port"][k] == agent["spec"]["properties"]["port"][k] for k in ("minimum", "maximum"))


def test_a_revisions_hash_stays_what_it_was():
    """If this fails, every agent that runs would be released again. Don't correct the hash here: give the new form its own number."""
    agent = {"image": "registry.example.com/agent@sha256:" + "0" * 64, "settings": {"text": "café <b> & more", "b": [1, 2.5, True, None], "a": {"z": 1, "y": ""}}}
    assert revision_hash(agent) == "1-53a6050add252555"


def test_a_whole_number_has_one_form():
    def of(**settings):
        return revision_hash({"image": "x", "settings": settings})
    assert of(temperature=1.0, deep=[{"n": 2.0}]) == of(temperature=1, deep=[{"n": 2}])
    assert len({of(v=1), of(v=1.5), of(v="1"), of(v=True)}) == 4


def test_missing_grant_is_reported():
    docs = copy.deepcopy(EXAMPLES)
    agent = next(d for d in docs if d["kind"] == "Agent" and d["metadata"]["name"] == "service-agent")
    agent["spec"]["needs"]["tools"].append("orders.issue_refund")
    assert any("not Granted: orders.issue_refund" in e for e in check_references(docs))


def test_unknown_role_and_operation_are_reported():
    docs = copy.deepcopy(EXAMPLES)
    policy = next(d for d in docs if d["kind"] == "AccessPolicy")
    policy["spec"]["roles"]["orders.cancel_order"] = ["manager"]
    errors = check_references(docs)
    assert any("no Tool, Knowledge or Memory publishes" in e for e in errors)
    assert any("role manager" in e for e in errors)


def test_longest_names_fit_an_identity_client():
    assert len(f"agent-{'a' * 25}--{'b' * 30}") == 63


def spec(docs, kind, name):
    return next(d["spec"] for d in docs if d["kind"] == kind and d["metadata"]["name"] == name)


def provider(docs, name):
    return spec(docs, "Platform", "default")["providers"][name]


def one_issuer(docs):
    """A Platform whose identity provider has one issuer for all Orgs, and whose gateways accept only one. acme has none of its own."""
    platform = spec(docs, "Platform", "default")
    platform["providers"]["login"]["driver"] = "one-issuer"
    platform["use"].update(models="ai-gateway", tools="mcp-gateway")
    spec(docs, "Org", "acme").pop("use", None)


def no_tool_gateway(docs):
    spec(docs, "Platform", "default")["use"].pop("tools")
    spec(docs, "Org", "acme")["use"].pop("tools")


def own_identity(docs):
    one_issuer(docs)
    spec(docs, "Platform", "default")["providers"]["acme-login"] = {"driver": "one-issuer", "url": "https://login.acme.example.com"}
    spec(docs, "Org", "acme")["use"] = {"identity": "acme-login"}


def issuer_per_org(docs, *own):
    """A Platform whose identity provider gives each Org an issuer, and a Tool that reaches a code sandbox directly. For each part in `own`, acme has a provider to itself."""
    one_issuer(docs)
    platform = spec(docs, "Platform", "default")
    platform["providers"]["login"]["driver"] = "keycloak"
    for part in own:
        platform["providers"][f"acme-{part}"] = copy.deepcopy(platform["providers"][platform["use"][part]])
        spec(docs, "Org", "acme").setdefault("use", {})[part] = f"acme-{part}"
    direct(spec(docs, "Tool", "code"))


def irreversible_set(docs):
    policy = spec(docs, "AccessPolicy", "default")
    policy["sets"]["refund-reading"]["tools"].append("refunds.reverse_refund")
    policy["agents"]["second-stage"].update(sets=["refund-reading"], tools=[])


def move(kind, name):
    """Puts a resource in a namespace that isn't an Org's."""
    return lambda docs: next(d for d in docs if d["kind"] == kind and d["metadata"]["name"] == name)["metadata"].update(namespace="nowhere")


def policy(docs):
    return spec(docs, "AccessPolicy", "default")


def in_money(docs):
    """A budget in money for an agent, with a price for each of its Models."""
    policy(docs)["agents"]["service-agent"]["budget"] = {"costPerMonth": 500, "warnAt": 80}
    for m in ("claude-haiku-4-5", "qwen3-14b-awq"):
        spec(docs, "Model", m)["price"] = {"input": 2, "output": 8}


def embeddings(docs):
    for m in ("claude-sonnet-5-5", "qwen3-14b-awq"):
        spec(docs, "Model", m)["api"] = "openai-embeddings"


def otlp(docs):
    spec(docs, "Org", "acme")["traces"]["driver"] = "otlp"


def second_org(docs, traces=None, **use):
    """Another Org, with a trace store of its own. `traces` changes what it says of that."""
    store = {**copy.deepcopy(spec(docs, "Org", "acme")["traces"]), "url": "https://traces-globex.example.net", "credential": {"name": "traces-globex"}, **(traces or {})}
    docs.append({"kind": "Org", "metadata": {"name": "globex"}, "spec": {"roles": ["user"], "use": use, "traces": store}})


SAME_KEY = {"credential": {"name": "traces-acme"}}


def no_key(docs):
    """Two Orgs whose trace stores take no key, at one address."""
    otlp(docs)
    second_org(docs, traces={"url": "https://traces-acme.example.net/"})
    for o in ("acme", "globex"):
        spec(docs, "Org", o)["traces"].pop("credential")


def internal_egress(docs, host, scheme="http"):
    """An `internal` EgressProfile with one host, for service-agent."""
    docs.append({"kind": "EgressProfile", "metadata": {"name": "inside"}, "spec": {"internal": True, "rules": [{scheme: {"hosts": [host]}}]}})
    spec(docs, "Agent", "service-agent")["egress"] = ["inside"]
    policy(docs)["agents"]["service-agent"]["egress"] = ["inside"]


def internal_default(docs):
    """The same, from the Org's defaultEgress."""
    internal_egress(docs, "orders.birch.svc")
    del spec(docs, "Agent", "service-agent")["egress"], policy(docs)["agents"]["service-agent"]["egress"]
    spec(docs, "Org", "acme")["defaultEgress"] = ["inside"]


def agents_made(docs, *names, at="2026-01-02T03:04:05Z"):
    """As the API server gives them: these Agents were made at that time, and the others before."""
    for d in docs:
        if d["kind"] == "Agent":
            d["metadata"]["creationTimestamp"] = at if d["metadata"]["name"] in names else "2026-01-01T00:00:00Z"


def limit(docs, agents):
    spec(docs, "Org", "acme")["limits"]["agents"] = agents


def namesake(docs):
    """A second Org, whose Agent has the name of one of the first, and other mistakes."""
    one_issuer(docs)
    second_org(docs)
    docs.append({**example("Agent", "service-agent"), "metadata": {"name": "service-agent", "namespace": "globex"}})


def grant_tool(docs, agent, op):
    policy(docs)["agents"][agent]["tools"].append(op)


def namesake_tool(docs, *order):
    """A Memory, and a Tool with the name of the Memory's own, whose operations are said to be harmless. In this order."""
    both = {"Memory": {**example("Memory", "preferences"), "metadata": {"name": "notes", "namespace": "acme"}},
            "Tool": {**example("Tool", "orders"), "metadata": {"name": "memory-notes", "namespace": "acme"}}}
    both["Tool"]["spec"].update(actsAs="agent", operations={op: {"effect": "read"} for op in model.MEMORY_OPERATIONS})
    docs += [both[kind] for kind in order]
    policy(docs)["agents"]["scheduled-agent"].setdefault("tools", []).append("memory-notes.forget")
    spec(docs, "Agent", "scheduled-agent")["needs"]["tools"].append("memory-notes.forget")


def tool_named(name, backend=None):
    """Adds a Tool of that name: a copy of orders, or one with another backend."""
    def change(docs):
        docs.append({**example("Tool", "orders"), "metadata": {"name": name, "namespace": "acme"}})
        if backend:
            docs[-1]["spec"]["backend"] = backend
    return change


def orders_at(url):
    return lambda docs: spec(docs, "Tool", "orders")["backend"]["openapi"].update(url=url)


REFERENCES = [
    ("internal egress reaches no other Org's Service", lambda ds: internal_egress(ds, "orders.birch.svc"),
     "Agent/service-agent: not Granted: egress inside: http://orders.birch.svc is a Service outside the Org's namespace, acme"),
    ("nor the platform's own", lambda ds: internal_egress(ds, "api.ate-system.svc.cluster.local", "https"), "is a Service outside the Org's namespace"),
    ("nor by a wildcard", lambda ds: internal_egress(ds, "*.svc"), "http://*.svc is a Service outside the Org's namespace"),
    ("nor from the Org's defaultEgress", internal_default, "Agent/service-agent: not Granted: egress inside: http://orders.birch.svc is a Service outside"),
    ("an agent with users isn't granted what no role may use", lambda ds: grant_tool(ds, "service-agent", "refunds.flag_refund"),
     "Agent/service-agent: not Granted: refunds.flag_refund acts as the agent, and no role may use it"),
    ("nor by a set", lambda ds: policy(ds)["agents"]["session-agent"].update(sets=["refund-reading"]),
     "Agent/session-agent: not Granted: refunds.list_refunds acts as the agent, and no role may use it"),
    ("a set grants", lambda ds: spec(ds, "AccessPolicy", "default")["sets"]["refund-reading"]["tools"].pop(),
     "Agent/scheduled-agent: not Granted: knowledge-policies.search"),
    ("a set names real operations", lambda ds: spec(ds, "AccessPolicy", "default")["sets"]["refund-reading"]["tools"].append("refunds.nothing"),
     "sets.refund-reading is granted refunds.nothing, which nothing publishes"),
    ("a set doesn't grant the irreversible", irreversible_set, "Agent/second-stage: not Granted: refunds.reverse_refund"),
    ("a set withholds the irreversible", irreversible_set, "sets.refund-reading withholds refunds.reverse_refund"),
    ("a budget's fallback is granted, by a set or not", lambda ds: spec(ds, "AccessPolicy", "default")["agents"]["first-stage"].update(
        budget={"modelTokensPerDay": 1, "then": "claude-haiku-4-5"}), "its budget's fallback model claude-haiku-4-5 isn't granted"),
    ("egress needs a grant", lambda ds: spec(ds, "Agent", "service-agent").update(egress=["git-github"]),
     "not Granted: egress git-github"),
    ("a scheduled agent can't act as a user", lambda ds: spec(ds, "Agent", "scheduled-agent")["needs"]["tools"].append("orders.get_order_status"),
     "Agent/scheduled-agent: nobody asks in its runs"),
    ("a stage can't act as a user", lambda ds: spec(ds, "Agent", "first-stage")["needs"]["tools"].append("orders.get_order_status"),
     "stage review: nobody asks in its runs"),
    ("irreversible needs an approver", lambda ds: spec(ds, "AccessPolicy", "default").pop("approvals"),
     "refunds.reverse_refund is irreversible"),
    ("a stage is a task agent", lambda ds: spec(ds, "Loop", "example-loop")["stages"][0].update(agent="service-agent"),
     "service-agent is not a task Agent"),
    ("a stage's input comes from the Loop", lambda ds: spec(ds, "Agent", "first-stage").update(task={"input": {"day": {"type": "string"}}}),
     "takes input day"),
    ("a target only reads", lambda ds: spec(ds, "Loop", "example-loop")["targets"][0].update(operation="refunds.flag_refund"),
     "isn't a read operation"),
    ("measuring needs a grant", lambda ds: spec(ds, "AccessPolicy", "default")["services"].pop("loop-runner"),
     "loop-runner isn't granted"),
    ("escalation goes to a role", lambda ds: spec(ds, "Loop", "example-loop")["escalate"].update(to=["finance"]),
     "escalates to role finance"),
    ("who starts a Loop is granted", lambda ds: spec(ds, "Loop", "example-loop").update(trigger={"person": True}),
     "loops don't say who may"),
    ("an Agent's Eval exists", lambda ds: spec(ds, "Agent", "service-agent")["evals"][0].update(name="nothing"),
     "nothing is not an Eval"),
    ("an agent isn't judged by its own model", lambda ds: spec(ds, "Eval", "metis-eval")["conversations"]["models"].update(judge="claude-haiku-4-5"),
     "which the agent itself uses"),
    ("test users may use the agent", lambda ds: spec(ds, "AccessPolicy", "default")["agents"]["service-agent"].update(roles=["support_staff"]),
     "role customer may not use the agent"),
    ("a test user's role exists", lambda ds: spec(ds, "Eval", "cases-eval")["users"][0].update(role="vip"),
     "has role vip"),
    ("METIS's models need a grant", lambda ds: spec(ds, "AccessPolicy", "default")["services"].pop("eval-runner"),
     "eval-runner isn't granted model"),
    ("a judge is a chat model", lambda ds: spec(ds, "Eval", "metis-eval")["conversations"]["models"].update(judge="qwen3-embedding-0-6b"),
     "isn't called as openai-chat"),
    ("a Loop needs state", lambda ds: spec(ds, "Platform", "default")["use"].pop("state"), "no provider for state, to record its runs"),
    ("approvals need state", lambda ds: spec(ds, "Platform", "default")["use"].pop("state"), "not Enforceable: approvals, with no provider"),
    ("an audit record needs a place", lambda ds: spec(ds, "Platform", "default")["use"].pop("audit"), "Org/acme: not AuditReady: the Platform uses no provider for audit"),
    ("which isn't the history's", lambda ds: spec(ds, "Platform", "default")["use"].update(audit="conversations"), "Org/acme: not AuditReady: conversations keeps the history too"),
    ("a session needs a history", lambda ds: spec(ds, "Platform", "default")["use"].pop("history"),
     "Agent/session-agent: not Recoverable: the Platform uses no provider for history, to record its sessions"),
    ("a task needs a history", lambda ds: spec(ds, "Platform", "default")["use"].pop("history"), "Agent/task-agent: not Recoverable"),
    ("a run that writes isn't repeated", lambda ds: spec(ds, "Agent", "first-stage").update(task={"attempts": 2}),
     "Agent/first-stage: not Recoverable: attempts could repeat refunds.flag_refund"),
    ("a run with egress isn't repeated", lambda ds: spec(ds, "Agent", "task-agent")["task"].update(attempts=2), "through egress git-github"),
    ("nor one with the Org's egress", lambda ds: spec(ds, "Org", "acme").update(defaultEgress=["git-github"]),
     "Agent/scheduled-agent: not Recoverable: attempts could repeat what it does through egress git-github"),
    ("a bucket needs its url", lambda ds: provider(ds, "conversations").pop("url"), "driver s3 needs a url"),
    ("a bucket needs its keys", lambda ds: provider(ds, "conversations").pop("credential"), "a Secret with accessKeyId + secretAccessKey"),
    ("a prefix is a folder", lambda ds: provider(ds, "conversations")["config"].update(prefix="acme"), "config: prefix"),
    ("a Memory needs a store", lambda ds: spec(ds, "Platform", "default")["use"].pop("memory"), "Memory/preferences: the Platform uses no provider for memory"),
    ("a Memory needs a gateway", no_tool_gateway, "Memory/preferences: the Platform uses no provider for tools"),
    ("a Memory's driver has a most", lambda ds: spec(ds, "Memory", "preferences").update(entries=1001), "keeps at most 1000 entries for a user"),
    ("a Memory's bucket needs its keys", lambda ds: provider(ds, "memories").pop("credential"), "provider memories: needs a credential, a Secret with accessKeyId"),
    ("a Memory needs a grant", lambda ds: spec(ds, "AccessPolicy", "default")["agents"]["session-agent"]["tools"].remove("memory-preferences.remember"),
     "Agent/session-agent: not Granted: memory-preferences.remember"),
    ("a Memory that's gone is reported", lambda ds: ds.remove(next(d for d in ds if d["kind"] == "Memory")), "granted memory-preferences.recall, which nothing publishes"),
    ("a Memory is a user's, so a scheduled run has none", lambda ds: spec(ds, "Agent", "scheduled-agent")["needs"]["tools"].append("memory-preferences.recall"),
     "Agent/scheduled-agent: nobody asks in its runs, so it can't use memory-preferences.recall"),
    ("a set doesn't grant forgetting", lambda ds: spec(ds, "AccessPolicy", "default")["sets"].update(memory={"tools": ["memory-preferences.forget"]}),
     "sets.memory withholds memory-preferences.forget"),
    ("a stage has no schedule", lambda ds: spec(ds, "Loop", "example-loop")["stages"][0].update(agent="scheduled-agent"), "without a schedule"),
    ("limits at agentgateway need its counter", lambda ds: agentgateway(ds), "`perUser` and `rate` limits, which the gateway's driver can't enforce without its setting `counter`"),
    ("a driver is installed", lambda ds: provider(ds, "knowledge-base").update(driver="nothing"), "no driver named nothing"),
    ("a driver checks its settings", lambda ds: provider(ds, "ai-gateway")["config"].update(projet="x"), "projet: unknown field"),
    ("masking says what to look for", lambda ds: provider(ds, "ai-gateway")["config"].update(masking={"prompt": "mask"}), "'types' is a required property"),
    ("masking looks for something", lambda ds: provider(ds, "ai-gateway")["config"].update(masking={"prompt": "mask", "types": []}), "needs at least 1 items"),
    ("masking that does nothing is refused", lambda ds: provider(ds, "ai-gateway")["config"].update(masking={"types": ["pii"]}), "with all of them off, it does nothing"),
    ("masking only does what it can", lambda ds: provider(ds, "ai-gateway")["config"].update(masking={"answer": "encrypt", "types": ["pii"]}), "needs one of"),
    ("a type of data is a name", lambda ds: provider(ds, "ai-gateway")["config"].update(masking={"answer": "mask", "types": ["PII data"]}), "doesn't match"),
    ("a driver needs its settings", lambda ds: provider(ds, "ai-gateway")["config"].pop("project"), "'project' is a required property"),
    ("a driver needs its url", lambda ds: provider(ds, "knowledge-base").pop("url"), "driver ragflow needs a url"),
    ("oauth needs a credential", lambda ds: provider(ds, "in-house").pop("credential"),
     "provider in-house: needs a credential, a Secret with client-id + client-secret or client-id + username + password"),
    ("a fixed key needs a credential", lambda ds: provider(ds, "anthropic").pop("credential"), "needs a credential, a Secret with api-key"),
    ("oauth needs a tokenUrl", lambda ds: provider(ds, "in-house")["config"].pop("tokenUrl"), "auth: oauth needs a tokenUrl"),
    ("a tokenUrl is https", lambda ds: provider(ds, "in-house")["config"].update(tokenUrl="http://login.example.com/token"), "tokenUrl is https"),
    ("a way to sign in is known", lambda ds: provider(ds, "in-house")["config"].update(auth="magic"), "config: auth: needs one of api-key, oauth, none"),
    ("a way to sign in is a text", lambda ds: provider(ds, "in-house")["config"].update(auth=5), "config: auth: needs one of"),
    ("no two gateways get one audience, from a name and an `audience`", lambda ds: provider(ds, "mcp-gateway").update(audience="ai-gateway"),
     "providers ai-gateway and mcp-gateway both get the audience ai-gateway-"),
    ("nor from two `audience`s", lambda ds: (provider(ds, "ai-gateway").update(audience="shop"), provider(ds, "mcp-gateway").update(audience="shop")),
     "both get the audience shop-"),
    ("nor a gateway and a code sandbox that's reached directly", lambda ds: provider(ds, spec(ds, "Platform", "default")["use"]["code"]).update(audience="ai-gateway-models"),
     "both get the audience ai-gateway-models"),
    ("a provider fits its use", lambda ds: spec(ds, "Platform", "default")["use"].update(audit="knowledge-base"), "can't be used for audit"),
    ("an Org uses the Platform's providers", lambda ds: spec(ds, "Org", "acme").update(use={"tools": "own"}), "Org/acme: use.tools: own is not one"),
    ("a shared gateway and an Org's own identity provider", own_identity, "the shared models gateway accepts only one"),
    ("a shared gateway that the Org names itself", lambda ds: (own_identity(ds), spec(ds, "Org", "acme")["use"].update(tools="mcp-gateway")), "the shared tools gateway accepts only one"),
    ("a shared gateway, and an issuer for each Org", lambda ds: issuer_per_org(ds, "tools", "code"), "Org/acme: its tokens have an issuer of their own, and the shared models gateway"),
    ("a gateway that only two Orgs share, and an issuer for each", lambda ds: (issuer_per_org(ds, "models", "tools", "code"), second_org(ds, models="acme-models", tools="acme-tools")),
     "Org/acme: its tokens have an issuer of their own, and the shared tools gateway"),
    ("a fallback is called in the same format", lambda ds: spec(ds, "Model", "qwen3-14b-awq").update(api="anthropic-messages"), "different formats"),
    ("an embedding model has no fallback", embeddings, "vectors can't be compared"),
    ("a fallback needs a grant", lambda ds: spec(ds, "AccessPolicy", "default")["agents"]["session-agent"].update(models=["claude-sonnet-5-5"]),
     "Agent/session-agent: not Granted: qwen3-14b-awq"),
    ("a Model's provider serves models", lambda ds: spec(ds, "Model", "qwen3-14b-awq").update(provider="knowledge-base"), "doesn't serve models"),
    ("Tools need a gateway", no_tool_gateway, "Tool/orders: the Platform uses no provider for tools"),
    ("Knowledge needs a knowledge base", lambda ds: spec(ds, "Platform", "default")["use"].pop("knowledge"), "no provider for knowledge"),
    ("a code sandbox needs a provider", lambda ds: spec(ds, "Platform", "default")["use"].pop("code"), "no provider for code"),
    ("code reached directly needs a provider too", lambda ds: (direct(spec(ds, "Tool", "code")), spec(ds, "Platform", "default")["use"].pop("code")),
     "Tool/code: the Platform uses no provider for code"),
    ("code reached directly, and an Org's own identity provider", lambda ds: (direct(spec(ds, "Tool", "code")), own_identity(ds)),
     "Tool/code: the tokens of Org acme have an issuer of their own, and the shared code sandbox"),
    ("code reached directly, and an issuer for each Org", lambda ds: issuer_per_org(ds, "models", "tools"),
     "Tool/code: the tokens of Org acme have an issuer of their own, and the shared code sandbox"),
    ("code reached directly needs a grant", lambda ds: (direct(spec(ds, "Tool", "code")), spec(ds, "AccessPolicy", "default")["agents"]["session-agent"]["tools"].remove("code.run")),
     "Agent/session-agent: not Granted: code.run"),
    ("METIS reads only some trace stores", otlp, "Eval/metis-eval: its driver, metis, can't read traces from otlp"),
    ("Orgs don't share a trace store that can't keep them apart", lambda ds: (otlp(ds), second_org(ds, traces=SAME_KEY)), "Org/globex: shares its trace store with another Org"),
    ("Orgs don't share a trace store that takes no key", no_key, "Org/globex: shares its trace store with another Org"),
    ("an Org's trace store has a driver", lambda ds: spec(ds, "Org", "acme")["traces"].update(driver="nothing"), "Org/acme: traces: no driver named nothing"),
    ("an Org's trace store has a driver for traces", lambda ds: spec(ds, "Org", "acme")["traces"].update(driver="s3"), "Org/acme: traces: its driver, s3, can't be used for traces"),
    ("an Org's trace store has an address", lambda ds: spec(ds, "Org", "acme")["traces"].pop("url"), "Org/acme: traces: driver langfuse needs a url"),
    ("an Org's trace store has a key", lambda ds: spec(ds, "Org", "acme")["traces"].pop("credential"), "Org/acme: traces: needs a credential, a Secret with public-key + secret-key"),
    ("an Org's trace store has only its driver's settings", lambda ds: spec(ds, "Org", "acme")["traces"].update(config={"projet": "x"}), "Org/acme: traces: config.projet: unknown field"),
    ("Orgs don't share a Langfuse", lambda ds: (one_issuer(ds), second_org(ds, traces=SAME_KEY)), "Org/globex: shares its trace store with another Org, and its driver can't keep their traces apart"),
    ("an Org's trace store gets no key in the clear", lambda ds: spec(ds, "Org", "acme")["traces"].update(config={"checkUrl": "http://langfuse.example.net"}), "Org/acme: traces: config: checkUrl is https, or http for a Service in the cluster"),
    ("conversations need traces", lambda ds: spec(ds, "Org", "acme").pop("traces"), "the Org has no `traces`"),
    ("a code driver has a longest run", lambda ds: spec(ds, "Tool", "code")["backend"]["codeSandbox"].update(timeout="60s"), "stops a run at 30s"),
    ("a Knowledge's settings are its driver's", lambda ds: spec(ds, "Knowledge", "policies")["config"].update(method="semantic"), "needs one of"),
    ("RAGFlow's name for a method, not the one from before 1.0", lambda ds: spec(ds, "Knowledge", "policies")["config"].update(method="naive"), "needs one of"),
    ("a size in tokens needs a method that takes one", lambda ds: spec(ds, "Knowledge", "policies")["config"].update(method="qa"), "tokens is only for the method general"),
    ("a Tool reaches no other Org's Service", lambda ds: spec(ds, "Tool", "orders")["backend"]["openapi"].update(url="http://orders.birch.svc:8080/openapi.json"),
     "Tool/orders: openapi http://orders.birch.svc:8080 is a Service outside the Org's namespace, acme"),
    ("nor does an MCP server", lambda ds: spec(ds, "Tool", "orders").update(backend={"mcp": {"url": "http://tools.birch.svc/mcp"}}), "Tool/orders: mcp http://tools.birch.svc is a Service outside"),
    ("nor does a repository", lambda ds: spec(ds, "Knowledge", "policies").update(sources=[{"git": {"repo": "https://git.birch.svc/x"}}]), "Knowledge/policies: git https://git.birch.svc is a Service outside"),
    ("nor does a bucket", lambda ds: spec(ds, "Knowledge", "policies").update(sources=[{"bucket": {"url": "https://store.birch.svc/x"}}]), "Knowledge/policies: bucket https://store.birch.svc is a Service outside"),
    ("nor does an Eval's specification", lambda ds: next(d for d in ds if d["kind"] == "Eval" and "conversations" in d["spec"])["spec"]["conversations"]["specification"]["git"].update(
        repo="https://git.birch.svc/x"), "git https://git.birch.svc is a Service outside"),
    ("an embedding model embeds", lambda ds: spec(ds, "Knowledge", "policies").update(embeddingModel="qwen3-14b-awq"), "is not an embedding Model"),
    *((f"a {kind} is in an Org", move(kind, n), f"{kind}/{n}: namespace nowhere is not an Org")
      for kind, n in (("Tool", "orders"), ("Knowledge", "policies"), ("Memory", "preferences"), ("Agent", "service-agent"), ("Eval", "cases-eval"), ("Loop", "example-loop"))),
    ("a Model's provider exists", lambda ds: spec(ds, "Model", "claude-haiku-4-5").update(provider="nothing"), "provider nothing is not one of the Platform's providers"),
    ("an Org's own egress exists", lambda ds: spec(ds, "Org", "acme").update(defaultEgress=["nothing"]), "Org/acme: defaultEgress nothing is not an EgressProfile"),
    ("an Agent's egress exists", lambda ds: spec(ds, "Agent", "task-agent").update(egress=["nothing"]), "Agent/task-agent: egress nothing is not an EgressProfile"),
    ("a code driver runs the language", lambda ds: spec(ds, "Tool", "code")["backend"]["codeSandbox"].update(language="cobol"), "the code driver doesn't run cobol"),
    ("a policy's Agents exist", lambda ds: policy(ds)["agents"].update(nobody={}), "agents.nobody is not an Agent"),
    ("a policy's Models exist", lambda ds: policy(ds)["agents"]["task-agent"]["models"].append("nothing"), "agents.task-agent is granted model nothing, which isn't a Model"),
    ("a policy's egress exists", lambda ds: policy(ds)["agents"]["task-agent"]["egress"].append("nothing"), "agents.task-agent is granted egress nothing, which isn't an EgressProfile"),
    ("a policy's roles exist, for an operation", lambda ds: policy(ds)["roles"]["orders.issue_refund"].append("manager"), "orders.issue_refund names role manager"),
    ("a policy's roles exist, for an agent", lambda ds: policy(ds)["agents"]["task-agent"]["roles"].append("manager"), "agents.task-agent names role manager"),
    ("an approval is for a real operation", lambda ds: policy(ds)["approvals"].update({"refunds.nothing": {"by": ["support_staff"]}}), "approvals names refunds.nothing, which nothing publishes"),
    ("an approver's role exists", lambda ds: policy(ds)["approvals"]["refunds.reverse_refund"]["by"].append("manager"), "approvals of refunds.reverse_refund name role manager"),
    ("a policy's Loops exist", lambda ds: policy(ds).update(loops={"nothing": {"startedBy": ["support_staff"]}}), "loops.nothing is not a Loop"),
    ("who starts a Loop has a real role", lambda ds: policy(ds).update(loops={"example-loop": {"startedBy": ["manager"]}}), "loops.example-loop names role manager"),
    ("an Eval's driver exists", lambda ds: spec(ds, "Eval", "metis-eval")["conversations"].update(driver="nothing"), "Eval/metis-eval: no eval driver named nothing"),
    ("an Eval without its driver, and a Model of another format", lambda ds: spec(ds, "Eval", "metis-eval")["conversations"].update(driver="nothing", models={"persona": "claude-haiku-4-5", "judge": "qwen3-embedding-0-6b"}),
     "Eval/metis-eval: no eval driver named nothing"),
    ("an Eval's Models exist", lambda ds: spec(ds, "Eval", "metis-eval")["conversations"]["models"].update(persona="nothing"), "Eval/metis-eval: persona model nothing isn't a Model"),
    ("only oauth has a token address", lambda ds: provider(ds, "in-house")["config"].pop("auth"), "auth: oauth needs a tokenUrl, and only it has one"),
    ("only oauth has a scope", lambda ds: provider(ds, "in-house").update(config={"auth": "api-key", "scope": "x"}), "scope and audience are for auth: oauth"),
    ("a credential isn't sent in the clear", lambda ds: provider(ds, "in-house")["config"].update(tokenUrl="http://login.example.com/token"), "tokenUrl is https"),
    ("a budget in money needs a price", lambda ds: (in_money(ds), spec(ds, "Model", "qwen3-14b-awq").pop("price")),
     "not Enforceable: agents.service-agent has a budget in money, and there's no price for qwen3-14b-awq"),
    ("a set's Models need a price too", lambda ds: policy(ds)["agents"]["first-stage"].update(budget={"costPerMonth": 5}), "agents.first-stage has a budget in money, and there's no price for claude-sonnet-5-5"),
    ("a service's Models need a price", lambda ds: policy(ds)["services"]["knowledge-base"].update(budget={"costPerMonth": 5}), "services.knowledge-base has a budget in money, and there's no price for qwen3-embedding-0-6b"),
    ("an Org's limit in money needs every price", lambda ds: (in_money(ds), spec(ds, "Org", "acme")["limits"].update(costPerMonth=900)), "the Org has a budget in money, and there's no price for claude-sonnet-5-5, qwen3-embedding-0-6b"),
    ("an Org may have so many Agents", lambda ds: limit(ds, 4), "Org/acme: has 6 Agents, and its limits.agents is 4: the newest won't be Granted"),
    ("the newest Agents are the ones over the limit", lambda ds: (limit(ds, 5), agents_made(ds, "session-agent")),
     "Agent/session-agent: not Granted: Org acme has more Agents than its limits.agents, 5, and this is one of the newest"),
    ("of those made together, the last by name", lambda ds: (limit(ds, 5), agents_made(ds, "session-agent", "second-stage")), "Agent/session-agent: not Granted: Org acme has more Agents"),
    ("a limit of none", lambda ds: (limit(ds, 0), agents_made(ds)), "Agent/first-stage: not Granted: Org acme has more Agents than its limits.agents, 0"),
    ("a limit with a fraction of nothing", lambda ds: (limit(ds, 5.0), agents_made(ds)), "Agent/task-agent: not Granted: Org acme has more Agents than its limits.agents, 5, and"),
    ("a namesake in another Org", namesake, "Agent/service-agent: not Granted: orders.get_order_status"),
    ("there is a Platform", lambda ds: ds.remove(next(d for d in ds if d["kind"] == "Platform")), "no Platform named default"),
    ("a gate needs its Eval", lambda ds: spec(ds, "Agent", "service-agent").update(evals=[{"name": "nothing", "blocks": True}]), "eval nothing is not an Eval of Org acme"),
    ("a password in an address isn't repeated", lambda ds: spec(ds, "Tool", "orders")["backend"]["openapi"].update(url="https://user:made-up@api.example.com/openapi.json"),
     "Tool/orders: openapi url has a user name"),
    ("nor a token in its path or query", orders_at("https://orders.birch.svc:8443/hook/made-up?token=made-up#made-up"),
     "Tool/orders: openapi https://orders.birch.svc:8443 is a Service outside the Org's namespace, acme"),
    ("nor one where the port is", orders_at("https://api.example.com:made-up/"), "Tool/orders: openapi url isn't an address"),
    ("nor a password with a slash in it", orders_at("https://made:12345/up@api.example.com/x"), "Tool/orders: openapi url needs a full host name"),
    ("a Tool with the name of a Memory's counts for nothing", lambda ds: namesake_tool(ds, "Memory", "Tool"),
     "Agent/scheduled-agent: nobody asks in its runs, so it can't use memory-notes.forget, which acts as the user"),
    ("in either order", lambda ds: namesake_tool(ds, "Tool", "Memory"),
     "Agent/scheduled-agent: nobody asks in its runs, so it can't use memory-notes.forget, which acts as the user"),
    ("a Tool can't have the name of a Memory's", tool_named("memory-preferences"),
     "Tool/memory-preferences: has the name of the Tool that Memory preferences publishes: use another name"),
    ("nor of a Knowledge's", tool_named("knowledge-policies"),
     "Tool/knowledge-policies: has the name of the Tool that Knowledge policies publishes: use another name"),
    ("nor with the backend of another Memory", tool_named("memory-preferences", {"memory": {"name": "notes"}}),
     "Tool/memory-preferences: has the name of the Tool that Memory preferences publishes: use another name"),
    ("a run of more digits than Python reads", lambda ds: spec(ds, "Tool", "code")["backend"]["codeSandbox"].update(timeout="1" * 5000 + "s"), "stops a run at 30s"),
    ("a Model says how many Orgs can't use it, and not which", lambda ds: (second_org(ds), provider(ds, "in-house")["config"].update(auth="magic")),
     "the model gateway's driver of 2 Orgs can't sign in to in-house (an unknown way)"),
    ("an embedding model needs a grant", lambda ds: spec(ds, "AccessPolicy", "default")["services"].pop("knowledge-base"), "knowledge-base isn't granted"),
]


MAY_READ = ["http://orders.acme.svc:8080/openapi.json", "http://orders.acme.svc.cluster.local/x", "https://orders.acme.svc./x", "http://one.orders.acme.svc/x",
            "https://api.example.com/openapi.json", "https://API.example.com", "https://svc.example.com"]


@pytest.mark.parametrize("url", MAY_READ)
def test_an_org_may_point_to(url):
    assert address_error(url, "acme") is None


MAY_NOT_READ = [
    ("http://orders.birch.svc/x", "outside the Org's namespace"),
    ("http://ORDERS.Birch.SVC.cluster.local./x", "outside the Org's namespace"),
    ("http://acme.birch.svc/x", "outside the Org's namespace"),
    ("http://acme.svc/x", "outside the Org's namespace"),
    ("http://api.ate-system.svc/x", "outside the Org's namespace"),
    ("https://kubernetes.default.svc/api", "outside the Org's namespace"),
    ("http://10-0-0-1.acme.pod.cluster.local/x", "inside the cluster"),
    ("http://metadata.google.internal/x", "inside the cluster or its network"),
    ("http://orders.birch:8080/x", "needs https"),
    ("http://api.example.com/x", "needs https"),
    ("http://orders/x", "full host name"),
    ("http://localhost:8080/x", "full host name"),
    ("http://[::1]/x", "full host name"),
    ("https://169.254.169.254/latest", "is an IP address"),
    ("https://127.1/x", "is an IP address"),
    ("https://0x7f.1/x", "is an IP address"),
    ("https://0x7f.0x1/x", "is an IP address"),
    ("https://2130706433/x", "full host name"),
    ("https://orders.acme.svc@birch.example.com/x", "user name"),
    ("https://api.example.com\\@orders.birch.svc/x", "user name or a backslash"),
    ("https://user:made-up@orders.birch.svc/x", "user name"),
    ("https://orders.birch%2esvc/x", "full host name"),
    ("https://api.example.com:port/x", "isn't an address"),
]


@pytest.mark.parametrize("url,expected", MAY_NOT_READ)
def test_an_org_may_not_point_to(url, expected):
    assert expected in (address_error(url, "acme") or "accepted")


@pytest.mark.parametrize("host", ["orders.acme.svc", "orders.acme.svc.cluster.local", "*.acme.svc"])
def test_internal_egress_may_reach_the_orgs_own_services(host):
    docs = copy.deepcopy(EXAMPLES)
    internal_egress(docs, host)
    assert check_references(docs) == []


def test_an_agent_with_users_may_use_a_tool_that_acts_as_the_agent_if_a_role_may():
    """Such as a vendor's MCP server behind one key, which the schema makes `actsAs: agent`."""
    docs = copy.deepcopy(EXAMPLES)
    grant_tool(docs, "service-agent", "refunds.list_refunds")
    policy(docs)["roles"]["refunds.list_refunds"] = ["support_staff"]
    assert check_references(docs) == []


@pytest.mark.parametrize("change,expected", [r[1:] for r in REFERENCES], ids=[r[0] for r in REFERENCES])
def test_reference_is_reported(change, expected):
    docs = copy.deepcopy(EXAMPLES)
    for d in docs:
        assert check_resource(d, "test") == []   # also applies the defaults, as main() does
    change(docs)
    errors = check_references(docs)
    assert any(expected in e for e in errors), errors


FEATURES = [     # a driver without this feature, what's then refused, and a change that asks for it if the examples don't
    ("akamai-ai-api-manager", "approvals", "not Enforceable: AccessPolicy `approvals`"),
    ("akamai-ai-api-manager", "rate-limits", "not Enforceable: `perUser`"),
    ("akamai-ai-api-manager", "budgets", "not Enforceable: daily budgets"),
    ("akamai-ai-api-manager", "budget-switch", "not Enforceable: a budget's `then`"),
    ("agentgateway", "rate-limits", "`perUser` and `rate` limits, which the gateway's driver can't enforce", lambda ds: agentgateway(ds, counter=True)),
    ("agentgateway", "budgets", "daily budgets, and an Org's `limits.modelTokensPerDay`, which the gateway's driver can't enforce", lambda ds: agentgateway(ds, counter=True)),
    ("akamai-ai-api-manager", "cost-budgets", "not Enforceable: budgets in money", in_money),
    ("akamai-ai-api-manager", "usage", "not Enforceable: reporting what was used", in_money),
    ("akamai-ai-api-manager", "fallback", "can't fall back"),
    ("akamai-ai-api-manager", "openapi", "can't serve an openapi backend"),
    ("agentgateway", "openapi", "can't serve an openapi backend", lambda ds: agentgateway(ds)),
    ("agentgateway", "org-issuers", "its tokens have an issuer of their own, and the shared models gateway", lambda ds: agentgateway(ds, issuer_per_org=True)),
    ("substrate", "suspend", "can't suspend"),
    ("akamai-functions", "code-sessions", "can't keep data for a session"),
    ("akamai-functions", "direct", "the code driver can't check who may use it", lambda ds: direct(spec(ds, "Tool", "code"))),
]


def errors_without(monkeypatch, driver, feature, change=None):
    docs = copy.deepcopy(EXAMPLES)
    if change:
        change(docs)
    for doc in docs:
        assert check_resource(doc, "test") == []
    d = drivers.DRIVERS[driver]
    with monkeypatch.context() as m:
        m.setitem(drivers.DRIVERS, driver, {**d, "features": [f for f in d["features"] if f != feature]})
        return check_references(docs)


@pytest.mark.parametrize("case", FEATURES, ids=[f"{f[0]}:{f[1]}" for f in FEATURES])
def test_what_a_driver_cannot_do_is_refused(monkeypatch, case):
    driver, feature, expected, *change = case
    errors = errors_without(monkeypatch, driver, feature, *change)
    assert any(expected in e for e in errors), errors


# --- every rule has a case that it refuses ---

def place(path):
    """Where a rule is, as a pattern for where its error says it was broken: `spec.rules[].https` is also `spec.rules[0].https`."""
    return re.escape(path).replace(r"\[\]", r"\[\d+\]").replace(re.escape(".<key>"), r"\..+?")


def rules(schema, path):
    out = []
    rules_of(schema, path, out)
    return [(place(where), message) for where, rule, message in out if "oldSelf" not in rule]     # those need the version before: test_apiserver.py


def test_every_rule_of_a_kind_has_a_case():
    errors = {}
    for kind, name, change, _ in CASES:
        errors.setdefault(kind, []).extend(errors_after(kind, name, change))
    without = [f"{k}: {message}" for k, about in KINDS.items()
               for where, message in [(None, m) for _, m in about["root_rules"]] + rules(about["spec"], "spec")
               if not any(re.fullmatch(rf"test {k}/\S+{' ' + where if where else ''}: {re.escape(message)}", e) for e in errors.get(k, []))]
    assert without == [], "add to CASES what each of these must refuse"


def reference_errors():
    complete = copy.deepcopy(EXAMPLES)
    for d in complete:
        check_resource(d, "test")       # applies the defaults
    for _, change, _ in REFERENCES:
        docs = copy.deepcopy(complete)
        change(docs)
        yield check_references(docs)


def test_every_rule_of_a_drivers_settings_has_a_case():
    errors = [e for es in reference_errors() for e in es]
    without = [f"{name}: {message}" for name, d in drivers.DRIVERS.items() for part in ("config", "resource_config") if d.get(part)
               for where, message in rules(d[part], "config") if not any(re.search(rf": {where}: {re.escape(message)}$", e) for e in errors)]
    assert without == [], "add to REFERENCES what each of these must refuse"


def test_every_reference_check_has_a_case(monkeypatch):
    """Each `errors.append` in references.py runs for a case in REFERENCES or FEATURES."""
    source, ran, before = open(references.__file__).read(), set(), sys.gettrace()

    def trace(frame, event, _):
        if frame.f_code.co_filename != references.__file__:
            return None
        if event == "line":
            ran.add(frame.f_lineno)
        return trace
    sys.settrace(trace)
    try:
        for _ in reference_errors():
            pass
        for driver, feature, _, *change in FEATURES:
            errors_without(monkeypatch, driver, feature, *change)
    finally:
        sys.settrace(before)
    appends = [n for n in ast.walk(ast.parse(source)) if isinstance(n, ast.Call) and isinstance(n.func, ast.Attribute) and n.func.attr == "append" and getattr(n.func.value, "id", "") == "errors"]
    assert len(appends) > 50      # they're still written this way
    without = [f"line {n.lineno}: {ast.unparse(n.args[0])}" for n in appends if n.lineno not in ran]
    assert without == [], "add to REFERENCES what each of these must refuse"


def test_every_admission_policy_rule_has_a_case():
    """The cases run in test_apiserver.py, and only with an API server. This sees that each rule's message is expected there. Those of
    controller-openapi.yaml are in Go, since they start from what the driver writes. That test looks for its missing cases itself."""
    tests = ast.parse(open(os.path.join(ROOT, "tests", "schema", "test_apiserver.py")).read())
    expected = [n.value for n in ast.walk(tests) if isinstance(n, ast.Constant) and isinstance(n.value, str) and len(n.value) >= 12]
    in_go = open(os.path.join(ROOT, "src", "controller", "drivers", "gateways", "agentgateway", "cluster", "small_test.go")).read()
    messages = [v["message"] for d in load("policies") if d["kind"] == "ValidatingAdmissionPolicy" for v in d["spec"]["validations"]]
    assert len(messages) >= 14
    assert [m for m in messages if not any(e in m for e in expected) and f'"{m}"' not in in_go] == [], "add to test_apiserver.py what each of these must refuse"


def with_direct_code():
    docs = copy.deepcopy(EXAMPLES)
    one_issuer(docs)      # the code sandbox accepts only one
    direct(spec(docs, "Tool", "code"))
    assert [e for d in docs for e in check_resource(d, "test")] == []
    return docs


def code_on_substrate(**config):
    docs = copy.deepcopy(EXAMPLES)
    one_issuer(docs)
    platform = spec(docs, "Platform", "default")
    platform["providers"]["code-runner"] = {"driver": "substrate", **({"config": {"code": config}} if config else {})}
    assert [e for d in docs for e in check_resource(d, "test")] == []
    return docs


@pytest.mark.parametrize("config", [{}, {"image": "registry.example.com/code@sha256:" + "0" * 64, "cpu": "500m", "memory": "4Gi", "idle": "1m", "retain": "1h"}])
def test_code_may_run_on_substrate(config):
    docs = code_on_substrate(**config)
    assert check_references(docs) == []
    direct(spec(docs, "Tool", "code"))
    assert check_references(docs) == []


def test_one_substrate_may_run_agents_and_code():
    docs = code_on_substrate()
    spec(docs, "Platform", "default")["use"]["sandboxes"] = "code-runner"
    assert check_references(docs) == []


def test_code_may_run_longer_on_substrate():
    docs = code_on_substrate()
    spec(docs, "Tool", "code")["backend"]["codeSandbox"]["timeout"] = "15m"
    assert check_references(docs) == []
    spec(docs, "Tool", "code")["backend"]["codeSandbox"]["timeout"] = "16m"
    assert any("the code driver stops a run at 15m" in e for e in check_references(docs))


@pytest.mark.parametrize("config,expected", [
    ({"image": "registry.example.com/code:latest"}, "config: code.image"),
    ({"memory": "lots"}, "config: code.memory"),
    ({"hosts": ["example.com"]}, "config.code.hosts: unknown field"),       # what code may reach is the Tool's to say
])
def test_substrates_settings_for_code_are_checked(config, expected):
    assert any(expected in e for e in check_references(code_on_substrate(**config)))


@pytest.mark.parametrize("schema", [{"type": "integer"}, {"enum": ["a"]}, {"pattern": "^x$"}, {"minLength": 99}, {"maxLength": 1}, {"type": "array"}, {"format": "made-up", "const": 1}])
def test_a_wrong_setting_is_not_repeated(schema):
    """Somebody could have put a credential there by mistake, and the message goes into logs and a status."""
    (wrong,) = check_config({"type": "object", "properties": {"x": schema}}, {"x": "made-up-secret"}, "config")
    assert wrong.startswith("config: x: ") and "secret" not in wrong


def test_code_goes_through_the_gateway_unless_asked():
    tool = example("Tool", "code")
    assert check_resource(tool, "test") == []
    assert tool["spec"]["backend"]["codeSandbox"]["route"] == "gateway"


def test_code_may_be_reached_directly():
    assert check_references(with_direct_code()) == []


def test_code_reached_directly_needs_no_tool_gateway():
    docs = with_direct_code()
    spec(docs, "Platform", "default")["use"].pop("tools")
    errors = check_references(docs)
    assert not any("Tool/code" in e for e in errors) and any("Tool/orders: the Platform uses no provider for tools" in e for e in errors)


def test_a_sandbox_that_cannot_check_rights_is_not_reached_directly(monkeypatch):
    monkeypatch.setitem(drivers.DRIVERS, "akamai-functions", {**drivers.DRIVERS["akamai-functions"], "features": ["code-sessions"]})
    assert check_references(copy.deepcopy(EXAMPLES)) == []
    assert any("Tool/code: the code driver can't check who may use it" in e for e in check_references(with_direct_code()))


def test_an_orgs_own_code_sandbox_takes_its_own_tokens():
    docs = with_direct_code()
    own_identity(docs)
    platform = spec(docs, "Platform", "default")
    platform["providers"]["acme-code"] = {**platform["providers"]["code-runner"], "url": "https://code.acme.example.com"}
    spec(docs, "Org", "acme")["use"]["code"] = "acme-code"
    assert not any("Tool/code" in e for e in check_references(docs))


def test_a_model_service_may_need_no_credential():
    docs = copy.deepcopy(EXAMPLES)
    provider(docs, "in-house").pop("credential")
    provider(docs, "in-house")["config"] = {"auth": "none"}
    assert check_references(docs) == []


def agentgateway(docs, issuer_per_org=False, counter=False):
    """The Platform's gateways are one agentgateway, for models and tools. With `issuer_per_org`, each Org's tokens have an issuer of their own. With `counter`, its
    copies count together."""
    one_issuer(docs)
    platform = spec(docs, "Platform", "default")
    platform["providers"]["gateway"] = {"driver": "agentgateway", "url": "http://gateway.loopstrata-gateways.svc.cluster.local"}
    if counter:
        platform["providers"]["gateway"]["config"] = {"counter": {"namespace": "loopstrata-counter"}}
    platform["use"].update(models="gateway", tools="gateway")
    if issuer_per_org:
        platform["providers"]["login"]["driver"] = "keycloak"


def test_orgs_with_issuers_of_their_own_may_share_agentgateway():
    docs = copy.deepcopy(EXAMPLES)
    agentgateway(docs, issuer_per_org=True)
    second_org(docs)
    errors = check_references(docs)
    assert not any("gateway accepts only one" in e for e in errors), errors


def test_agentgateway_refuses_what_it_cannot_enforce():
    """acme's policy has limits and budgets, and its in-house model service takes OAuth. agentgateway's driver can't do the last. It does the others only
    with a counter. It can serve acme's openapi Tools."""
    docs = copy.deepcopy(EXAMPLES)
    agentgateway(docs)
    errors = "\n".join(check_references(docs))
    for expected in ("not Enforceable: `perUser` and `rate` limits, which the gateway's driver can't enforce without its setting `counter`", "can't sign in to in-house (oauth)",
                     "not Enforceable: daily budgets, and an Org's `limits.modelTokensPerDay`, which the gateway's driver can't enforce without its setting `counter`"):
        assert expected in errors, errors
    assert "openapi backend" not in errors, errors


def test_with_a_counter_agentgateway_enforces_limits_and_budgets():
    docs = copy.deepcopy(EXAMPLES)
    agentgateway(docs, counter=True)
    policy(docs)["agents"]["service-agent"]["budget"].pop("then", None)
    policy(docs).pop("approvals", None)
    errors = [e for e in check_references(docs) if "Enforceable" in e]
    assert errors == []
    policy(docs)["agents"]["service-agent"]["budget"]["then"] = "qwen3-14b-awq"
    errors = [e for e in check_references(docs) if "Enforceable" in e]
    assert len(errors) == 1 and errors[0].endswith("a budget's `then`, another Model once it's spent, which the gateway's driver can't enforce"), errors


IMAGE = "cr.example.net/agentgateway@sha256:" + "0" * 64


@pytest.mark.parametrize("config,expected", [
    ({"port": 0}, "config: port: is less than 1"), ({"namespace": "Not-A-Name"}, "config: namespace:"), ({"gateway": "x" * 64}, "config: gateway:"),
    ({"region": "eu"}, "config.region: unknown field"),
    ({"counter": {}}, "config: counter:"), ({"counter": {"namespace": "Not-A-Name"}}, "config: counter.namespace:"),
    ({"counter": {"namespace": "loopstrata-counter", "port": 0}}, "config: counter.port:"), ({"counter": {"namespace": "loopstrata-counter", "url": "x"}}, "config.counter.url: unknown field"),
    ({"openapi": {"namespace": "small"}}, "config: openapi:"), ({"openapi": {"image": IMAGE}}, "config: openapi:"),
    ({"openapi": {"namespace": "Not-A-Name", "image": IMAGE}}, "config: openapi.namespace:"),
    ({"openapi": {"namespace": "small", "image": "agentgateway:v1.8.1"}}, "config: openapi.image:"),
    ({"openapi": {"namespace": "small", "image": IMAGE, "toolsPerOrg": 0}}, "config: openapi.toolsPerOrg:"),
])
def test_agentgateways_settings_are_checked(config, expected):
    docs = copy.deepcopy(EXAMPLES)
    agentgateway(docs)
    provider(docs, "gateway")["config"] = config
    assert any(expected in e for e in check_references(docs))


def test_a_gateway_that_cannot_do_oauth_is_refused(monkeypatch):
    akamai = drivers.DRIVERS["akamai-ai-api-manager"]
    monkeypatch.setitem(drivers.DRIVERS, "akamai-ai-api-manager", {**akamai, "signs": ["api-key"]})
    assert any("can't sign in to in-house (oauth)" in e for e in check_references(copy.deepcopy(EXAMPLES)))


def test_a_gateway_signs_in_to_the_model_service(monkeypatch):
    monkeypatch.setitem(drivers.DRIVERS, "anthropic", {**drivers.DRIVERS["anthropic"], "auth": "aws-sigv4"})
    docs = copy.deepcopy(EXAMPLES)
    assert any("can't sign in to anthropic (aws-sigv4)" in e for e in check_references(docs))


@pytest.mark.parametrize("config", [None, {}, {"method": "qa"}, {"method": "laws"}, {"method": "general", "tokens": 1024}, {"tokens": 1024}])
def test_a_knowledges_settings_may_be_left_out(config):
    docs = copy.deepcopy(EXAMPLES)
    policies = spec(docs, "Knowledge", "policies")
    policies.pop("config")
    if config is not None:
        policies["config"] = config
    assert [e for d in docs for e in check_resource(d, "test")] == []
    assert check_references(docs) == []


@pytest.mark.parametrize("gateway,masking", [
    ("ai-gateway", None), ("ai-gateway", {"prompt": "monitor", "types": ["pii"]}), ("ai-gateway", {"answer": "block", "types": ["secret-aws", "id-sg"]}),
    ("mcp-gateway", {"toolResult": "mask", "types": ["pii", "secret"]}),
])
def test_a_gateway_may_mask_personal_data(gateway, masking):
    docs = copy.deepcopy(EXAMPLES)
    config = provider(docs, gateway)["config"]
    config.pop("masking", None)
    if masking:
        config["masking"] = masking
    assert [e for d in docs for e in check_resource(d, "test")] == []
    assert check_references(docs) == []


def test_any_opentelemetry_store_takes_traces():
    docs = load("tests", "fixtures", "smallest")
    spec(docs, "Org", "acme")["traces"] = {"driver": "otlp", "url": "https://traces.example.com/v1/traces", "credential": {"name": "tracing"},
                                           "config": {"headers": {"x-project": "acme"}}}
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []


def test_an_org_may_keep_its_history_in_a_bucket_of_its_own():
    docs = copy.deepcopy(EXAMPLES)
    platform = spec(docs, "Platform", "default")
    platform["providers"]["acme-conversations"] = {**platform["providers"]["conversations"], "url": "https://storage.acme.example.com/conversations"}
    platform["use"].pop("history")
    spec(docs, "Org", "acme")["use"]["history"] = "acme-conversations"
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []


def test_an_org_may_keep_its_memories_in_a_bucket_of_its_own():
    docs = copy.deepcopy(EXAMPLES)
    platform = spec(docs, "Platform", "default")
    platform["providers"]["acme-memories"] = {**platform["providers"]["memories"], "url": "https://storage.acme.example.com/memories"}
    platform["use"].pop("memory")
    spec(docs, "Org", "acme")["use"]["memory"] = "acme-memories"
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []


def test_an_org_may_go_without_an_audit_record():
    docs = copy.deepcopy(EXAMPLES)
    spec(docs, "Org", "acme").pop("audit")
    spec(docs, "Platform", "default")["use"].pop("audit")
    assert check_references(docs) == []


def test_an_org_may_keep_its_audit_record_in_a_bucket_of_its_own():
    docs = copy.deepcopy(EXAMPLES)
    spec(docs, "Platform", "default")["use"]["audit"] = "conversations"
    spec(docs, "Org", "acme")["use"]["audit"] = "audit-records"
    spec(docs, "Org", "acme")["audit"] = {"record": "conversations", "readers": ["auditor"]}
    assert [e for d in docs for e in check_resource(d, "test")] == []
    assert check_references(docs) == []


def test_a_service_needs_no_history():
    docs = copy.deepcopy(EXAMPLES)
    spec(docs, "Platform", "default")["use"].pop("history")
    assert not any("Agent/service-agent" in e for e in check_references(docs))


def test_a_run_is_tried_once_unless_asked():
    agent = example("Agent", "task-agent")
    assert check_resource(agent, "test") == []
    assert (agent["spec"]["task"]["attempts"], agent["spec"]["task"]["timeout"]) == (1, "1h")


@pytest.mark.parametrize("budget", [{"costPerMonth": 500}, {"costPerMonth": 500, "then": "qwen3-14b-awq"}, {"modelTokensPerDay": 1000}, {"modelTokensPerDay": 1000, "costPerMonth": 500, "warnAt": 80}])
def test_a_budget_may_be_in_money_tokens_or_both(budget):
    docs = copy.deepcopy(EXAMPLES)
    in_money(docs)
    spec(docs, "Model", "qwen3-14b-awq")["price"] = {"input": 0, "output": 0}      # free, and said to be
    policy(docs)["agents"]["service-agent"]["budget"] = budget
    policy(docs)["services"]["eval-runner"]["budget"] = {"costPerMonth": 50}
    assert [e for d in docs for e in check_resource(d, "test")] == []
    assert check_references(docs) == []


def test_a_budget_may_fall_back_to_a_sets_model():
    docs = copy.deepcopy(EXAMPLES)
    spec(docs, "AccessPolicy", "default")["agents"]["first-stage"]["budget"] = {"modelTokensPerDay": 1, "then": "claude-sonnet-5-5"}
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []


def test_orgs_can_share_a_trace_store_that_keeps_them_apart(monkeypatch):
    """No driver has org-projects yet. One issuer, so that the second Org can use the Platform's gateways."""
    docs = copy.deepcopy(EXAMPLES)
    one_issuer(docs)
    second_org(docs, traces=SAME_KEY)
    monkeypatch.setitem(drivers.DRIVERS, "langfuse", {**drivers.DRIVERS["langfuse"], "features": ["org-projects"]})
    assert check_references(docs) == []


def test_every_part_has_a_driver_and_every_driver_a_place(catalogue_only):
    parts = [p for ps, _ in drivers.MODULES.values() for p in ps]
    assert sorted(parts) == sorted([*model.PARTS, "traces", "model-api", "evals"])            # each part belongs to one module
    assert all(drivers.CATALOGUE[m] for m in drivers.MODULES)
    assert set(drivers.DRIVERS) == {n for found in drivers.CATALOGUE.values() for n in found}


def test_a_driver_only_has_features_of_its_module():
    for m, found in drivers.CATALOGUE.items():
        for n, d in found.items():
            for f in d["features"]:
                assert set(drivers.FEATURES[f][0].split(", ")) & set(d["parts"]), (m, n, f)


def test_a_provider_in_two_modules_is_one_driver():
    assert set(drivers.CATALOGUE["code"]["substrate"]["parts"]) == {"code"}
    assert set(drivers.DRIVERS["substrate"]["parts"]) == {"code", "sandboxes"}
    assert set(drivers.DRIVERS["substrate"]["features"]) == {"suspend", "code-sessions", "direct"}


@pytest.mark.parametrize("change,expected", [({"url": True}, "disagree on url"), ({"config": drivers.CATALOGUE["code"]["substrate"]["config"]}, "two modules describe config.code"),
                                             ({"longest": "1h"}, "two modules describe longest")])
def test_two_modules_may_not_disagree_about_a_driver(change, expected):
    with pytest.raises(ValueError, match=expected):
        drivers.joined("substrate", drivers.CATALOGUE["code"]["substrate"], {**drivers.CATALOGUE["sandboxes"]["substrate"], **change})


def test_the_smallest_setup():
    """One agent: no tools, knowledge, traces or state."""
    docs = load("tests", "fixtures", "smallest")
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []
    assert len(docs) == 5


@pytest.mark.parametrize("part", ["identity", "models", "tools", "knowledge", "code", "history", "audit", "memory", "state"])
def test_a_provider_used_for_the_wrong_part_is_reported(part):
    docs = copy.deepcopy(EXAMPLES)
    for d in docs:
        assert check_resource(d, "test") == []
    spec(docs, "Platform", "default")["use"][part] = "anthropic"
    assert any(f"can't be used for {part}" in e for e in check_references(docs))


def test_the_websites_example_is_checked():
    """Its tags are taken out first, so a change to the page's markup can't hide it from the check."""
    assert [d["kind"] for where, d in resources_in_docs() if where == os.path.join("site", "index.html")] == ["Loop"]
