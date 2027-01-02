"""The console over a real platform, with stand-ins for kubectl and the git host. Run: uv run pytest tests/console/test_live.py"""
import base64
import copy
import subprocess
import time
from urllib.parse import parse_qs

import pytest
from fastapi.testclient import TestClient

import checks
import live
import model
from drafts import defaults
from langfuse import Langfuse, stamp
from repo import to_yaml
from serve import make_live, stores

WHEN = "2027-01-01T07:00:00Z"
PICTURE = bytes(range(256))


def doc(kind, name, spec, ns=None):
    return {"apiVersion": checks.API_VERSION, "kind": kind, "metadata": {"name": name, **({"namespace": ns} if ns else {})}, "spec": spec}


def image(x):
    return f"registry.example.com/agent@sha256:{x * 64}"


AGENT = doc("Agent", "helper", {"archetype": "service", "image": image("b"), "needs": {"models": ["haiku"]}}, "acme")
DOCS = [
    doc("Platform", "default", {"providers": {"login": {"driver": "keycloak", "url": "https://login.example.net"}, "gateway": {"driver": "agentgateway", "url": "http://gateway.example.net"},
                                              "service": {"driver": "anthropic"}}, "use": {"identity": "login", "models": "gateway", "tools": "gateway"}}),
    doc("Model", "haiku", {"provider": "service", "api": "anthropic-messages"}),
    doc("Org", "acme", {"displayName": "Acme", "roles": ["customer"], "traces": {"driver": "langfuse", "url": "https://traces.example.net", "credential": {"name": "traces-acme"}}}),
    doc("AccessPolicy", "default", {"agents": {"helper": {"models": ["haiku"], "roles": ["customer"]}}}, "acme"),
    AGENT,
]


def from_the_server(d):
    """A resource as an API server gives it, with a status that says all is well."""
    status = {"observedGeneration": 1, "conditions": [{"type": t, "status": "True", "reason": t, "message": "", "lastTransitionTime": WHEN} for t in model.CONDITIONS[d["kind"]]]}
    if d["kind"] == "Platform":
        status["providers"] = {n: {"ready": True, "features": []} for n in d["spec"]["providers"]}
    if d["kind"] == "Agent":
        status["revisions"] = {"current": {"number": 2, "hash": checks.revision_hash(d["spec"]), "image": d["spec"]["image"], "since": WHEN}}
    return {**copy.deepcopy(d), "metadata": {**d["metadata"], "generation": 1, "uid": "0-0", "creationTimestamp": WHEN}, "status": status}


class Real:
    """A git host and a cluster, which a test can change."""

    def __init__(self, folder):
        self.work, self.fails = folder / "work", None
        self.items = [from_the_server(d) for d in DOCS]
        self.git("init", "-q", "-b", "main", str(self.work), at=folder)
        old = copy.deepcopy(AGENT)
        old["spec"]["image"] = image("a")
        self.commit("Set up Acme", {"clusters/one/all.yaml": "---\n".join(to_yaml(d) for d in [*DOCS[:-1], old]), "clusters/two/org.yaml": to_yaml(doc("Org", "other", {"roles": ["customer"]})),
                                    "clusters/one/config.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata: { name: not-ours }\n", "font.woff2": PICTURE})
        self.commit("helper: use image b", {"clusters/one/all.yaml": "---\n".join(to_yaml(d) for d in DOCS)})
        self.commit("Change a program", {"agents/helper.py": "print()\n"})
        self.app = make_live(str(folder), "one", self.read, str(self.work), "clusters/one")
        self.client = TestClient(self.app, headers={"X-Console": "1"})
        self.console = next(c.cell_contents for r in self.app.routes if getattr(r, "path", "") == "/api/sign-in" for c in r.endpoint.__closure__ if hasattr(c.cell_contents, "cluster"))
        assert self.client.post("/api/sign-in", json={"person": "viewer"}).status_code == 200

    def git(self, *args, at=None):
        subprocess.run(["git", "-c", "user.name=Ana", "-c", "user.email=ana@example.com", *args], cwd=at or self.work, check=True, capture_output=True)

    def commit(self, title, files):
        for path, text in files.items():
            f = self.work / path
            f.parent.mkdir(parents=True, exist_ok=True)
            f.write_bytes(text if isinstance(text, bytes) else text.encode())
        self.git("add", "-A")
        self.git("commit", "-q", "-m", title)

    def read(self):
        if self.fails:
            raise live.NotReadable(self.fails)
        return copy.deepcopy(self.items)

    def item(self, kind):
        return next(i for i in self.items if i["kind"] == kind)

    def condition(self, kind, type, **now):
        next(c for c in self.item(kind)["status"]["conditions"] if c["type"] == type).update(now)
        self.console.cluster.refresh()

    def get(self, path):
        r = self.client.get("/api" + path)
        assert r.status_code == 200, r.text
        return r.json()


