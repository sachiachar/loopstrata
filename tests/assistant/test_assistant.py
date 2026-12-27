"""The assistant's tools on a folder, and over MCP as a host uses them. Run: uv run pytest tests/assistant"""
import asyncio
import json
import os
import re
import shutil
import sys

import pytest
import yaml
from mcp import Client, StdioServerParameters
from mcp.client.stdio import stdio_client

import checks
import drivers
from assistant import ROOT, Assistant
from drafts import Refused
from folder import TooMany
from server import build
from version1 import BEGUN, HANDLED

IMAGE = "registry.example.net/support@sha256:" + "a" * 64


def resource(kind, name, spec, org=None):
    return yaml.safe_dump({"apiVersion": checks.API_VERSION, "kind": kind, "metadata": {"name": name, **({"namespace": org} if org else {})}, "spec": spec}, sort_keys=False)


ORG = resource("Org", "birch", {"displayName": "Birch", "roles": ["support", "customer"]})
TOOL = resource("Tool", "parcels", {"description": "Parcels.", "backend": {"openapi": {"url": "https://parcels.example.net"}},
                                    "operations": {"find": {"effect": "read"}, "send_back": {"effect": "reversible"}}}, "birch")
AGENT = resource("Agent", "helper", {"image": IMAGE, "needs": {"tools": ["parcels.find"], "models": ["claude-haiku-4-5"]}}, "birch")


@pytest.fixture
def acme(tmp_path):
    shutil.copytree(os.path.join(ROOT, "examples", "acme"), tmp_path / "acme")
    return tmp_path


def everything(folder):
    return {os.path.join(w, f): (open(os.path.join(w, f), "rb").read(), os.stat(os.path.join(w, f)).st_mtime_ns) for w, _, fs in os.walk(folder) for f in fs}


# --- describe ---

def test_describe_says_what_exists_today():
    d = Assistant(ROOT).describe()
    assert "No release can run an agent yet." in d["today"] and "](" not in d["today"] and "**" not in d["today"]
    assert [k["kind"] for k in d["kinds"]] == list(checks.KINDS) and {x["driver"] for x in d["drivers"]} == set(drivers.DRIVERS)


@pytest.mark.parametrize("kind", checks.KINDS)
def test_each_kind_has_its_own_fields_and_a_valid_example(kind):
    d = Assistant(ROOT).describe(kind.lower())
    assert d["reference"].startswith(f"## {kind}\n") and "### Status" in d["reference"] and d["reference"].count("\n## ") == 0
    if kind != "Hold":        # examples/ has none, as it isn't kept in git
        assert checks.check_resource(yaml.safe_load(d["example"]), "") == []


def test_what_the_controller_has_is_what_its_code_has():
    """describe and draft say which kinds and drivers are built. If a loop or a driver is added in Go and not in version1.py, this fails."""
    def go(*path):
        return open(os.path.join(ROOT, "src", "controller", *path)).read()
    loops = re.search(r"All = \[\]engine\.Loop\{(.*?)\}", go("loops", "loops.go"), re.S)[1].replace(",", " ").split()
    assert set(loops) - {"Gateways", "Routes"} == HANDLED        # these two are for no kind
    assert set(re.findall(r'^\s+"([a-z0-9-]+)":\s+\w+\.\w+\((?:kube)?\),$', go("cmd", "controller", "main.go"), re.M)) == BEGUN
    d = Assistant(ROOT).describe()
    assert {k["kind"] for k in d["kinds"] if k["controllerHandlesIt"]} == HANDLED and {x["driver"] for x in d["drivers"] if x["begun"]} == BEGUN


def test_a_driver_is_not_said_to_work():
    for n in drivers.DRIVERS:
        d = Assistant(ROOT).describe(n)
        assert "No release can run an agent" in d["today"] and d["begun"] == (n in BEGUN)
    with pytest.raises(Refused, match="nothing named keycloakk.*The kinds are"):
        Assistant(ROOT).describe("keycloakk")


# --- read ---

def test_read_lists_the_resources_and_gives_one(acme):
    a = Assistant(acme)
    r = a.read()
    assert r["problems"] == [] and {"kind": "Platform", "org": None, "name": "default", "file": "acme/platform.yaml"} in r["resources"]
    assert {x["org"] for x in a.read(org="acme")["resources"]} == {None, "acme"} and a.read(org="birch")["resources"] == []
    one = a.read("Org", name="acme")["resources"]
    assert len(one) == 1 and yaml.safe_load(one[0]["yaml"])["kind"] == "Org"
    with pytest.raises(Refused, match="no valid Agent named nobody in acme"):
        a.read("Agent", "acme", "nobody")


