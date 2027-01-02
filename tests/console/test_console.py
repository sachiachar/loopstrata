"""The console against the simulator. Run: uv run pytest tests/console"""
import copy
import json
import pathlib
import shutil
import subprocess

import pytest
import yaml

import checks
import drivers
from fastapi.testclient import TestClient
from repo import key
from serve import make


class Platform:
    def __init__(self, folder):
        self.app = make(str(folder))
        self.client = TestClient(self.app, headers={"X-Console": "1"})
        route = next(r for r in self.app.routes if getattr(r, "path", "") == "/api/people")
        self.console = next(c.cell_contents for r in self.app.routes if getattr(r, "path", "") == "/api/sign-in" for c in r.endpoint.__closure__ if hasattr(c.cell_contents, "cluster"))
        self.sim = self.console.cluster
        assert route

    def as_(self, person):
        assert self.client.post("/api/sign-in", json={"person": person}).status_code == 200
        return self

    def get(self, path, status=200, **kw):
        r = self.client.get("/api" + path, **kw)
        assert r.status_code == status, r.text
        return r.json()

    def post(self, path, body=None, status=200):
        r = self.client.post("/api" + path, json=body or {})
        assert r.status_code == status, r.text
        return r.json()

    def later(self, seconds=60):
        for _ in range(seconds):
            self.sim.offset += 1
            self.sim.reconcile()
        return self

    def state(self, name):
        return self.get(f"/agents/acme/{name}")["explain"]["state"]

    def spec(self, name):
        return next(d for d in self.console.repo.tree().docs() if key(d) == ("Agent", "acme", name))


@pytest.fixture
def p(tmp_path):
    return Platform(tmp_path)


def new_agent(**spec):
    return {"apiVersion": "loopstrata.org/v1alpha1", "kind": "Agent", "metadata": {"name": "returns-helper", "namespace": "acme"},
            "spec": {"archetype": "service", "image": "registry.example.com/agent@sha256:" + "a" * 64,
                     "needs": {"tools": ["orders.get_order_status"], "models": ["claude-haiku-4-5"]}, "evals": [{"name": "cases-eval", "blocks": True}], **spec}}


def statuses_fit(p):
    return [e for o in p.sim.objects.values() for e in checks.check_status({**o["doc"], "status": o["status"]})]


def test_it_starts_healthy(p):
    p.as_("ana")
    home = p.get("/home")
    assert (home["needs"], home["waits"], home["now"]) == ([], [], [])
    assert home["agents"] == home["live"] == 6
    a = p.get("/agents/acme/service-agent")
    assert a["status"]["revisions"]["current"]["number"] == 2 and a["status"]["revisions"]["history"][0]["ready"]
    assert [c["revision"] for c in a["commits"]] == [2, 1]
    assert statuses_fit(p) == []


def test_a_new_agent_crosses_both_owners(p):
    p.as_("ana")
    body = {"edits": [{"doc": new_agent(), "new": True}], "usedBy": ["customer"]}
    d = p.post("/drafts", body)
    assert d["errors"] == [] and d["warnings"] == [] and d["missing"] == ["orders.get_order_status", "claude-haiku-4-5"]
    assert [c["owner"] for c in d["changes"]] == ["agent's team", "security owner"]
    p.post("/changes", body, status=400)                                        # it says nothing about why
    agent, rights = p.post("/changes", {**body, "title": "Add returns-helper", "reason": "Customers ask where their return is."})
    assert agent["may"]["merge"] and not rights["may"]["merge"] and rights["related"][0]["id"] == agent["id"]
    p.post(f"/changes/{rights['id']}/merge", status=403)

    p.post(f"/changes/{agent['id']}/merge")                                     # in either order: the agent waits
    p.later()
    a = p.get("/agents/acme/returns-helper")
    assert a["explain"]["state"] == "waiting" and a["explain"]["action"] == {"text": "See the request", "change": rights["id"]}
    assert statuses_fit(p) == []

    p.as_("sam")
    assert [n["change"] for n in p.get("/home")["needs"]] == [rights["id"]]
    assert "returns-helper may use orders.get_order_status (read), for customer." in [e["text"] for e in p.get(f"/changes/{rights['id']}")["effect"]]
    (f,) = p.get(f"/changes/{rights['id']}")["files"]
    assert not [x for x in f["diff"].splitlines() if x.startswith("-")]                # only what's new, whatever the file's layout
    p.post(f"/changes/{rights['id']}/merge")
    assert p.state("returns-helper") == "releasing"
    p.later()
    assert p.state("returns-helper") == "live" and p.get("/changes") == []
    text = p.console.repo.tree().text(("AccessPolicy", "acme", "default"))
    assert "perUser: { requestsPerMinute: 20, modelTokensPerDay: 1000000 }" in text and text.count("returns-helper") == 1


def test_a_failed_gate_leaves_the_old_revision_serving(p):
    p.as_("ana").post("/simulation", {"fault": "gate", "target": "acme/service-agent", "on": True})
    doc = copy.deepcopy(p.spec("service-agent"))
    good = copy.deepcopy(doc)
    doc["spec"]["settings"]["instructions"] = "new.md"
    (c,) = p.post("/changes", {"edits": [{"doc": doc}], "title": "New prompt", "reason": "Shorter answers."})
    assert c["effect"][0]["text"] == "Makes a new revision of service-agent, which must pass cases-eval before anyone uses it."
    p.post(f"/changes/{c['id']}/merge")
    p.later()
    a = p.get("/agents/acme/service-agent")
    assert a["explain"]["title"] == "v3 didn't pass its Evals" and "v2 is still serving" in a["explain"]["detail"]
    assert a["status"]["revisions"]["current"]["number"] == 2 and [s["status"] for s in a["steps"]] == ["True"] * 4 + ["False", "False"]
    assert p.get("/home")["needs"][0]["agent"]["name"] == "service-agent"

    (c,) = p.post("/changes", {"edits": [{"doc": good}], "title": "Back to the old prompt", "reason": "v3 fails."})
    p.post(f"/changes/{c['id']}/merge")
    assert p.state("service-agent") == "live"
    assert statuses_fit(p) == []


def test_going_back_skips_the_evals(p):
    p.as_("ana").post("/simulation", {"fault": "gate", "target": "acme/service-agent", "on": True})      # the gate would fail
    first = p.console.repo.history(("Agent", "acme", "service-agent"))[-1]["doc"]
    (c,) = p.post("/changes", {"edits": [{"doc": first}], "title": "Back to 1.0", "reason": "1.1 is slow."})
    assert "Goes back to v1" in c["effect"][0]["text"]
    p.post(f"/changes/{c['id']}/merge")
    p.later(3)
    r = p.get("/agents/acme/service-agent")["status"]["revisions"]
    assert r["current"]["number"] == 1 and r["current"]["returned"] and [x["number"] for x in r["history"]] == [2]
    assert statuses_fit(p) == []


def test_a_change_that_makes_no_revision_says_so(p):
    doc = copy.deepcopy(p.as_("ana").spec("service-agent"))
    doc["spec"]["replicas"] = 3
    d = p.post("/drafts", {"edits": [{"doc": doc}]})
    assert d["changes"][0]["effect"][0]["text"].startswith("Applies to the running service-agent in place: replicas.")


