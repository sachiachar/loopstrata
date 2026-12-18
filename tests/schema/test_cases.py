"""The cases shared with the controller's Go tests are complete and up to date. Run: uv run pytest tests/schema"""
import ast
import copy
import json
import os
import re

import pytest

import cases
import drivers
import findings
import model
import references
from checks import KINDS, check_resource, revision_hash
from generate import ROOT
from test_model import EXAMPLES, FEATURES, REFERENCES, agents_made, example, key, limit, namesake, namesake_tool, spec

SHARED = {n: json.loads(text) for n, text in cases.on_disk().items()}
BASE, HASHES = SHARED.pop("base.json", {"resources": []})["resources"], SHARED.pop("hashes.json", [])


def test_the_files_are_up_to_date():
    disk, wanted = cases.on_disk(), cases.files()
    assert sorted(n for n in disk.keys() | wanted.keys() if disk.get(n) != wanted.get(n)) == [], "run: uv run python tests/schema/cases.py"


def in_order(found):
    """As both languages compare them: in any order, and without the words of a schema library."""
    return sorted((json.dumps({**f, "message": None if f["reason"] == "ConfigInvalid" else f["message"]}, sort_keys=True) for f in found))


@pytest.mark.parametrize("file", SHARED)
def test_a_case_gives_its_findings(file):
    """Only from what the files hold, as the Go tests do it."""
    c, docs = SHARED[file], {key(d): d for d in copy.deepcopy(BASE)}
    for d in c["remove"]:
        del docs[(d["kind"], d["namespace"], d["name"])]
    docs.update({key(d): d for d in c["put"]})
    found = cases.findings(list(docs.values()), c.get("withoutFeature"))
    assert in_order(vars(f) for f in found) == in_order(c["findings"])
    # A controller lists the resources from a cache, in no fixed order.
    assert in_order(vars(f) for f in cases.findings(list(docs.values())[::-1], c.get("withoutFeature"))) == in_order(c["findings"])


@pytest.mark.parametrize("file", [n for n, c in SHARED.items() if any(f["reason"] == "TokensNotAccepted" for f in c["findings"])])
def test_what_takes_every_orgs_issuer_can_be_shared(file, monkeypatch):
    """No driver has org-issuers yet. One that has it can serve Orgs of any issuer, so nothing else is said of them."""
    for name, d in drivers.DRIVERS.items():
        if {"models", "tools", "code"} & set(d["parts"]):
            monkeypatch.setitem(drivers.DRIVERS, name, {**d, "features": [*d["features"], "org-issuers"]})
    c, docs = SHARED[file], {key(d): d for d in copy.deepcopy(BASE)}
    docs.update({key(d): d for d in c["put"]})
    assert in_order(vars(f) for f in cases.findings(list(docs.values()))) == in_order(f for f in c["findings"] if f["reason"] != "TokensNotAccepted")


def test_a_hash_is_its_specs():
    assert len(HASHES) >= 10 and [revision_hash(h["spec"]) for h in HASHES] == [h["hash"] for h in HASHES]


@pytest.mark.parametrize("settings", [h["spec"] for h in HASHES])
def test_what_has_a_hash_can_be_checked(settings):
    """Also an integer of more than 64 bits, which the API server takes."""
    agent = example("Agent", "service-agent")
    agent["spec"].update(settings)
    assert check_resource(agent, "test") == []


def test_a_price_of_more_than_64_bits_can_be_checked():
    m = example("Model", "claude-haiku-4-5")
    m["spec"]["price"] = {"input": 1, "output": 10**25}
    assert check_resource(m, "test") == []


def test_a_rule_that_fails_is_reported(monkeypatch):
    monkeypatch.setitem(KINDS["Model"], "root_rules", [("self.spec.nothing > 1", "never said")])
    (wrong,) = check_resource(example("Model", "claude-haiku-4-5"), "test")
    assert "rule 'self.spec.nothing > 1' failed" in wrong


def test_a_finding_names_no_other_org():
    """Everyone sees a Model, and who looks after one Org sees that Org's status."""
    for c in SHARED.values():
        orgs = {d["metadata"]["name"] for d in BASE + c["put"] if d["kind"] == "Org"}
        for f in c["findings"]:
            own = f["name"] if f["kind"] == "Org" else f["org"]
            assert not (orgs - {own}) & set(re.findall(r"[\w-]+", f["message"])), f


def test_a_case_still_shows_its_mistake():
    """The files have every default, which the tests in test_model.py may leave out."""
    expected = {name: words for name, _, words in REFERENCES} | {f"{driver} without {feature}": words for driver, feature, words, *_ in FEATURES}
    said = {c["name"]: [str(findings.Finding(**f)) for f in c["findings"]] for c in SHARED.values()}
    assert [n for n, words in expected.items() if not any(words in s for s in said[n])] == []