def test_what_is_not_ours_never_comes_back(acme):
    secret = "apiVersion: v1\nkind: Secret\nmetadata: { name: login, annotations: { loopstrata.org/hosts: auth.example.net } }\nstringData: { client-secret: made-up-value }\n"
    (acme / "secret.yaml").write_text(secret)
    (acme / "mixed.yaml").write_text(ORG + "---\n" + secret)
    (acme / "broken.yaml").write_text("apiVersion: loopstrata.org/v1alpha1\nkind: Org\nspec: { made-up-value\n")
    (acme / "wrong.yaml").write_text(resource("Org", "cedar", {"displayName": ["made-up-value"], "roles": ["made-up-value!"]}))
    (acme / ".hidden").mkdir()
    (acme / ".hidden" / "org.yaml").write_text(ORG)
    outside = acme.parent / f"{acme.name}-outside.yaml"
    outside.write_text(ORG)
    (acme / "link.yaml").symlink_to(outside)
    a = Assistant(acme)
    r = a.read()
    assert "made-up-value" not in str(r) + str(a.draft([ORG]))
    assert not {"birch", "cedar"} & {x["name"] for x in r["resources"]}
    assert [p.split(":")[0] for p in r["problems"]] == ["broken.yaml", "mixed.yaml", "wrong.yaml, document 1"]


HEAD = "apiVersion: loopstrata.org/v1alpha1\n"
BOMB = "".join(f"    a{i}: &a{i} [{', '.join([f'*a{i - 1}'] * 10)}]\n" if i else "    a0: &a0 [x, x]\n" for i in range(9))


@pytest.mark.parametrize("text", [
    HEAD + "kind: Org\nmetadata:\nspec: {}\n", HEAD + "kind: Org\nmetadata: [made-up-value]\nspec: {}\n", HEAD + "kind: [made-up-value]\nmetadata: { name: x }\nspec: {}\n",
    HEAD + "kind: Org\nmetadata: { name: { password: made-up-value } }\nspec: { displayName: B, roles: [a] }\n", HEAD + "kind: made-up-value\nmetadata: { name: x }\nspec: {}\n",
    ORG + "  made-up-value: 1\n", ORG + "spec: { password: made-up-value }\n", ORG.replace("Birch", "2026-13-45"), ORG.replace("Birch", "!!int made-up-value"),
    ORG + "x: " + "[" * 5000, HEAD + "kind: Org\nmetadata:\n  name: birch\n  labels:\n" + BOMB + "spec: { displayName: B, roles: [a] }\n",
    ORG.replace("birch", "../../x"),
], ids=["no-metadata", "list-metadata", "list-kind", "map-name", "unknown-kind", "unknown-field", "field-twice", "bad-date", "bad-int", "deep", "alias-bomb", "path-name"])
def test_one_bad_resource_is_refused_and_stops_nothing_else(acme, text):
    """In a folder it's named without what it holds, and the rest is still read. In a draft it's an error. Each of these crashed, hung or leaked once."""
    assert not Assistant(acme).draft([text])["valid"]
    (acme / "bad.yaml").write_text(text)
    r = Assistant(acme).read()
    assert len(r["problems"]) == 1 and r["problems"][0].startswith("bad.yaml") and "made-up-value" not in str(r) and len(r["resources"]) > 5
    assert Assistant(acme).draft([ORG])["valid"]


def test_no_file_can_keep_it_waiting(acme):
    os.mkfifo(acme / "pipe.yaml")
    (acme / "large.yaml").write_text("# " + "x" * 1024 * 1024)
    assert [p.split(":")[0] for p in Assistant(acme).read()["problems"]] == ["large.yaml", "pipe.yaml"]


def test_a_path_never_leaves_the_folder(acme):
    """A namespace becomes part of a file's path. The answer once said whether a file outside is there."""
    (acme / "proj").mkdir()
    d = Assistant(acme / "proj").draft([AGENT.replace("namespace: birch", "namespace: ../../acme")])
    assert not d["valid"] and "metadata.namespace" in d["errors"][0] and d["notes"] == []


def test_a_file_that_is_left_out_in_part_is_never_called_deleted(acme):
    (acme / "two.yaml").write_text(TOOL.replace("description", "descriptoin") + "---\n" + TOOL.replace("parcels", "letters"))
    d = Assistant(acme).draft(delete=[{"kind": "Tool", "namespace": "birch", "name": "letters"}])
    assert [f["deleted"] for c in d["changes"] for f in c["files"]] == [False] and any("don't replace or delete the whole file" in n for n in d["notes"])


def test_a_resource_that_is_there_twice_is_named(acme):
    (acme / "more").mkdir()
    (acme / "more" / "orgs.yaml").write_text(resource("Org", "birch", {"displayName": "B", "roles": ["x"]}) + "---\n" + (acme / "acme" / "org.yaml").read_text())
    r = Assistant(acme).read()
    assert any(p.startswith("more/orgs.yaml, document 2: Org acme is in acme/org.yaml already") for p in r["problems"])
    assert sum(x["kind"] == "Org" for x in r["resources"]) == 2