def test_one_provider_is_one_incident(p):
    p.as_("priya").post("/simulation", {"fault": "provider", "target": "anthropic", "on": True})
    home = p.get("/home")
    assert [n["title"] for n in home["needs"]] == ["anthropic isn't answering"] and home["now"] == []
    assert p.state("service-agent") == "failing"
    session = p.get("/agents/acme/session-agent")["explain"]
    assert session["state"] == "degraded" and "claude-sonnet-5-5 falls back to qwen3-14b-awq." in session["detail"]
    assert [n["kind"] for n in p.as_("ana").get("/home")["now"]] == ["Provider"]
    assert statuses_fit(p) == []


def test_a_failed_release_does_not_hide_an_outage(p):
    p.as_("ana").post("/simulation", {"fault": "gate", "target": "acme/service-agent", "on": True})
    doc = copy.deepcopy(p.spec("service-agent"))
    images = p.get("/catalogue/acme")["images"]
    doc["spec"]["image"] = next(f"{i['repository']}@{i['digest']}" for i in images if i["tag"] == "1.2")
    (c,) = p.post("/changes", {"edits": [{"doc": doc}], "title": "Image 1.2", "reason": "Faster."})
    p.post(f"/changes/{c['id']}/merge")
    p.later()
    a = p.get("/agents/acme/service-agent")
    assert a["explain"]["detail"] == "v2 is still serving, so users aren't affected."
    assert a["servingImage"].endswith(":1.1") and a["image"].endswith(":1.2")
    p.post("/simulation", {"fault": "provider", "target": "anthropic", "on": True})
    assert p.get("/agents/acme/service-agent")["explain"]["detail"] == "v2 is still serving, but anthropic isn't answering."


def test_the_code_sandbox_counts_as_a_dependency(p):
    p.as_("priya").post("/simulation", {"fault": "provider", "target": "code-runner", "on": True})
    assert [a["name"] for x in p.get("/platform")["providers"] if x["name"] == "code-runner" for a in x["agents"]] == ["session-agent"]
    assert p.get("/agents/acme/session-agent")["explain"]["detail"] == "Affects code.run. "


def test_code_reached_directly_does_not_need_the_tool_gateway(p):
    objects = p.console.cluster.objects
    objects[("Tool", "acme", "code")]["doc"]["spec"]["backend"]["codeSandbox"]["route"] = "direct"
    uses = {what: n for n, what, _ in p.console.providers_of("acme", {"needs": {"tools": ["code.run"]}})}
    assert uses == {"sign-in": "login", "every model call": "ai-gateway", "code.run": "code-runner"}
    both = [what for _, what, _ in p.console.providers_of("acme", {"needs": {"tools": ["code.run", "orders.get_order_status"]}})]
    assert "every tool call, except code.run" in both


def test_a_memory_is_a_tool_with_a_store_behind_it(p):
    p.as_("priya")
    assert p.get("/resources/Memory/acme/preferences")["conditions"][-1]["status"] == "True"
    ops = {t["name"]: t for t in p.get("/catalogue/acme")["tools"] if t["tool"] == "memory-preferences"}
    assert {o.split(".")[1]: t["effect"] for o, t in ops.items()} == {"recall": "read", "remember": "reversible", "forget": "irreversible"}
    assert {t["actsAs"] for t in ops.values()} == {"user"}
    p.post("/simulation", {"fault": "provider", "target": "memories", "on": True})
    assert [a["name"] for x in p.get("/platform")["providers"] if x["name"] == "memories" for a in x["agents"]] == ["session-agent"]
    assert statuses_fit(p) == []


def test_a_hold_shows_who_and_why(p):
    p.as_("ana").post("/simulation", {"fault": "hold", "target": "acme/first-stage", "on": True})
    e = p.get("/agents/acme/first-stage")["explain"]
    assert e["state"] == "stopped" and e["title"] == "Stopped by ana@example.com"
    assert p.sim.objects[("Loop", "acme", "example-loop")]["status"]["heldBy"] == ["first-stage-stopped"]
    assert statuses_fit(p) == []
    p.post("/simulation", {"fault": "hold", "target": "acme/first-stage", "on": False})
    assert p.state("first-stage") == "live"


@pytest.mark.parametrize("role,agent,operation,yes,because", [
    ("customer", "service-agent", "orders.get_order_status", True, None),
    ("customer", "service-agent", "orders.issue_refund", False, "orders.issue_refund may be used by only support_staff, not customer."),
    ("customer", "session-agent", "orders.get_order_status", False, "session-agent is open to only support_staff, not customer."),
    ("support_staff", "service-agent", "code.run", False, "service-agent isn’t granted code.run."),
    ("", "second-stage", "refunds.reverse_refund", True, None),
    ("", "first-stage", "refunds.list_refunds", True, None),
    ("", "service-agent", "orders.get_order_status", False, "service-agent only answers people."),
])
def test_who_can_do_what(p, role, agent, operation, yes, because):
    r = p.as_("sam").get("/access/acme/ask", params={"role": role, "agent": agent, "operation": operation})
    assert r["yes"] == yes
    assert because is None or because in [c["text"] for c in r["checks"] if not c["ok"]]


def test_the_console_gives_nobody_more_than_their_role(p):
    tree = p.console.repo.tree()
    tree.put({"apiVersion": "loopstrata.org/v1alpha1", "kind": "Org", "metadata": {"name": "globex"}, "spec": {"roles": ["user"]}})
    p.console.repo.seed(tree, "Add Globex", {"name": "x", "email": "x@example.com"})
    p.sim.sync(tree.docs())
    other = new_agent()
    other["metadata"]["namespace"] = "globex"
    p.as_("ana")
    assert [o["name"] for o in p.get("/me")["orgs"]] == ["acme"]
    p.get("/resources/Org/-/globex", status=404)
    p.get("/catalogue/globex", status=404)
    p.post("/drafts", {"edits": [{"doc": other}]}, status=403)
    assert [o["name"] for o in p.as_("sam").get("/me")["orgs"]] == ["acme", "globex"]
    # A security owner may not approve rights they asked for.
    policy = p.get("/resources/AccessPolicy/acme/default")["yaml"].replace("orders.issue_refund: [support_staff]", "orders.issue_refund: [support_staff, customer]")
    (c,) = p.post("/changes", {"edits": [{"yaml": policy}], "title": "Refunds for all", "reason": "test"})
    assert c["effect"][0] == {"level": "high", "text": "People with the role customer may use orders.issue_refund (irreversible), through any agent granted it."}
    assert c["may"]["why"] == "Nobody approves rights they asked for."
    p.post(f"/changes/{c['id']}/merge", status=403)