def test_a_finding_is_about_a_resource():
    for c in SHARED.values():
        for f in c["findings"]:
            assert f["condition"] is None or f["condition"] in model.CONDITIONS[f["kind"]], f
            assert (f["org"] is None) == (KINDS[f["kind"]]["scope"] == "Cluster"), f
            assert f["message"] and re.fullmatch("([A-Z][a-z]+)+", f["reason"]), f


def test_every_reason_has_a_case_and_is_in_the_docs():
    """A reason is the second of the three that each `say(…)` takes in references.py."""
    tree = ast.parse(open(references.__file__).read())
    calls = [n for n in ast.walk(tree) if isinstance(n, ast.Call) and len(n.args) == 3 and (getattr(n.func, "id", "") == "say" or getattr(getattr(n.func, "func", None), "id", "") == "about")]
    given = {n.args[1].value for n in calls} | {"NoPlatform"}
    assert len(calls) > 50
    assert given == {f["reason"] for c in SHARED.values() for f in c["findings"]}, "add to REFERENCES what gives each of these"

    doc = open(os.path.join(ROOT, "docs", "CONTROLLER.md")).read()
    table = doc.split("### The reasons\n")[1].split("\n#")[0]
    rows = re.findall(r"^\| `(\w+)` \| .+ \| (Both|Controller) \|$", table, re.M)
    assert len(rows) == len(dict(rows)) == table.count("\n| `")
    assert {r for r, by in rows if by == "Both"} == given, "docs/CONTROLLER.md#the-reasons: those that the checks give"
    # What the summing up of conditions writes itself.
    go = open(os.path.join(ROOT, "src", "controller", "status", "status.go")).read()
    written = set(re.findall(r'Judged\{\w+, "(\w+)"', go))
    assert "Held" in written and written <= {r for r, by in rows if by == "Controller"}, "docs/CONTROLLER.md#the-reasons: those that status.go writes"
    elsewhere = set(re.findall(r"reason(?: is)?\s`(\w+)`", doc))
    assert len(elsewhere) > 10 and elsewhere <= set(dict(rows)), "docs/CONTROLLER.md#the-reasons: every reason that the rest of it names"


def found_with(*changes):
    docs = copy.deepcopy(EXAMPLES)
    for change in changes:
        change(docs)
    return references.check_references(docs)


def test_a_finding_says_which_org():
    assert {(f.org, f.name) for f in found_with(namesake)} == {("globex", "service-agent")}


def test_a_tool_that_takes_a_memorys_name_is_reported():
    """In either order, beside what its operations would have hidden. Never the Tool that the controller makes."""
    for order in (("Memory", "Tool"), ("Tool", "Memory")):
        found = [(f.kind, f.name, f.condition, f.reason) for f in found_with(lambda ds: namesake_tool(ds, *order))]
        assert sorted(found) == [("Agent", "scheduled-agent", "Granted", "NeedsUser"), ("Agent", "scheduled-agent", "Recoverable", "NotRepeatable"),
                                 ("Tool", "memory-notes", "Published", "NameTaken")]
    assert SHARED["the-tools-that-the-controller-makes.json"]["findings"] == []
    assert SHARED["a-tool-named-like-a-memorys-where-there-is-no-such-memory.json"]["findings"] == []


def test_the_oldest_agents_stay_within_the_limit():
    assert found_with(lambda ds: limit(ds, 6)) == []
    found = found_with(lambda ds: limit(ds, 4), lambda ds: agents_made(ds, "first-stage", "scheduled-agent", "service-agent"))
    assert [(f.name, f.condition, f.reason) for f in found] == [("scheduled-agent", "Granted", "OverLimit"), ("service-agent", "Granted", "OverLimit")]


def test_which_agents_are_the_newest_is_never_guessed():
    """One without its time, as in git or just made, and no Agent is named."""
    def no_time(docs):
        agents_made(docs)
        next(d for d in docs if d["kind"] == "Agent")["metadata"]["creationTimestamp"] = None
    assert [(f.kind, f.name, f.condition, f.reason) for f in found_with(lambda ds: limit(ds, 4), no_time)] == [("Org", "acme", None, "OverLimit")]


def test_an_eval_that_only_reports_holds_nothing_back():
    for blocks, condition in ((True, "GatePassed"), (False, None)):
        found = found_with(lambda ds: spec(ds, "Agent", "service-agent").update(evals=[{"name": "nothing", "blocks": blocks}]))
        assert [(f.condition, f.reason) for f in found] == [(condition, "NotFound")]