@pytest.fixture
def real(tmp_path, monkeypatch):
    monkeypatch.setattr(live, "watch", lambda console: setattr(console.cluster, "lock", console.lock))      # a test says itself when to read again
    return Real(tmp_path)


# Every page that only reads must answer over a real platform.
def test_every_page_answers(real):
    for path in ("/me", "/home", "/home?org=acme", "/activity", "/orgs", "/agents", "/agents/acme/helper", "/agents/acme/helper/traces", "/map/acme", "/access/acme", "/platform", "/resources", "/changes", "/traces",
                 "/catalogue/acme", *(f"/resources/{d['kind']}/{d['metadata'].get('namespace', '-')}/{d['metadata']['name']}" for d in DOCS)):
        real.get(path)
    assert real.get("/people")["simulated"] is False
    assert real.get("/me")["live"] == {"cluster": "one", "problem": None}
    assert real.get("/agents/acme/helper")["explain"]["state"] == "live"


# No request may change a real platform, whoever sends it and whatever a page shows.
def test_it_refuses_every_write(real):
    writes = [(m, r.path) for r in real.app.routes for m in getattr(r, "methods", None) or () if m not in ("GET", "HEAD") and r.path != "/api/sign-in"]
    assert len(writes) > 7
    for method, path in writes:
        r = real.client.request(method, path.replace("{org}", "acme").replace("{name}", "helper").replace("{id}", "00000000"), json={})
        assert (r.status_code, r.json()["message"]) == (403, "This console only reads. Change the platform through git."), path
    assert not [r for r in real.app.routes if "simulation" in getattr(r, "path", "") and r.path != "/api/simulation/start"]


# The person who watches decides nothing, so no button to change something may be offered.
def test_the_viewer_may_do_nothing(real):
    assert real.get("/agents/acme/helper")["may"] == {"edit": False, "stop": False, "resume": False}
    assert real.get("/home")["needs"] == []
    assert real.get("/resources/Agent/acme/helper")["mine"] is False


# The git repository is only read, also by code that forgets where it is.
def test_the_repository_cannot_be_written(real):
    repo = real.console.repo
    for write in (lambda: repo.seed(repo.tree(), "x", {"name": "x", "email": "x"}), lambda: repo.open(repo.tree(), "x", "x", {"name": "x", "email": "x"}), lambda: repo.git("update-ref", "-d", "refs/heads/main")):
        with pytest.raises(RuntimeError):
            write()


# A revision must be shown with the commit that made it: the hash in the status and the one worked out from git are the same.
def test_a_revision_is_matched_to_its_commit(real):
    commits = real.get("/agents/acme/helper")["commits"]
    assert [(c["title"], c["revision"]) for c in commits] == [("helper: use image b", 2), ("Set up Acme", None)]


# A folder that gets another name keeps its history, and the commit that renamed it isn't named as the one that made the revision.
def test_history_survives_a_rename(real, tmp_path):
    (tmp_path / "again").mkdir()
    real.commit("The twin's own change", {"clusters/twin/all.yaml": to_yaml({**AGENT, "spec": {**AGENT["spec"], "image": image("c")}})})
    real.git("mv", "clusters/one", "clusters/new")
    real.commit("Copy it for another cluster", {"clusters/twin/all.yaml": (real.work / "clusters/new/all.yaml").read_text()})
    repo = live.LiveRepo(str(tmp_path / "again" / "resources.git"), str(real.work), "clusters/new", before="clusters/one")
    real.console.repo = repo
    commits = real.get("/agents/acme/helper")["commits"]
    assert [(c["title"], c["revision"], c["made"]) for c in commits] == [("Copy it for another cluster", 2, False), ("helper: use image b", 2, True), ("Set up Acme", None, True)]