def test_yaml_is_checked_as_it_is_typed(p):
    p.as_("ana")
    text = p.get("/resources/Agent/acme/service-agent")["yaml"]
    assert p.post("/drafts", {"edits": [{"yaml": text}]}) == {"errors": [], "warnings": [], "missing": [], "changes": []}
    assert "Line" in p.post("/drafts", {"edits": [{"yaml": "a: [1"}]})["errors"][0]
    assert "idle is for session agents" in p.post("/drafts", {"edits": [{"yaml": text + "  idle: 5m\n"}]})["errors"][0]
    hold = "apiVersion: loopstrata.org/v1alpha1\nkind: Hold\nmetadata: { name: x, namespace: acme }\nspec: { org: true, reason: x, by: x }\n"
    assert p.post("/drafts", {"edits": [{"yaml": hold}]})["errors"] == ["A Hold isn't kept in git."]
    last = len(text.rstrip("\n").split("\n"))
    for more, why in (("spec: {}\n", f"Line {last + 1}: the same field twice"), ("x: &a [1]\ny: *a\n", f"Line {last + 2}: an alias (*). Write the value out")):
        assert p.post("/drafts", {"edits": [{"yaml": text.rstrip("\n") + "\n" + more}]})["errors"] == [why]


def test_changes_to_the_same_lines_conflict(p):
    p.as_("ana")
    made = []
    for n in (2, 3):
        doc = copy.deepcopy(p.spec("service-agent"))
        doc["spec"]["replicas"] = n
        made += p.post("/changes", {"edits": [{"doc": doc}], "title": f"{n} replicas", "reason": "Load."})
    p.post(f"/changes/{made[0]['id']}/merge")
    assert "same thing" in p.get(f"/changes/{made[1]['id']}")["conflict"]
    p.post(f"/changes/{made[1]['id']}/merge", status=409)
    p.post(f"/changes/{made[1]['id']}/close")
    assert p.get("/changes") == []


def test_only_this_machine_and_only_the_console_write(p):
    assert p.client.get("/api/home", headers={"Host": "evil.example.com"}).status_code == 403
    assert p.client.post("/api/sign-in", json={"person": "ana"}, headers={"X-Console": "0"}).status_code == 403
    p.client.cookies.clear()
    assert p.client.get("/api/home").status_code == 401


def test_every_resource_can_be_read(p):
    p.as_("priya")
    for r in p.get("/resources"):
        got = p.get(f"/resources/{r['kind']}/{r['org'] or '-'}/{r['name']}")
        assert yaml.safe_load(got["yaml"])["kind"] == r["kind"] and got["fields"]


# --- setting up from nothing ---

API = "loopstrata.org/v1alpha1"
PLATFORM = {"apiVersion": API, "kind": "Platform", "metadata": {"name": "default"}, "spec": {
    "providers": {"login": {"driver": "keycloak", "url": "https://login.example.com", "credential": {"name": "login"}},
                  "gateway": {"driver": "agentgateway", "url": "https://gateway.example.com"},
                  "anthropic": {"driver": "anthropic", "credential": {"name": "anthropic"}}},
    "use": {"identity": "login", "models": "gateway", "tools": "gateway"}}}


def make_it(p, docs, title="Set up", **more):
    made = p.post("/changes", {"edits": [{"doc": d, "new": True} for d in docs], "title": title, "reason": "First setup.", **more})
    for c in made:
        if c["may"]["merge"]:
            p.post(f"/changes/{c['id']}/merge")
    return made


def steps(p, org=""):
    d = p.get(f"/setup?org={org}")
    return [s["id"] for s in d["steps"] if s["done"]], d["next"]


def test_from_an_empty_platform_to_a_live_agent(p):
    p.post("/simulation/start", {"start": "empty"})
    p.sim = p.console.cluster
    p.as_("priya")
    assert p.get("/me")["orgs"] == [] and p.get("/home")["agents"] == 0 and p.get("/resources") == [] and p.get("/platform")["providers"] == []
    assert steps(p) == ([], "platform")
    make_it(p, [PLATFORM, {"apiVersion": API, "kind": "Model", "metadata": {"name": "claude-haiku-4-5"}, "spec": {"provider": "anthropic"}}])
    assert steps(p) == (["platform"], "org")
    make_it(p, [{"apiVersion": API, "kind": "Org", "metadata": {"name": "globex"}, "spec": {"displayName": "Globex Travel", "roles": ["traveller"]}}])
    assert steps(p) == (["platform", "org"], "agent")
    assert p.get("/access/globex")["exists"] is False

    p.as_("noor")
    tool = {"apiVersion": API, "kind": "Tool", "metadata": {"name": "bookings", "namespace": "globex"},
            "spec": {"description": "Bookings.", "backend": {"openapi": {"url": "https://bookings.example.com/openapi.json"}}, "operations": {"get_booking": {"effect": "read"}}}}
    _, roles = make_it(p, [tool], opens={"bookings.get_booking": ["traveller"], "other.thing": ["traveller"]})
    assert [e["text"] for e in roles["effect"]] == ["People with the role traveller may use bookings.get_booking (its Tool isn't there yet), through any agent granted it."]
    p.as_("ana")
    agent = new_agent(needs={"tools": ["bookings.get_booking"], "models": ["claude-haiku-4-5"]}, evals=[])
    agent["metadata"]["namespace"] = "globex"
    _, rights = make_it(p, [agent])
    assert steps(p) == (["platform", "org", "tool", "agent"], "rights")
    m = p.get("/map/globex")
    assert m["agents"][0]["missing"] == ["bookings", "claude-haiku-4-5"] and m["agents"][0]["from"] == []

    p.as_("sam")      # both requests make the same new file: git alone would call that a conflict
    p.post(f"/changes/{rights['id']}/merge")
    assert steps(p) == (["platform", "org", "tool", "agent"], "rights")        # nobody may use its tool yet
    assert [n["change"] for n in p.get("/home")["needs"]] == [roles["id"]]
    p.post(f"/changes/{roles['id']}/merge")
    assert p.get("/setup")["done"]
    p.later()
    assert p.get("/agents/globex/returns-helper")["explain"]["state"] == "live"
    assert p.get("/access/globex/ask", params={"role": "traveller", "agent": "returns-helper", "operation": "bookings.get_booking"})["yes"]
    assert p.get("/map/globex")["agents"][0]["from"] == ["role:traveller"]
    assert statuses_fit(p) == []


def test_the_people_of_the_demo_work_in_an_org_it_adds(p):
    org = {"apiVersion": API, "kind": "Org", "metadata": {"name": "globex"}, "spec": {"roles": ["user"]}}
    assert not p.as_("ana").post("/changes", {"edits": [{"doc": {**org, "metadata": {"name": "acme"}}}], "title": "x", "reason": "x"})[0]["may"]["merge"]      # Orgs are the Platform admin's
    make_it(p.as_("priya"), [org])
    assert [o["name"] for o in p.as_("ana").get("/me")["orgs"]] == ["acme", "globex"]
    assert p.get("/home?org=globex")["agents"] == 0 and p.get("/home?org=acme")["agents"] == 6
    # An Org admin works for one customer: a new Org isn't theirs.
    assert [o["name"] for o in p.as_("omar").get("/me")["orgs"]] == ["acme"]
    for path in ("/resources/Org/-/globex", "/catalogue/globex", "/traces/globex/x"):
        p.get(path, status=404)
    assert "globex" not in str([p.get(x) for x in ("/home", "/orgs", "/resources", "/platform", "/activity", "/changes")])


