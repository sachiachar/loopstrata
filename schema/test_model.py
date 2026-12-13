"""Each rule rejects what it should. Run: uv run --no-project --with pyyaml,jsonschema,cel-python,pytest pytest schema"""
import copy
import glob
import os

import pytest
import yaml

import drivers
from generate import ROOT, check_references, check_resource, revision_hash



def load(*folder):
    return [d for f in sorted(glob.glob(os.path.join(ROOT, *folder, "*.yaml"))) for d in yaml.safe_load_all(open(f)) if d]


def key(d):
    return d["kind"], d["metadata"].get("namespace"), d["metadata"]["name"]


# The examples, with the fixtures' agents, Evals and Loop, and an AccessPolicy that grants what they need.
FIXTURES = load("schema", "fixtures")
EXAMPLES = [d for d in load("examples", "acme") if key(d) not in {key(f) for f in FIXTURES}] + FIXTURES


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
    ("Org", "acme", lambda d: d["spec"].update(roles=[]), "should be non-empty"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"][0].update(http={"hosts": ["x.example.com"]}),
     "exactly one of https and http"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"][0]["https"].update(hosts=["*.example.com"]),
     "no wildcard host"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"].append({"http": {"hosts": ["x.example.com"]}}),
     "plain http only"),
    ("EgressProfile", "git-github", lambda d: d["spec"]["rules"].append({"https": {"hosts": ["orders.acme.svc"]}}),
     "inside the cluster only"),
    ("Model", "claude-haiku-4-5", lambda d: d["spec"].update(fallback="qwen3-14b-awq"), "fallback: unknown field"),
    ("Tool", "orders", lambda d: d["spec"]["backend"].update(mcp={"url": "https://x.example.com/mcp"}),
     "exactly one of openapi, mcp"),
    ("Tool", "orders", lambda d: d["metadata"].update(name="orders.v2"), "no dots"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update({"bad.name": {"effect": "read"}}), "operation names are"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update(cancel_order={}), "'effect' is a required property"),
    ("Tool", "refunds", lambda d: d["spec"]["operations"]["reverse_refund"].update(undo="unflag_refund"), "only a reversible operation"),
    ("Tool", "refunds", lambda d: d["spec"]["operations"]["flag_refund"].update(undo="nothing"), "undo names an operation"),
    ("Tool", "orders", lambda d: d["spec"]["operations"].update({"a" * 60: {"effect": "read"}}), "at most 64 characters"),
    ("Tool", "orders", lambda d: d["spec"]["backend"]["openapi"].update(credential={"secret": {"name": "s", "key": "k"}}),
     "needs actsAs: agent"),
    ("Knowledge", "policies", lambda d: d["metadata"].update(name="k" * 47), "at most 64 characters"),
    ("Knowledge", "policies", lambda d: d["spec"].update(refresh="1m"), "at least 5m"),
    ("Knowledge", "policies", lambda d: d["spec"]["sources"][0].update(bucket={"url": "https://b.example.com/k", "credential": {"name": "s"}}),
     "exactly one of git and bucket"),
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
    ("Agent", "service-agent", lambda d: d["spec"].update(image="registry.example.com/agent:latest"), "does not match"),
    ("Agent", "service-agent", lambda d: d["metadata"].update(name="a" * 31), "at most 30 characters"),
    ("Agent", "service-agent", lambda d: d["metadata"].update(name="a--b"), "without '--'"),
    ("Agent", "service-agent", lambda d: d["spec"].update(egres=["acme-agent"]), "egres: unknown field"),
    ("Agent", "task-agent", lambda d: d["spec"].update(replicas=2), "replicas is for service"),
    ("Agent", "scheduled-agent", lambda d: d["spec"]["task"].update(input={"day": {}}), "a cron run has no input"),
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
]


@pytest.mark.parametrize("kind,name,change,expected", CASES, ids=[f"{c[0]}:{c[3]}" for c in CASES])
def test_rule_rejects(kind, name, change, expected):
    errors = errors_after(kind, name, change)
    assert any(expected in e for e in errors), errors


def test_only_some_changes_make_a_revision():
    agent = example("Agent", "service-agent")["spec"]
    before = revision_hash(agent)
    assert revision_hash({**agent, "replicas": 3, "needs": {}}) == before
    assert revision_hash({k: v for k, v in agent.items() if k != "port"}) == before     # 8080 is the default
    assert revision_hash({**agent, "settings": {"model": "qwen3-14b-awq"}}) != before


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
    assert any("no Tool or Knowledge publishes" in e for e in errors)
    assert any("role manager" in e for e in errors)