# Of the repository, only this cluster's folder counts, and in it only our resources.
def test_it_reads_one_folder(real):
    assert {d["metadata"]["name"] for d in real.console.repo.tree().docs()} == {d["metadata"]["name"] for d in DOCS}
    assert "Change a program" not in [e["text"] for e in real.get("/activity")["events"]]


# A commit that reaches main shows up after the next fetch.
def test_a_new_commit_shows_up(real):
    real.commit("helper: say what it does", {"clusters/one/all.yaml": "---\n".join(to_yaml(d) for d in [*DOCS[:-1], {**AGENT, "spec": {**AGENT["spec"], "card": {"description": "Helps."}}}])})
    assert real.get("/activity")["events"][0]["text"] != "helper: say what it does"
    real.console.repo.fetch()()
    assert "helper: say what it does" in [e["text"] for e in real.get("/activity")["events"]]
    assert "Helps." in real.get("/resources/Agent/acme/helper")["yaml"]


# When the cluster doesn't answer, the page must say that what it shows is old.
def test_it_says_when_the_cluster_cannot_be_read(real):
    real.fails = "no route to host"
    real.console.cluster.refresh()
    assert "no route to host" in real.get("/me")["live"]["problem"]
    assert real.get("/agents")[0]["name"] == "helper"
    real.fails = None
    real.console.cluster.refresh()
    assert real.get("/me")["live"]["problem"] is None


# Without a first answer there is nothing to show, so the console doesn't start.
def test_it_does_not_start_without_a_cluster():
    def read():
        raise live.NotReadable("no")
    with pytest.raises(live.NotReadable):
        live.Live("one", read).refresh()


# A provider that doesn't answer is said of the platform and of the agents that need it.
def test_a_provider_is_down(real):
    real.item("Platform")["status"]["providers"]["service"] = {"ready": False}
    real.console.cluster.refresh()
    assert real.get("/home")["down"] == ["service"]
    assert real.get("/agents")[0]["explain"]["state"] == "failing"


# An agent that isn't Ready is never shown as live, also when no other condition says why.
def test_not_ready_is_not_live(real):
    real.condition("Agent", "Ready", status="False", message="Something new.")
    assert real.get("/agents")[0]["explain"] | {"detail": ""} == {"state": "releasing", "title": "Not ready yet", "detail": "", "who": None, "action": None}


# A status about an older version of the resource doesn't count as Ready.
def test_an_old_status_is_not_ready(real):
    real.item("Agent")["metadata"]["generation"] = 2
    real.console.cluster.refresh()
    assert real.get("/agents")[0]["explain"]["detail"] == "The controller hasn't read the newest version yet."


# A resource without a status, and one that lacks a condition, are shown as unknown and don't break a page.
def test_a_missing_status_is_unknown(real):
    del real.item("Agent")["status"]
    real.item("Org")["status"]["conditions"].pop(1)
    real.console.cluster.refresh()
    assert real.get("/agents")[0]["explain"]["state"] == "releasing"
    assert real.get("/resources/Org/-/acme")["conditions"][1]["status"] == "Unknown"
    real.get("/home"), real.get("/agents/acme/helper"), real.get("/map/acme")


# An agent that a Hold stops is shown as stopped, by whom and why. One whose Hold is gone already doesn't break the page.
def test_a_hold_stops_it(real):
    real.item("Agent")["status"]["heldBy"] = ["enough"]
    real.condition("Agent", "Ready", status="False", message="Stopped by enough.")
    assert real.get("/agents")[0]["explain"]["state"] == "releasing"
    real.items.append(from_the_server(doc("Hold", "enough", {"agent": "helper", "reason": "It invents prices.", "by": "sam@example.com"}, "acme")))
    real.console.cluster.refresh()
    assert real.get("/agents")[0]["explain"] | {"action": None, "who": None} == {"state": "stopped", "title": "Stopped by sam@example.com", "detail": "It invents prices.", "who": None, "action": None}
    assert "helper was stopped" in [e["text"] for e in real.get("/activity")["events"]]