def test_an_org_admin_sees_their_org_and_decides_nothing(p):
    p.as_("ana").post("/changes", {"edits": [{"doc": new_agent()}], "title": "New agent", "reason": "test"})
    p.as_("omar")
    assert p.get("/home?org=acme")["agents"] == 6 and not p.get("/home")["needs"]
    changes = p.get("/changes")
    assert changes
    for c in changes:
        assert not c["may"]["merge"] and "omar" not in [d["id"] for d in c["deciders"]]
        p.post(f"/changes/{c['id']}/merge", status=403)
    assert not any(p.get(f"/resources/{r['kind']}/{r['org'] or '-'}/{r['name']}")["mine"] for r in p.get("/resources"))
    p.post("/agents/acme/service-agent/stop", {"reason": "x"}, status=403)
    traces = p.get("/traces?org=acme")["traces"]
    assert traces and all(t["question"] is None for t in traces)


def test_from_empty_an_org_admin_gets_the_first_org_only(p):
    p.client.post("/api/simulation/start", json={"start": "empty"})
    assert p.as_("omar").get("/me")["orgs"] == []
    make_it(p.as_("priya"), [PLATFORM])
    for name in ("first", "second"):
        make_it(p.as_("priya"), [{"apiVersion": API, "kind": "Org", "metadata": {"name": name}, "spec": {"roles": ["user"]}}])
    assert [o["name"] for o in p.as_("omar").get("/me")["orgs"]] == ["first"]


def test_every_driver_has_a_name_and_its_settings(p):
    o = p.as_("priya").get("/setup/options")
    by = {d["name"]: d for d in o["drivers"]}
    assert all(d["label"] != n or n == d["label"] for n, d in by.items()) and set(by) == set(drivers.DRIVERS)
    fields = {".".join(f["path"]): f for f in by["openai-compatible"]["fields"]}
    assert fields["tokenUrl"]["when"] == "oauth" and fields["tokenUrl"]["required"] and fields["auth"]["enum"] == ["api-key", "oauth", "none"]


@pytest.mark.skipif(not shutil.which("node"), reason="Node.js isn't installed")
def test_coloured_yaml_is_still_the_same_text(tmp_path):
    """The colours leave out no letter of any example, and each kind of piece is found."""
    root = pathlib.Path(__file__).parents[2]
    shutil.copytree(root / "src/console/static", tmp_path, dirs_exist_ok=True)
    (tmp_path / "package.json").write_text('{"type": "module"}')
    (tmp_path / "try.js").write_text('''import { pieces } from "./yaml.js";
import { readFileSync } from "fs";
console.log(JSON.stringify(JSON.parse(readFileSync(0)).map(pieces)));''')
    made = """# a note
a: { b: read, "c d": "x # y", n: 5 } # why
url: https://example.net/a#b
text: |
  not: a name

  # not a note
list:
  - true
  - it's text, and a comma
long: "goes
  on" """
    texts = [made, *(f.read_text() for f in sorted((root / "examples").rglob("*.yaml")))]
    ran = subprocess.run(["node", "try.js"], input=json.dumps(texts), cwd=tmp_path, capture_output=True, text=True, timeout=60)
    assert ran.returncode == 0, ran.stderr
    seen = json.loads(ran.stdout)
    assert len(texts) > 5 and ["\n".join("".join(s for _, s in line) for line in lines) for lines in seen] == texts
    of = lambda kind: [s for line in seen[0] for k, s in line if k == kind]
    assert of("name") == ["a", "b", '"c d"', "n", "url", "text", "list", "long"] and of("note") == ["# a note", "# why"] and of("value") == ["5", "true"]
    assert of("text") == ['"x # y"', "  not: a name", "  # not a note", '"goes', '  on"']


def test_a_resource_says_which_fields_it_uses(p):
    used = {f["path"] for f in p.as_("priya").get("/resources/Tool/acme/orders")["fields"] if f["used"]}
    assert {"description", "backend", "operations", "operations.<name>.effect"} <= used and "backend.codeSandbox" not in used


def test_activity_says_when_it_leaves_something_out(p, monkeypatch):
    d = p.as_("priya").get("/activity")
    assert d["events"] and d["more"] is False
    log = p.console.repo.log
    monkeypatch.setattr(p.console.repo, "log", lambda n: (log(n) * 400)[:n])
    d = p.get("/activity")
    assert len(d["events"]) == 300 and d["more"] is True


@pytest.mark.skipif(not shutil.which("node"), reason="Node.js isn't installed")
def test_the_command_for_a_secret_names_each_host_that_gets_it(p, tmp_path):
    """Set-up's own code, in Node.js. The controller refuses a Secret that leaves one out."""
    shutil.copytree(pathlib.Path(__file__).parents[2] / "src/console/static", tmp_path, dirs_exist_ok=True)
    (tmp_path / "package.json").write_text('{"type": "module"}')
    (tmp_path / "try.js").write_text('''import { hostsOf } from "./setup.js";
const [o, all] = JSON.parse(process.argv[2]);
console.log(JSON.stringify(all.map((p) => hostsOf(o, p, all))));''')
    made = [{"url": "", "config": {}, **x} for x in (
        {"driver": "akamai-ai-api-manager", "url": "https://gateway.example.net"},
        {"driver": "anthropic"},
        {"driver": "openai-compatible", "url": "https://models.example.net/v1", "config": {"tokenUrl": "https://login.example.net/token"}})]
    ran = subprocess.run(["node", "try.js", json.dumps([p.as_("priya").get("/setup/options"), made])], cwd=tmp_path, capture_output=True, text=True, timeout=60)
    assert ran.returncode == 0, ran.stderr
    assert json.loads(ran.stdout) == ["gateway.example.net", "api.anthropic.com,gateway.example.net", "models.example.net,login.example.net,gateway.example.net"]


# --- operating ---

def test_stopping_an_agent_and_letting_it_run_again(p):
    p.as_("ana").post("/agents/acme/service-agent/stop", {"reason": " "}, status=400)
    p.as_("noor").post("/agents/acme/service-agent/stop", {"reason": "x"}, status=403)
    p.as_("sam").post("/agents/acme/service-agent/stop", {"reason": "It promises refunds."})
    p.post("/agents/acme/service-agent/stop", {"reason": "again"}, status=409)
    assert p.state("service-agent") == "stopped" and p.get("/activity")["events"][0]["kind"] == "stopped"
    a = p.as_("ana").get("/agents/acme/service-agent")
    assert not a["may"]["resume"]
    p.post("/agents/acme/service-agent/resume", status=403)                     # not what the security owner stopped
    p.as_("sam").post("/agents/acme/service-agent/resume")
    assert p.state("service-agent") == "live"
    p.post("/agents/acme/service-agent/resume", status=409)
    assert statuses_fit(p) == []