def test_a_hold_in_git_and_a_folder_that_is_too_large_are_refused(acme, monkeypatch):
    (acme / "hold.yaml").write_text(resource("Hold", "stop", {"agent": "a", "reason": "x", "by": "x"}, "acme"))
    assert any("a Hold isn't kept in git" in p for p in Assistant(acme).read()["problems"])
    monkeypatch.setattr("folder.MOST_FILES", 3)
    with pytest.raises(TooMany, match="--folder"):
        Assistant(acme).read()


# --- draft ---

def test_a_new_org_with_a_tool_and_an_agent(acme):
    platform = (acme / "acme" / "platform.yaml").read_text()
    own = platform.replace("    audit-records:", '    birch-tracing: { driver: langfuse, url: "https://langfuse.example.net", credential: { name: birch-tracing } }\n    audit-records:', 1)
    (acme / "acme" / "platform.yaml").write_text(own)
    before = everything(acme)
    org = resource("Org", "birch", {"displayName": "Birch", "roles": ["support", "customer"], "use": {"traces": "birch-tracing"}})
    d = Assistant(acme).draft([org + "---\n" + TOOL, AGENT], used_by=["support"], opens={"parcels.find": ["support"]})
    assert (d["valid"], d["errors"], d["wrongBefore"], d["saved"]) == (True, [], [], False)
    assert [w.split(":")[0] for w in d["warnings"]] == ["Model/qwen3-14b-awq"]        # the shared gateway can't sign in to it, and Birch doesn't use it
    assert "No release can run an agent" in d["today"]        # in each draft: a host's model left it out when only describe() said so
    assert d["rightsAdded"] == ["parcels.find", "claude-haiku-4-5"]
    assert {c["owner"]: [f["path"] for f in c["files"]] for c in d["changes"]} == {
        "Platform admin": ["orgs/birch/org.yaml"], "API and content owners": ["orgs/birch/tools.yaml"], "agent's team": ["orgs/birch/agents/helper.yaml"], "security owner": ["orgs/birch/access-policy.yaml"]}
    assert d["changes"][-1]["role"] == "security-owner" and "helper may use parcels.find (read), for support." in [e["text"] for e in d["changes"][-1]["effect"]]
    assert everything(acme) == before        # nothing was written


def test_what_a_second_org_can_not_share_is_a_warning(acme):
    """Each resource is right by itself, so the draft is valid. But neither Org would get its traces."""
    d = Assistant(acme).draft([ORG])
    assert d["valid"] and [w.split(":")[0] for w in d["warnings"]] == ["Model/qwen3-14b-awq", "Org/acme", "Org/birch"]
    assert "can't sign in to in-house" in d["warnings"][0] and all("can't keep their traces apart" in w for w in d["warnings"][1:])


def test_each_tool_of_a_draft_is_opened(acme):
    d = Assistant(acme).draft([ORG, TOOL, TOOL.replace("parcels", "letters")], opens={"parcels.find": ["support"], "letters.find": ["customer"]})
    text = [e["text"] for c in d["changes"] for e in c["effect"]]
    assert any("role support may use parcels.find" in t for t in text) and any("role customer may use letters.find" in t for t in text)


def test_from_an_empty_folder(tmp_path):
    platform = open(os.path.join(ROOT, "examples", "acme", "platform.yaml")).read()
    d = Assistant(tmp_path).draft([platform])
    assert d["valid"] and [f["path"] for c in d["changes"] for f in c["files"]] == ["platform.yaml"]
    assert d["warnings"] == [] or all("no Platform" not in w for w in d["warnings"])


def test_without_a_platform_it_says_what_was_not_checked(tmp_path):
    """The Tool and the Model don't exist, and nothing can say so: "valid" alone would mislead."""
    assert Assistant(tmp_path).draft([ORG, AGENT])["warnings"][0].startswith("There's no Platform, so")
    (tmp_path / "org.yaml").write_text(ORG)
    d = Assistant(tmp_path).draft([AGENT])
    assert d["warnings"][0].startswith("There's no Platform, so") and d["wrongBefore"] == ["no Platform named default"]


def test_what_is_wrong_is_said_with_its_place(acme):
    a = Assistant(acme)
    d = a.draft([ORG + "---\n" + TOOL, AGENT.replace(IMAGE, "registry.example.net/support:latest")])
    assert not d["valid"] and d["changes"] == [] and d["errors"][0].startswith("Document 3: Agent/helper: spec.image")
    assert any("parcels.find" in w for w in a.draft([ORG, AGENT])["warnings"])        # the Tool isn't there
    for text, why in (("kind: [\n", "Document 1: line "), ("kind: Agent\n", "Document 1: it needs the apiVersion"), (ORG + "--- # next\n" + TOOL, "a line that has only ---"), (ORG + "---\n" + ORG, "Org birch is in this draft already"),
                      (resource("Hold", "stop", {"agent": "a", "reason": "x", "by": "x"}, "acme"), "a Hold isn't kept in git")):
        assert why in str(a.draft([text])["errors"])
    assert a.draft([(ORG + "---\n" + TOOL).replace("\n", "\r\n")])["valid"]