# Traces that the console has no key for are said to be unseen. None is made up, and "no requests yet" isn't claimed.
def test_traces_without_a_key_are_said_to_be_unseen(real):
    d = real.get("/traces")
    assert (d["traces"], d["stores"][0]["why"]) == ([], "nokey")
    real.condition("Org", "TracesReady", status="False", reason="NoAnswer")
    assert real.get("/traces")["stores"][0]["why"] == "down"


# What the agents on a real platform send is shown: the steps, the tokens and a failed tool. What people said isn't asked for and isn't shown.
def test_traces_of_a_real_agent(real):
    now, id = time.time(), "a" * 32
    step = lambda name, type, start, took, parent="top", **more: {"traceId": id, "id": name, "name": name, "type": type, "startTime": stamp(now - 60 + start), "endTime": stamp(now - 60 + start + took), "parentObservationId": parent,
                                                                  "isRootObservation": parent is None, "level": "DEFAULT", "metadata": {"resourceAttributes.service.name": "helper"}, "sessionId": "s1", **more}
    steps = [step("invoke_agent helper", "AGENT", 0, 4, None), step("chat haiku", "GENERATION", .1, 2, model="haiku", totalUsage=57, inputUsage=12, outputUsage=45),
             step("execute_tool web_search", "TOOL", 2.2, 1, level="ERROR", metadata={"resourceAttributes.service.name": "helper", "attributes.error.type": "refused"})]
    asked, store = [], Langfuse("http://web.langfuse.svc:3000", {"public-key": "pk", "secret-key": "sk"})

    def call(path, *_, **__):
        q = {k: v[0] for k, v in parse_qs(path.partition("?")[2]).items()}
        asked.append(q)
        return {"data": [s for s in steps if q.get("isRootObservation", str(s["isRootObservation"]).lower()) == str(s["isRootObservation"]).lower()]}
    store.call = call
    real.console.stores = {"acme": store}
    line = real.get("/traces")["traces"][0]
    assert (line["agent"], line["state"], line["calls"], line["tokens"], line["question"]) == ("helper", "issue", {"model": 1, "tool": 1}, 57, None)
    shown = real.get(f"/traces/acme/{id}")
    assert [(s["kind"], s["state"], s["input"]) for s in shown["spans"]] == [("model", "ok", None), ("tool", "refused", None)] and shown["link"] is None and not shown["reads"]
    assert asked and not any("io" in q["fields"].split(",") for q in asked)


# A cluster mounts a key as a folder of files. An Org whose key isn't there yet is left out, and the console starts all the same.
def test_keys_from_a_folder(tmp_path):
    (tmp_path / "acme").mkdir()
    for k in ("public-key", "secret-key"):
        (tmp_path / "acme" / k).write_text(f"{k}-of-acme\n")
    (tmp_path / "stores.yaml").write_text("".join(f"{o}: {{ url: 'http://web.{o}.svc:3000', keys: {tmp_path}/{o} }}\n" for o in ("acme", "globex")))
    found = stores(str(tmp_path / "stores.yaml"))
    assert list(found) == ["acme"]
    assert base64.b64decode(found["acme"]._auth.removeprefix("Basic ")).decode() == "public-key-of-acme:secret-key-of-acme"


# A key goes nowhere without https, but for this machine and a Service in the same cluster.
def test_where_a_key_may_go():
    keys = {"public-key": "pk", "secret-key": "sk"}
    Langfuse("http://web.langfuse.svc:3000", keys)
    for url in ("http://web.langfuse.svc.example.net", "http://svc", "http://10.0.0.1", "ftp://web.langfuse.svc"):
        with pytest.raises(ValueError):
            Langfuse(url, keys)


# The command asks for our kinds only, and never for Secrets.
def test_what_it_asks_the_cluster(monkeypatch):
    asked = []
    monkeypatch.setattr(live, "run", lambda *c, **_: asked.append(c) or '{"items": []}')
    assert live.kubectl("one")() == []
    assert asked[0][:4] == ("kubectl", "--context", "one", "get")
    assert all(k.endswith(".loopstrata.org") for k in asked[0][4].split(",")) and "secret" not in asked[0][4].lower()


# What the API server gives gets the schema's defaults, like what's read from git.
def test_defaults_are_filled_in():
    assert live.taken([from_the_server(AGENT)])[("Agent", "acme", "helper")]["doc"]["spec"] == defaults(AGENT)["spec"]