def test_going_back_keeps_what_applies_in_place(p):
    p.as_("ana")
    doc = copy.deepcopy(p.spec("service-agent"))
    doc["spec"]["replicas"] = 3
    make_it_so = p.post("/changes", {"edits": [{"doc": doc}], "title": "3 replicas", "reason": "Load."})
    p.post(f"/changes/{make_it_so[0]['id']}/merge")
    p.post("/agents/acme/service-agent/go-back", {"number": 9, "reason": "x"}, status=404)
    assert p.post("/agents/acme/service-agent/go-back", {"number": 1, "reason": "1.1 is slow."})["merged"]
    p.later(3)
    assert p.get("/agents/acme/service-agent")["status"]["revisions"]["current"]["number"] == 1 and p.spec("service-agent")["spec"]["replicas"] == 3
    r = p.as_("noor").post("/agents/acme/service-agent/go-back", {"number": 2, "reason": "x"})      # asks, as anyone may
    assert not r["merged"] and p.get(f"/changes/{r['change']}")["deciders"] == [{"id": "ana", "name": "Ana"}]


def test_activity_says_who_asked_and_who_approved(p):
    p.as_("ana")
    _, rights = p.post("/changes", {"edits": [{"doc": new_agent(), "new": True}], "title": "Add returns-helper", "reason": "x"})
    p.as_("sam").post(f"/changes/{rights['id']}/merge")
    e = next(e for e in p.get("/activity")["events"] if e["kind"] == "change")
    assert (e["text"], e["detail"]) == ("Rights for: Add returns-helper", "By Ana, approved by Sam")


def test_additions_side_by_side_merge_and_clashes_do_not():
    from repo import MISSING, Conflict, merge_docs
    base = {"roles": {"a.x": ["u"]}, "n": 1}
    assert merge_docs(base, {**base, "agents": {"one": 1}}, {**base, "sets": {"s": 2}}) == {**base, "agents": {"one": 1}, "sets": {"s": 2}}
    assert merge_docs(base, {"roles": {"a.x": ["u", "v"]}, "n": 1}, {"roles": {"a.x": ["w"]}, "n": 1}) == {"roles": {"a.x": ["v", "w"]}, "n": 1}
    assert merge_docs(MISSING, {"a": 1}, {"b": 2}) == {"a": 1, "b": 2}
    for ours, theirs in (({**base, "n": 2}, {**base, "n": 3}), (MISSING, {**base, "n": 3})):
        with pytest.raises(Conflict):
            merge_docs(base, ours, theirs)


# --- traces ---

def newest(p, agent, **is_):
    return next(t for t in p.get(f"/agents/acme/{agent}/traces")["traces"] if all(t[k] == v for k, v in is_.items()))


def test_a_trace_shows_each_step(p):
    d = p.as_("ana").get("/traces?org=acme")
    assert {t["agent"] for t in d["traces"]} == {a["name"] for a in p.get("/agents")} and d["stores"][0]["why"] is None
    assert [t["at"] for t in d["traces"]] == sorted((t["at"] for t in d["traces"]), reverse=True)
    t = p.get(f"/traces/acme/{newest(p, 'second-stage')['id']}")
    assert t["by"] == "Loop example-loop" and [s["tool"] for s in t["spans"] if s["kind"] == "approval"] == ["refunds.reverse_refund"]
    assert all(a["start"] + a["took"] <= b["start"] for a, b in zip(t["spans"], t["spans"][1:])) and t["spans"][-1]["start"] < t["took"]
    p.get("/traces/acme/nope", status=404)


def test_what_people_said_is_only_for_those_who_may_read_it(p):
    id = newest(p.as_("sam"), "service-agent")["id"]
    assert p.get(f"/traces/acme/{id}")["answer"]
    for person in ("priya", "noor"):
        t = p.as_(person).get(f"/traces/acme/{id}")
        assert not t["reads"] and t["question"] is None and t["answer"] is None and all(s["input"] is None and s["output"] is None for s in t["spans"])
        assert all(x["question"] is None for x in p.get("/traces")["traces"]) and "order_id" not in str(t)


def test_traces_follow_what_happens_to_the_platform(p):
    p.as_("ana")
    p.sim.down.add("anthropic")
    p.later(120)
    assert newest(p, "service-agent", state="failed")["why"] == "anthropic isn't answering."
    t = p.get(f"/traces/acme/{newest(p, 'session-agent', state='issue')['id']}")
    assert [(s["model"], s["state"]) for s in t["spans"] if s["kind"] == "model"][:2] == [("claude-sonnet-5-5", "failed"), ("qwen3-14b-awq", "ok")]
    p.sim.down.clear()
    p.post("/simulation", {"fault": "provider", "target": "acme/traces", "on": True})                   # nothing is recorded, and the page says why
    count = sum(map(len, p.sim.traces.kept.values()))
    p.later(120)
    d = p.get("/traces")
    assert sum(map(len, p.sim.traces.kept.values())) == count and d["traces"] == [] and d["stores"][0]["why"] == "down"
    assert conditions(p, *ORG)["TracesReady"] == conditions(p, *ORG)["Ready"] == ("False", "NoAnswer") and statuses_fit(p) == []
    assert p.get("/map/acme")["traces"] == {"name": "Langfuse", "ready": False}
    assert [i["resource"]["name"] for i in p.get("/home")["now"]] == ["acme"] and p.get("/home")["down"] == []
    assert [i["kind"] for i in p.as_("priya").get("/home")["needs"]] == ["Trace store"]
    assert p.get("/simulation")["stores"] == [{"name": "acme/traces", "org": "acme", "down": True}]
    p.post("/simulation", {"fault": "provider", "target": "acme/traces", "on": False})
    assert conditions(p, *ORG)["Ready"][0] == "True"


def test_a_running_trace_ends_when_its_agent_is_stopped(p):
    p.as_("ana")
    for _ in range(600):
        p.later(1)
        t = next((t for t in p.get("/agents/acme/task-agent/traces")["traces"] if t["state"] == "running"), None)
        if t:
            break
    assert p.get(f"/traces/acme/{t['id']}")["answer"] == ""
    p.later(2)
    p.post("/agents/acme/task-agent/stop", {"reason": "It loops."})
    p.later(1)
    end = p.get(f"/traces/acme/{t['id']}")
    assert end["state"] == "stopped" and end["spans"][-1]["state"] in ("stopped", "ok")
    n = len(p.get("/agents/acme/task-agent/traces")["traces"])
    assert len(p.later(400).get("/agents/acme/task-agent/traces")["traces"]) == n


def test_without_a_trace_store_it_says_so(p):
    p.post("/simulation/start", {"start": "empty"})
    p.sim = p.console.cluster
    make_it(p.as_("priya"), [PLATFORM, {"apiVersion": API, "kind": "Org", "metadata": {"name": "globex"}, "spec": {"roles": ["user"]}}])
    assert p.get("/traces") == {"stores": [{"org": "globex", "driver": None, "why": "none"}], "traces": [], "more": 0}


# --- traces in Langfuse: a stand-in that answers as server 4.97 did when asked ---