def test_longest_names_fit_an_identity_client():
    assert len(f"agent-{'a' * 25}--{'b' * 30}") == 63


def spec(docs, kind, name):
    return next(d["spec"] for d in docs if d["kind"] == kind and d["metadata"]["name"] == name)


def provider(docs, name):
    return spec(docs, "Platform", "default")["providers"][name]


def own_identity(docs):
    spec(docs, "Platform", "default")["providers"]["acme-login"] = {"driver": "casdoor", "url": "https://login.acme.example.com"}
    spec(docs, "Org", "acme")["use"] = {"identity": "acme-login"}


def irreversible_set(docs):
    policy = spec(docs, "AccessPolicy", "default")
    policy["sets"]["refund-reading"]["tools"].append("refunds.reverse_refund")
    policy["agents"]["second-stage"].update(sets=["refund-reading"], tools=[])


def embeddings(docs):
    for m in ("claude-sonnet-5-5", "qwen3-14b-awq"):
        spec(docs, "Model", m)["api"] = "openai-embeddings"


def otlp(docs):
    provider(docs, "tracing")["driver"] = "otlp"


def second_org(docs):
    docs.append({"kind": "Org", "metadata": {"name": "globex"}, "spec": {"roles": ["user"]}})


REFERENCES = [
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
    ("a stage has no schedule", lambda ds: spec(ds, "Loop", "example-loop")["stages"][0].update(agent="scheduled-agent"), "without a schedule"),
    ("a driver is installed", lambda ds: provider(ds, "tracing").update(driver="nothing"), "no driver named nothing"),
    ("a driver checks its settings", lambda ds: provider(ds, "ai-gateway")["config"].update(projet="x"), "projet: unknown field"),
    ("a driver needs its settings", lambda ds: provider(ds, "ai-gateway")["config"].pop("project"), "'project' is a required property"),
    ("a driver needs its url", lambda ds: provider(ds, "knowledge-base").pop("url"), "driver ragflow needs a url"),
    ("oauth needs a credential", lambda ds: provider(ds, "in-house").pop("credential"),
     "provider in-house: needs a credential, a Secret with client-id + client-secret or client-id + username + password"),
    ("a fixed key needs a credential", lambda ds: provider(ds, "anthropic").pop("credential"), "needs a credential, a Secret with api-key"),
    ("oauth needs a tokenUrl", lambda ds: provider(ds, "in-house")["config"].pop("tokenUrl"), "auth: oauth needs a tokenUrl"),
    ("a tokenUrl is https", lambda ds: provider(ds, "in-house")["config"].update(tokenUrl="http://login.example.com/token"), "tokenUrl is https"),
    ("a way to sign in is known", lambda ds: provider(ds, "in-house")["config"].update(auth="magic"), "is not one of"),
    ("a provider fits its use", lambda ds: spec(ds, "Platform", "default")["use"].update(traces="knowledge-base"), "can't be used for traces"),
    ("an Org uses the Platform's providers", lambda ds: spec(ds, "Org", "acme").update(use={"tools": "own"}), "Org/acme: use.tools: own is not one"),
    ("a shared gateway and an Org's own identity provider", own_identity, "accepts only the Platform's tokens"),
    ("a fallback is called in the same format", lambda ds: spec(ds, "Model", "qwen3-14b-awq").update(api="anthropic-messages"), "different formats"),
    ("an embedding model has no fallback", embeddings, "vectors can't be compared"),
    ("a fallback needs a grant", lambda ds: spec(ds, "AccessPolicy", "default")["agents"]["session-agent"].update(models=["claude-sonnet-5-5"]),
     "Agent/session-agent: not Granted: qwen3-14b-awq"),
    ("a Model's provider serves models", lambda ds: spec(ds, "Model", "qwen3-14b-awq").update(provider="tracing"), "doesn't serve models"),
    ("Tools need a gateway", lambda ds: spec(ds, "Platform", "default")["use"].pop("tools"), "Tool/orders: the Platform uses no provider for tools"),
    ("Knowledge needs a knowledge base", lambda ds: spec(ds, "Platform", "default")["use"].pop("knowledge"), "no provider for knowledge"),
    ("a code sandbox needs a provider", lambda ds: spec(ds, "Platform", "default")["use"].pop("code"), "no provider for code"),
    ("METIS reads only some trace stores", otlp, "Eval/metis-eval: its driver, metis, can't read traces from tracing"),
    ("Orgs don't share a trace store that can't keep them apart", lambda ds: (otlp(ds), second_org(ds)), "Org/globex: shares tracing"),
    ("conversations need traces", lambda ds: spec(ds, "Platform", "default")["use"].pop("traces"), "no provider for traces"),
    ("a code driver has a longest run", lambda ds: spec(ds, "Tool", "code")["backend"]["codeSandbox"].update(timeout="60s"), "stops a run at 30s"),
    ("a Knowledge's settings are its driver's", lambda ds: spec(ds, "Knowledge", "policies")["config"].update(method="semantic"), "is not one of"),
    ("an embedding model embeds", lambda ds: spec(ds, "Knowledge", "policies").update(embeddingModel="qwen3-14b-awq"), "is not an embedding Model"),
    ("an embedding model needs a grant", lambda ds: spec(ds, "AccessPolicy", "default")["services"].pop("knowledge-base"), "knowledge-base isn't granted"),
]


