"""src/release/vulnerabilities.py: what it reads, and which flaws it reports. OSV is a stand-in."""
import datetime
import re
from pathlib import Path

import pytest
import yaml

from release import vulnerabilities as v

ROOT = Path(__file__).parents[2]
TODAY = datetime.date(2027, 1, 1)
PART = ("Go", "example.net/a", "1.0.0")
USED = {PART: {"src/a/go.mod"}}
FLAW = {"numbers": {"CVE-2026-11111", "GO-2026-1111"}, "parts": {PART}, "text": "It stops."}


def row(state, number="CVE-2026-11111"):
    return f"| Flaw | State |\n|---|---|\n| [{number}](https://example.net) | {state} |\n"


@pytest.mark.parametrize("text, says", [
    ("", "isn't in docs/VULNERABILITIES.md"),
    (row("Open"), "is open"),
    (row("Fixed by #1, 2026-12-21"), "is back"),
    (row("Accepted until 2026-12-31: no fix yet"), "only until 2026-12-31"),
])
def test_a_flaw_is_reported(text, says):
    [line] = v.problems([FLAW], v.listed(text), USED, TODAY)
    assert says in line and "CVE-2026-11111" in line and "src/a/go.mod" in line


@pytest.mark.parametrize("number", ["CVE-2026-11111", "GO-2026-1111"])
def test_an_accepted_flaw_passes_until_its_day(number):
    assert v.problems([FLAW], v.listed(row("Accepted until 2027-01-01: no fix yet", number)), USED, TODAY) == []


def test_a_flaw_that_is_gone():
    assert v.problems([], v.listed(row("Fixed by #1, 2026-12-21")), USED, TODAY) == []
    assert "what fixed it" in v.problems([], v.listed(row("Open")), USED, TODAY)[0]


@pytest.mark.parametrize("text", [
    row(""), row("Done"), row("Fixed by #1"), row("Accepted until 2027-03-31"), row("Accepted until 2027-02-31: why"), row("Accepted: why"),
    row("Open") + row("Open"),
])
def test_a_row_that_says_too_little_is_refused(text):
    with pytest.raises(v.Refused):
        v.listed(text)


def test_go_mod():
    assert v.go_mod("""module a
go 1.27.0
require example.net/one v1.0.0
require (
	example.net/two v2.0.0 // indirect
	example.net/moved v0.1.0
	example.net/ours v0.0.0
)
replace example.net/ours => ../ours
replace (
	example.net/moved => example.net/new v0.2.0
)
""") == {("example.net/one", "1.0.0"), ("example.net/two", "2.0.0"), ("example.net/new", "0.2.0")}


def test_osv_is_asked_for_each_page_and_one_flaw_is_reported_once():
    def ask(path, body=None):
        if path == "querybatch":
            return {"results": [{"vulns": [{"id": "GHSA-aaaa-bbbb-cccc"}, {"id": "GO-2026-3"}]} if "page_token" in q else
                                {"vulns": [{"id": "GO-2026-1"}], "next_page_token": "2"} for q in body["queries"]]}
        return {"vulns/GO-2026-1": {"id": "GO-2026-1", "aliases": ["CVE-2026-11111"]},
                "vulns/GHSA-aaaa-bbbb-cccc": {"id": "GHSA-aaaa-bbbb-cccc", "aliases": ["CVE-2026-11111"], "summary": "It stops."},
                "vulns/GO-2026-3": {"id": "GO-2026-3", "withdrawn": "2026-12-01T00:00:00Z"}}[path]
    assert v.flaws(USED, ask) == [
        {"numbers": {"GO-2026-1", "GHSA-aaaa-bbbb-cccc", "CVE-2026-11111"}, "parts": {PART}, "text": "It stops."}]


@pytest.mark.parametrize("version, events, hit", [
    ("45.0.0", [{"introduced": "0"}, {"fixed": "46.0.1"}], True),
    ("46.0.1", [{"introduced": "0"}, {"fixed": "46.0.1"}], False),
    ("3.9.9", [{"introduced": "4.0.0"}, {"fixed": "4.1.3"}], False),
    ("4.1", [{"introduced": "4.0.0"}, {"last_affected": "4.1.0"}], True),
    ("4.1.1", [{"introduced": "4.0.0"}, {"last_affected": "4.1.0"}], False),
    ("9.0.0", [{"introduced": "0"}], True),
    ("9.0.0", [{"introduced": "0"}, {"fixed": "next"}], True),         # can't be compared: a person must look
    ("9.0.0", [], True),
])
def test_an_action_is_asked_for_without_its_version(version, events, hit):
    part = (v.ACTIONS, "o/a", version)

    def ask(path, body=None):
        if path == "querybatch":
            assert body["queries"] == [{"package": {"ecosystem": v.ACTIONS, "name": "o/a"}}]
            return {"results": [{"vulns": [{"id": "GHSA-aaaa-bbbb-cccc"}]}]}
        return {"id": "GHSA-aaaa-bbbb-cccc", "affected": [
            {"package": {"ecosystem": v.ACTIONS, "name": "o/a"}, "ranges": [{"type": "ECOSYSTEM", "events": events}]}]}
    assert bool(v.flaws({part: {"x"}}, ask)) == hit


def test_an_answer_that_is_too_short_is_refused():
    with pytest.raises(v.Refused):
        v.flaws(USED, lambda path, body=None: {"results": []})


def test_this_repository():
    used = v.parts()
    assert {e for e, _, _ in used} == {"PyPI", "Go", "GitHub Actions"}
    files = {f for where in used.values() for f in where}
    assert {"uv.lock", "src/controller/go.mod", "src/controller/Dockerfile", ".github/workflows/checks.yaml"} <= files
    actions = {a for path in (ROOT / ".github/workflows").glob("*.yaml") for a in re.findall(r"uses: ([\w.-]+/[\w.-]+)", path.read_text())}
    assert actions == {n for e, n, _ in used if e == "GitHub Actions"}, "write each action as owner/name@<commit>  # v1.2.3"
    assert v.listed((ROOT / v.LIST).read_text())


def test_dependabot_watches_each_go_module():
    updates = yaml.safe_load((ROOT / ".github/dependabot.yml").read_text())["updates"]
    [watched] = [u["directories"] for u in updates if u["package-ecosystem"] == "gomod"]
    modules = {"/" + str(p.parent.relative_to(ROOT)) for folder in ("src", "tests") for p in (ROOT / folder).rglob("go.mod")}
    assert set(watched) == modules