class FakeLangfuse:
    """Takes OpenTelemetry and gives observations back, in the shape Langfuse's v2 API gives them."""

    def __init__(self):
        import http.server
        import json
        import threading
        import urllib.parse
        self.kept, self.asked, self.status, fake = [], [], 200, self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def answer(self, body):
                self.send_response(fake.status)
                if fake.status == 302:
                    self.send_header("Location", "/elsewhere")
                self.end_headers()
                self.wfile.write(json.dumps(body).encode())

            def do_POST(self):
                fake.take(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
                self.answer({})

            def do_GET(self):
                path, _, q = self.path.partition("?")
                fake.asked.append((path, dict(urllib.parse.parse_qsl(q)), self.headers["Authorization"]))
                self.answer({"data": [{"id": "acme-agents"}]} if path.endswith("/projects") else fake.give(fake.asked[-1][1], json))
        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_port}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def take(self, body):
        from langfuse import stamp
        for r in body["resourceSpans"]:
            flat = lambda xs: {x["key"]: int(x["value"]["intValue"]) if "intValue" in x["value"] else x["value"]["stringValue"] for x in xs}
            about = {f"resourceAttributes.{k}": v for k, v in flat(r["resource"]["attributes"]).items()}
            for s in r["scopeSpans"][0]["spans"]:
                a = flat(s["attributes"])
                kind = {"chat": "GENERATION", "execute_tool": "TOOL", "invoke_agent": "AGENT"}.get(a.get("gen_ai.operation.name"), "SPAN")
                used = a.get("gen_ai.usage.input_tokens", 0), a.get("gen_ai.usage.output_tokens", 0)
                self.kept.append({"id": s["spanId"], "traceId": s["traceId"], "parentObservationId": s.get("parentSpanId"), "isRootObservation": "parentSpanId" not in s, "type": kind, "name": a.get("gen_ai.tool.name", s["name"]),
                                  "startTime": stamp(int(s["startTimeUnixNano"]) / 1e9), "endTime": stamp(int(s["endTimeUnixNano"]) / 1e9), "level": "ERROR" if "status" in s else "DEFAULT", "statusMessage": s.get("status", {}).get("message", ""),
                                  "sessionId": a.get("gen_ai.conversation.id", ""), "model": a.get("gen_ai.request.model", ""), "inputUsage": used[0], "outputUsage": used[1], "totalUsage": sum(used),
                                  "input": a.get("gen_ai.input.messages", a.get("gen_ai.tool.call.arguments", a.get("langfuse.observation.input", ""))), "output": a.get("gen_ai.output.messages", a.get("gen_ai.tool.call.result", "")),
                                  "metadata": {**about, **{f"attributes.{k}": v for k, v in a.items() if "messages" not in k and "tool.call" not in k}}})

    def give(self, q, json):
        found = sorted(self.kept, key=lambda o: o["startTime"], reverse=True)
        for f in json.loads(q.get("filter", "[]")):
            found = [o for o in found if (o["traceId"] in f["value"] if f["column"] == "traceId" else o["metadata"].get(f["key"]) == f["value"])]
        for k in ("traceId", "sessionId"):
            found = [o for o in found if k not in q or o[k] == q[k]]
        found = [o for o in found if ("isRootObservation" not in q or str(o["isRootObservation"]).lower() == q["isRootObservation"]) and q.get("fromStartTime", "") <= o["startTime"] < q.get("toStartTime", "9")]
        at, most, groups = int(q.get("cursor", 0)), int(q["limit"]), q["fields"].split(",")
        hide = {k for g, ks in {"io": ("input", "output"), "metadata": ("metadata",), "usage": ("inputUsage", "outputUsage", "totalUsage"), "model": ("model",)}.items() if g not in groups for k in ks}
        return {"data": [{k: v for k, v in o.items() if k not in hide} for o in found[at:at + most]], "meta": {"cursor": str(at + most)} if len(found) > at + most else {}}


@pytest.fixture
def lf(p):
    """The demo, with Acme's traces sent to Langfuse and read from there."""
    from langfuse import Langfuse, Sender
    fake = FakeLangfuse()
    p.made_up = {t["id"]: t for t in p.as_("ana").get("/traces")["traces"]}
    p.console.stores = {"acme": Langfuse(fake.url, {"public-key": "pk", "secret-key": "sk"})}
    p.sender = Sender(p.console)
    p.sender.once()
    yield fake
    fake.server.shutdown()


def fresh(p):
    p.console.stores["acme"]._kept.clear()
    return p


def test_langfuse_shows_what_the_simulation_made_up(p, lf):
    d = p.get("/traces")
    assert d["stores"][0]["why"] is None
    same = [t for t in d["traces"] if t["id"] in p.made_up and t["took"] is not None]
    assert len(same) >= len(p.made_up) - 8 > 50
    for t in same:
        m = p.made_up[t["id"]]
        assert {k: t[k] for k in ("agent", "state", "by", "person", "session", "calls", "why", "tokens", "question")} == {k: m[k] for k in ("agent", "state", "by", "person", "session", "calls", "why", "tokens", "question")}
        assert str(t["revision"]) == str(m["revision"]) and abs(t["took"] - m["took"]) < .01 and not t["gone"]
    for id in {t["agent"]: t["id"] for t in same}.values():
        t = p.get(f"/traces/acme/{id}")
        real = next(x for ts in p.sim.traces.kept.values() for x in ts if x["id"] == id)
        assert [(s["kind"], s["state"], s.get("model"), s.get("tool"), s.get("provider") if s["kind"] == "model" else None, s["input"], s["output"]) for s in t["spans"]] == \
            [(s["kind"], s["state"], s.get("model"), s.get("tool"), s.get("provider") if s["kind"] == "model" else None, s["input"], s["output"]) for s in real["spans"]]
        assert t["answer"] == real["answer"] and t["link"] == f"{lf.url}/project/acme-agents/traces/{id}"
        assert len(t["conversation"]) == (0 if not t["session"] else sum(x["session"] == t["session"] for x in p.sim.traces.kept[("acme", t["agent"])]))
    assert {t["agent"] for t in p.get("/agents/acme/session-agent/traces")["traces"]} == {"session-agent"}
    assert all(a == "Basic cGs6c2s=" for _, _, a in lf.asked)


def test_langfuse_is_not_asked_for_what_the_person_may_not_read(p, lf):
    secret = "Ms Example's card was declined"
    o = next(o for o in lf.kept if o["type"] == "TOOL" and o["level"] == "DEFAULT")
    o.update(level="ERROR", statusMessage=secret)
    assert p.get(f"/traces/acme/{o['traceId']}")["why"] == secret
    lf.asked.clear()
    p.as_("priya")
    everything = str([p.get("/traces"), p.get("/agents/acme/service-agent/traces"), t := p.get(f"/traces/acme/{o['traceId']}")])
    assert lf.asked and not any("io" in q.get("fields", "").split(",") for _, q, _ in lf.asked)
    assert secret not in everything and "order_id" not in everything and t["link"] is None and t["why"] == "A step failed."