@pytest.mark.parametrize("change,expected", [r[1:] for r in REFERENCES], ids=[r[0] for r in REFERENCES])
def test_reference_is_reported(change, expected):
    docs = copy.deepcopy(EXAMPLES)
    for d in docs:
        assert check_resource(d, "test") == []   # also applies the defaults, as main() does
    change(docs)
    errors = check_references(docs)
    assert any(expected in e for e in errors), errors


@pytest.mark.parametrize("driver,feature,expected", [
    ("akamai-ai-api-manager", "approvals", "not Enforceable: AccessPolicy `approvals`"),
    ("akamai-ai-api-manager", "rate-limits", "not Enforceable: `perUser`"),
    ("akamai-ai-api-manager", "budgets", "not Enforceable: daily budgets"),
    ("akamai-ai-api-manager", "fallback", "can't fall back"),
    ("akamai-ai-api-manager", "openapi", "can't serve an openapi backend"),
    ("substrate", "suspend", "can't suspend"),
    ("akamai-functions", "code-sessions", "can't keep data for a session"),
])
def test_what_a_driver_cannot_do_is_refused(monkeypatch, driver, feature, expected):
    d = drivers.DRIVERS[driver]
    monkeypatch.setitem(drivers.DRIVERS, driver, {**d, "features": [f for f in d["features"] if f != feature]})
    docs = copy.deepcopy(EXAMPLES)
    for doc in docs:
        assert check_resource(doc, "test") == []
    errors = check_references(docs)
    assert any(expected in e for e in errors), errors


def test_a_model_service_may_need_no_credential():
    docs = copy.deepcopy(EXAMPLES)
    provider(docs, "in-house").pop("credential")
    provider(docs, "in-house")["config"] = {"auth": "none"}
    assert check_references(docs) == []


def test_a_gateway_that_cannot_do_oauth_is_refused(monkeypatch):
    akamai = drivers.DRIVERS["akamai-ai-api-manager"]
    monkeypatch.setitem(drivers.DRIVERS, "akamai-ai-api-manager", {**akamai, "signs": ["api-key"]})
    assert any("can't sign in to in-house (oauth)" in e for e in check_references(copy.deepcopy(EXAMPLES)))


def test_a_gateway_signs_in_to_the_model_service(monkeypatch):
    monkeypatch.setitem(drivers.DRIVERS, "anthropic", {**drivers.DRIVERS["anthropic"], "auth": "aws-sigv4"})
    docs = copy.deepcopy(EXAMPLES)
    assert any("can't sign in to anthropic (aws-sigv4)" in e for e in check_references(docs))


def test_any_opentelemetry_store_takes_traces():
    docs = load("schema", "fixtures", "smallest")
    platform = docs[0]["spec"]
    platform["providers"]["tracing"] = {"driver": "otlp", "url": "https://traces.example.com/v1/traces", "credential": {"name": "tracing"},
                                        "config": {"headers": {"x-project": "acme"}}}
    platform["use"]["traces"] = "tracing"
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []


def test_a_budget_may_fall_back_to_a_sets_model():
    docs = copy.deepcopy(EXAMPLES)
    spec(docs, "AccessPolicy", "default")["agents"]["first-stage"]["budget"] = {"modelTokensPerDay": 1, "then": "claude-sonnet-5-5"}
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []


def test_the_smallest_setup():
    """One agent: no tools, knowledge, traces or state."""
    docs = load("schema", "fixtures", "smallest")
    assert [e for d in docs for e in check_resource(d, "test")] + check_references(docs) == []
    assert len(docs) == 5


@pytest.mark.parametrize("part", ["identity", "models", "tools", "knowledge", "traces", "code", "state"])
def test_a_provider_used_for_the_wrong_part_is_reported(part):
    docs = copy.deepcopy(EXAMPLES)
    for d in docs:
        assert check_resource(d, "test") == []
    spec(docs, "Platform", "default")["use"][part] = "anthropic"
    assert any(f"can't be used for {part}" in e for e in check_references(docs))