@pytest.mark.parametrize("ask, why", [
    ({}, "at least one"), ({"resources": ["# only a comment\n"]}, "at least one"), ({"resources": ["x" * 300_000]}, "at most 256 KiB"), ({"resources": ["---\n" * 200]}, "at most 100 resources"),
    ({"resources": [ORG, ORG.replace("birch", "cedar")]}, "for one Org, and this has birch, cedar"),
    ({"resources": [ORG], "delete": [{"kind": "Org", "name": "birch"}]}, "both changes and deletes Org birch"),
    ({"delete": [{"kind": "agent", "namespace": "acme", "name": "x"}]}, "no valid agent acme/x to delete"),
    ({"resources": [ORG, TOOL], "used_by": ["support"]}, "used_by names"), ({"resources": [ORG, AGENT], "used_by": []}, "used_by names"),
    ({"resources": [TOOL], "opens": {"orders.find": ["support"]}}, "orders.find isn't one"),
])
def test_what_makes_no_sense_is_refused(acme, ask, why):
    with pytest.raises(Refused, match=why):
        Assistant(acme).draft(**ask)


def test_the_policy_it_makes_is_checked_too(acme):
    d = Assistant(acme).draft([ORG, TOOL, AGENT], used_by=["Not a role!"])
    assert not d["valid"] and "AccessPolicy/default: spec.agents.helper.roles" in d["errors"][0]


def test_an_agent_that_is_open_to_everybody_says_so(acme):
    effect = [e["text"] for c in Assistant(acme).draft([ORG, TOOL, AGENT])["changes"] for e in c["effect"]]
    assert "helper is open to every role of birch." in effect


def test_deleting_says_who_uses_it(acme):
    d = Assistant(acme).draft(delete=[{"kind": "Model", "name": "claude-haiku-4-5", "namespace": None}])
    assert any(e["level"] == "high" and "Removes the Model claude-haiku-4-5, used by" in e["text"] for c in d["changes"] for e in c["effect"]) and d["warnings"]


def test_what_version_1_refuses_is_said(acme):
    later = resource("Agent", "worker", {"image": IMAGE, "archetype": "task"}, "birch")
    assert any("Agent birch/worker uses what comes after version 1" in n for n in Assistant(acme).draft([ORG, later])["notes"])
    assert Assistant(acme).draft([ORG])["notes"] == []


def test_what_is_not_built_yet_is_said(acme):
    """The effect says that the agent must pass the Eval before anyone uses it. Today it would then never start."""
    gated = AGENT + "  evals: [{ name: answers, blocks: true }]\n"
    notes = Assistant(acme).draft([ORG, TOOL, gated])["notes"]
    assert notes == ["Agent birch/helper needs what the controller can't do yet: Evals that block a revision, so it never starts."]


def test_a_file_that_was_left_out_is_not_taken_for_a_new_one(acme):
    (acme / "orgs" / "birch").mkdir(parents=True)
    (acme / "orgs" / "birch" / "org.yaml").write_text(ORG.replace("roles", "rolls"))
    notes = Assistant(acme).draft([ORG])["notes"]
    assert any(n.startswith("Not looked at: orgs/birch/org.yaml") for n in notes) and any("is in the folder already" in n for n in notes)


# --- over MCP ---

async def session(client):
    async with client:
        tools = {t.name: t for t in (await client.list_tools()).tools}
        good = await client.call_tool("draft", {"resources": [ORG], "delete": []})
        bad = await client.call_tool("read", {"kind": "Nonsense"})
        return tools, good, bad, client.instructions


def check_session(tools, good, bad, instructions):
    assert set(tools) == {"describe", "read", "draft"} and all(t.annotations.read_only_hint and t.description for t in tools.values())
    assert not good.is_error and json.loads(good.content[0].text)["valid"] is True
    assert bad.is_error and "There's no kind Nonsense" in bad.content[0].text
    assert "save nothing" in instructions
    assert "folder" not in str([t.input_schema["properties"].keys() for t in tools.values()])        # the model can't choose another


def test_over_mcp(acme):
    check_session(*asyncio.run(session(Client(build(acme)))))


def test_as_a_host_starts_it(acme):
    """A process of its own, started in the folder with the resources."""
    start = StdioServerParameters(command=sys.executable, args=[os.path.join(ROOT, "src", "assistant", "server.py")], cwd=str(acme))
    check_session(*asyncio.run(session(Client(stdio_client(start)))))