def test_a_request_in_progress_and_one_that_never_ended(p, lf):
    import time
    from langfuse import stamp
    root = next(o for o in lf.kept if o["isRootObservation"] and sum(x["traceId"] == o["traceId"] for x in lf.kept) > 2)
    lf.kept.remove(root)
    steps = [o for o in lf.kept if o["traceId"] == root["traceId"]]
    steps[0].update(level="ERROR", statusMessage="A step was refused earlier.")       # that isn't why it never ended
    for ago, state, took in ((60, "running", None), (1800, "stopped", .5)):
        for s in steps:
            s.update(startTime=stamp(time.time() - ago), endTime=stamp(time.time() - ago + .5))
        t = next(t for t in fresh(p).get("/traces")["traces"] if t["id"] == root["traceId"])
        assert (t["state"], t["by"], t["agent"]) == (state, None, steps[0]["metadata"]["resourceAttributes.service.name"]) and (t["took"] is None) == (took is None)
        assert ("crashed" in t["why"]) == (state == "stopped")


def test_a_langfuse_that_cannot_be_read_says_why(p, lf):
    id = p.get("/traces")["traces"][0]["id"]
    for lf.status, why in ((500, "down"), (401, "denied"), (404, "old"), (302, "down")):       # a redirect isn't followed: the key would go with it
        lf.asked.clear()
        d = fresh(p).get("/traces")
        assert d["traces"] == [] and d["stores"][0]["why"] == why and [a[0] for a in lf.asked] == ["/api/public/v2/observations"]
        p.get(f"/traces/acme/{id}", status=503)
    lf.status = 200
    fresh(p).get("/traces/acme/nope", status=404)
    fresh(p).get("/traces/acme/" + "0" * 32, status=404)


def test_keys_are_only_sent_safely():
    from langfuse import Langfuse
    keys = {"public-key": "pk", "secret-key": "sk-hidden"}
    with pytest.raises(ValueError):
        Langfuse("http://langfuse.example.net", keys)
    assert "sk-hidden" not in repr(Langfuse("https://langfuse.example.net", keys))


def test_what_was_said_is_text_whatever_wrote_it():
    from langfuse import LONGEST, plain
    talk = [{"role": "system", "content": "Be kind."}, {"role": "user", "content": [{"type": "text", "text": "Hi"}]}, {"role": "assistant", "parts": [{"type": "text", "content": "Hello"}]}]
    import json
    assert plain(json.dumps(talk), "user") == plain({"messages": talk}, "user") == "Hi" and plain(json.dumps(talk), "assistant") == "Hello"
    assert plain(json.dumps(talk)) == "system: Be kind.\n\nuser: Hi\n\nassistant: Hello"
    assert plain("just text") == "just text" and plain('{"a": 1}') == '{"a": 1}' and plain("[1, 2]") == "[1, 2]" and plain(None) == "" and plain("42") == "42"
    assert len(plain("x" * 10 * LONGEST)) < LONGEST + 100


def test_the_past_is_sent_once(p, lf):
    from langfuse import Sender
    count = len(lf.kept)
    again = Sender(p.console)
    again.once()
    assert len(lf.kept) <= count + 10


def test_what_the_checks_refuse_is_refused_in_its_own_org_only(p):
    """Two Orgs have an agent of one name. Only acme's is granted what no role may use, and only globex has too many agents."""
    docs = p.console.repo.tree().docs()
    def find(kind, name):
        return next(d for d in docs if d["kind"] == kind and d["metadata"]["name"] == name)
    of_globex = [copy.deepcopy(find(*k)) for k in (("Org", "acme"), ("Tool", "orders"), ("Knowledge", "policies"), ("Eval", "cases-eval"), ("AccessPolicy", "default"), ("Agent", "service-agent"))]
    for d in of_globex:
        d["metadata"].update({"name": "globex"} if d["kind"] == "Org" else {"namespace": "globex"})
    of_globex[-1]["spec"]["evals"] = []
    another = {**copy.deepcopy(of_globex[-1]), "metadata": {"name": "a-newer-one", "namespace": "globex"}}
    of_globex[4]["spec"]["agents"]["a-newer-one"] = of_globex[4]["spec"]["agents"]["service-agent"]
    find("AccessPolicy", "default")["spec"]["agents"]["service-agent"]["tools"].append("refunds.flag_refund")
    p.sim.sync(docs + of_globex)
    p.later(5)
    of_globex[0]["spec"]["limits"]["agents"] = 1
    p.sim.sync(docs + [*of_globex, another])
    p.later()

    def granted(org, name):
        return next(c for c in p.sim.objects[("Agent", org, name)]["status"]["conditions"] if c["type"] == "Granted")
    assert granted("acme", "service-agent")["status"] == "False" and "no role may use it" in granted("acme", "service-agent")["message"]
    assert granted("globex", "service-agent")["status"] == "True"
    assert granted("globex", "a-newer-one")["status"] == "False" and "limits.agents, 1" in granted("globex", "a-newer-one")["message"]


def test_a_persons_warnings_are_of_the_orgs_they_see(p):
    base = p.console.repo.tree()
    two = type(base)(base.files)
    agent = p.spec("service-agent")
    traces = {"driver": "langfuse", "url": "https://traces-globex.example.net", "credential": {"name": "traces-globex"}}     # Orgs can't share a Langfuse
    two.put({"apiVersion": API, "kind": "Org", "metadata": {"name": "globex"}, "spec": {"roles": ["user"], "traces": traces}})
    two.put({**agent, "metadata": {"name": "service-agent", "namespace": "globex"}})
    said = {who: p.console.warnings(p.console.people[who], base, two) for who in ("priya", "omar")}
    assert any(w.startswith("Agent/service-agent: not Granted: ") for w in said["priya"])
    # Everyone sees a Model. The new Org uses the Platform's gateway, whose driver can't sign in to in-house yet: that's said without the Org's name.
    assert said["omar"] and all(w.startswith("Model/") and "of 1 Org can't sign in to in-house" in w and "globex" not in w for w in said["omar"])
    # A mistake in one Org doesn't hide the same one in another.
    wrong = {**agent["spec"], "egress": ["nothing"]}
    two.put({**agent, "metadata": {"name": "service-agent", "namespace": "globex"}, "spec": wrong})
    both = type(base)(two.files)
    both.put({**agent, "spec": wrong})
    assert "Agent/service-agent: egress nothing is not an EgressProfile" in p.console.warnings(p.console.people["omar"], two, both)


def conditions(p, *k):
    return {c["type"]: (c["status"], c["reason"]) for c in p.sim.objects[k]["status"]["conditions"]}


def change(p, *changes):
    """Another main, with these changes to the specs, and the time to settle."""
    docs = {key(d): copy.deepcopy(d) for d in p.console.repo.tree().docs()}
    for k, what in changes:
        what(docs[k]["spec"])
    p.sim.sync(list(docs.values()))
    p.later()


ORG, POLICY, SERVICE = ("Org", None, "acme"), ("AccessPolicy", "acme", "default"), ("Agent", "acme", "service-agent")


def test_the_first_condition_that_stops_stops_the_rest(p):
    """As docs/CONTROLLER.md#status says. `Ready` is as the one that stops: under way isn't failed."""
    change(p, (SERVICE, lambda s: s["settings"].update(instructions="new.md")))
    p.sim.sync([{**d, "spec": {**d["spec"], "image": "registry.example.com/agent@sha256:" + "b" * 64}} if key(d) == SERVICE else d for d in p.console.repo.tree().docs()])
    at = conditions(p, *SERVICE)
    assert at["RevisionReady"] == at["Ready"] == ("Unknown", "Creating") and at["GatePassed"] == ("Unknown", "Waiting")
    change(p, (SERVICE, lambda s: s.update(egress=["nothing"])), (POLICY, lambda s: s["agents"]["service-agent"]["tools"].append("refunds.flag_refund")))
    at = conditions(p, *SERVICE)
    assert at["Granted"][0] == at["Ready"][0] == "False" and at["Granted"] == at["Ready"]
    assert {at[t] for t in ("Recoverable", "GatewaysReady", "RevisionReady", "GatePassed")} == {("Unknown", "Waiting")}
    assert statuses_fit(p) == []


@pytest.mark.parametrize("k,what,condition,reason", [
    (("Platform", None, "default"), lambda s: s["providers"]["knowledge-base"].update(driver="nothing"), "DriversFound", "DriverNotFound"),
    (("Platform", None, "default"), lambda s: s["providers"]["knowledge-base"].pop("url"), "ConfigValid", "UrlMissing"),
    (ORG, lambda s: s["traces"].update(driver="nothing"), "TracesReady", "DriverNotFound"),
    (ORG, lambda s: s.update(use={"audit": "conversations"}), "AuditReady", "SharedProvider"),
    (ORG, lambda s: s.update(defaultEgress=["nothing"]), "Ready", "NotFound"),
    (("Model", None, "claude-haiku-4-5"), lambda s: s.update(provider="nothing"), "Available", "NotFound"),
    (("Tool", "acme", "orders"), lambda s: s["backend"]["openapi"].update(url="http://orders.birch.svc/x"), "OperationsFound", "HostNotAllowed"),
    (("Tool", "acme", "code"), lambda s: s["backend"]["codeSandbox"].update(timeout="60s"), "Published", "NotSupported"),
    (("Knowledge", "acme", "policies"), lambda s: s.update(sources=[{"git": {"repo": "https://git.birch.svc/x"}}]), "Ingested", "HostNotAllowed"),
    (("Memory", "acme", "preferences"), lambda s: s.update(entries=1001), "StoreReady", "NotSupported"),
    (("Loop", "acme", "example-loop"), lambda s: s["stages"][0].update(agent="service-agent"), "AgentsReady", "WrongAgent"),
    (SERVICE, lambda s: s.update(egress=["nothing"]), "Granted", "NotGranted"),
    (("Agent", "acme", "first-stage"), lambda s: s.update(task={"attempts": 2}), "Recoverable", "NotRepeatable"),
    (SERVICE, lambda s: s["evals"][0].update(name="nothing", blocks=True), "GatePassed", "NotFound"),
])
def test_a_finding_is_shown_at_its_own_condition(p, k, what, condition, reason):
    change(p, (k, what))
    at = conditions(p, *k)
    assert at[condition] == at["Ready"] == ("False", reason)
    order = list(at)[:-1]
    if condition != "Ready":
        assert {at[t][0] for t in order[:order.index(condition)]} <= {"True"} and {at[t] for t in order[order.index(condition) + 1:]} <= {("Unknown", "Waiting")}
    if k[0] == "Agent" and reason != "NotGranted":
        e = p.as_("ana").get(f"/agents/acme/{k[2]}")
        assert e["explain"]["state"] == "failing" and e["explain"]["action"] == {"text": "Edit the agent", "edit": True}
        assert next(s["status"] for s in e["steps"] if s["status"] != "True") == "False"
    assert statuses_fit(p) == []


def test_an_eval_that_only_reports_holds_no_agent_back(p):
    change(p, (SERVICE, lambda s: s.update(evals=[{"name": "nothing", "blocks": False}])))
    assert conditions(p, *SERVICE)["Ready"] == ("True", "Ready")


def inside(p):
    """An `internal` EgressProfile that reaches another Org's Service, for service-agent."""
    docs = copy.deepcopy(p.console.repo.tree().docs())
    docs.append({"apiVersion": API, "kind": "EgressProfile", "metadata": {"name": "inside"}, "spec": {"description": "x", "internal": True, "rules": [{"http": {"hosts": ["orders.birch.svc"]}}]}})
    next(d for d in docs if key(d) == SERVICE)["spec"]["egress"] = ["inside"]
    next(d for d in docs if key(d) == POLICY)["spec"]["agents"]["service-agent"]["egress"] = ["inside"]
    p.sim.sync(docs)
    p.later()


@pytest.mark.parametrize("make_wrong,who,person,at", [
    (lambda p: change(p, (ORG, lambda s: s["limits"].update(agents=2))), "Platform admin", "priya", {"kind": "Org", "org": None, "name": "acme"}),
    (lambda p: change(p, (POLICY, lambda s: s["agents"]["service-agent"]["tools"].append("refunds.flag_refund"))), "security owner", "sam", {"kind": "AccessPolicy", "org": "acme", "name": "default"}),
    (inside, "security owner", "sam", {"kind": "EgressProfile", "org": None, "name": "inside"}),
], ids=["OverLimit", "NoRole", "HostNotAllowed"])
def test_who_can_repair_it_is_asked(p, make_wrong, who, person, at):
    """Editing the agent repairs none of these, so its team isn't asked to."""
    make_wrong(p)
    for someone in ("priya", "sam", "ana"):
        home = p.as_(someone).get("/home")
        mine = [a["name"] for a in home["all"] if a["state"] == "failing"]
        assert mine and sorted(n["agent"]["name"] for n in home["needs" if someone == person else "now"] if n["kind"] in ("Fix", "Failing")) == sorted(mine)
        assert someone == person or not [n for n in home["needs"] if n["kind"] == "Fix"]
    e = p.get(f"/agents/acme/{mine[0]}")["explain"]
    assert e["who"] == who and e["action"] == {"text": f"Open the {at['kind']}", "resource": at}


def test_a_tool_with_a_memorys_name_is_reported_and_changes_nothing(p):
    docs = copy.deepcopy(p.console.repo.tree().docs())
    tool = copy.deepcopy(next(d for d in docs if key(d) == ("Tool", "acme", "orders")))
    tool["metadata"]["name"] = "memory-preferences"
    p.sim.sync([tool, *docs])
    ops = {t["name"]: t["effect"] for t in p.as_("ana").get("/catalogue/acme")["tools"] if t["tool"] == "memory-preferences"}
    assert ops == {f"memory-preferences.{op}": effect for op, effect in checks.model.MEMORY_OPERATIONS.items()}
    assert next(t for t in p.get("/map/acme")["tools"] if t["name"] == "memory-preferences")["kind"] == "Memory"
    published = next(c for c in p.sim.objects[key(tool)]["status"]["conditions"] if c["type"] == "Published")
    assert (published["status"], published["reason"]) == ("False", "NameTaken")
