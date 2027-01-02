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


@pytest.mark.parametrize("version, events, known, hit", [
    ("4.39.7", [{"introduced": "2.26.11"}], "< 3.0.0", False),
    ("3.0.0", [{"introduced": "2.26.11"}], "< 3.0.0", False),
    ("2.27.0", [{"introduced": "2.26.11"}], "< 3.0.0", True),
    ("2.26.10", [{"introduced": "2.26.11"}], "< 3.0.0", False),
    ("4.39.7", [{"introduced": "2.26.11"}], "<= 2.9.0", True),        # nobody said that a newer one is good
    ("4.39.7", [{"introduced": "2.26.11"}], "< next", True),
    ("4.39.7", [{"introduced": "2.26.11"}], "> 1.0.0, < 3.0.0", True),
    ("4.39.7", [{"introduced": "2.26.11"}], None, True),
    ("4.39.7", [], "< 3.0.0", True),
    ("3.5.0", [{"introduced": "3.0.0"}, {"fixed": "3.6.0"}], "< 3.1.0", True),        # the usual field counts first
    ("3.5.0", [{"introduced": "3.0.0"}, {"last_affected": "3.5.0"}], "< 3.1.0", True),
])
def test_the_end_of_a_range_can_be_in_githubs_own_field(version, events, known, hit):
    flaw = {"affected": [{"package": {"ecosystem": v.ACTIONS, "name": "o/a"}, "ranges": [{"type": "ECOSYSTEM", "events": events}],
                          "database_specific": {"last_known_affected_version_range": known}}]}
    assert v.has(flaw, "o/a", version) == hit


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


# The published images. Trivy and the registry are stand-ins.

def report(architecture="amd64", packages=("tzdata",), modules=("stdlib",), flaws=(), **os_):
    return {"Metadata": {"ImageConfig": {"architecture": architecture}, "OS": os_}, "Results": [
        {"Class": "os-pkgs", "Type": "debian", "Packages": [{"Name": n} for n in packages], "Vulnerabilities": list(flaws)},
        {"Class": "lang-pkgs", "Type": "gobinary", "Packages": [{"Name": n} for n in modules]}]}


def test_a_scan_gives_each_flaw():
    found = {"VulnerabilityID": "CVE-2026-11111", "PkgName": "tzdata", "InstalledVersion": "2026f", "Title": "It stops.", "Severity": "HIGH"}
    assert v.read_scan("a", "linux/amd64", report(flaws=[found])) == [("CVE-2026-11111", "tzdata", "2026f", "It stops. [high]")]
    assert v.read_scan("a", "linux/amd64", report()) == []


@pytest.mark.parametrize("bad", [{}, {"Metadata": {"ImageConfig": {"architecture": "amd64"}}}, report("arm64"), report(packages=()), report(modules=()), report(EOSL=True)])
def test_a_scan_that_saw_too_little_is_refused(bad):
    with pytest.raises(v.Refused):
        v.read_scan("a", "linux/amd64", bad)


class Registry:
    """`released` is the tags of the controller, and `missing` the packages that nobody can read."""
    released, missing = ["v0.2.0", "v0.10.0", "latest"], ()

    def __init__(self, package):
        self.package = package

    def tags(self):
        return self.released

    def manifest(self, tag):
        if self.package in self.missing:
            raise v.images.Refused("no such image")
        return {"manifests": [{"platform": {"os": "linux", "architecture": a}} for a in ("amd64", "arm64")]}, f"sha256:{tag}"


def registry(**changes):
    return type("Changed", (Registry,), changes)


def test_each_program_and_platform_is_scanned():
    names = [name for _, name, _, _ in v.to_scan(registry())]
    assert len(names) == len(set(names)) == 16 and "reader:v0.10.0 linux/arm64" in names and "agent-proxy-daily:main linux/amd64" in names


def test_a_program_without_a_release_yet():
    names = {name.split(":")[0] for _, name, _, _ in v.to_scan(registry(released=["v0.2.0"], missing=("agent-proxy", "identity-broker")))}
    assert names == {"controller", "reader", *(f"{p}-daily" for p in v.images.PROGRAMS)}


@pytest.mark.parametrize("changes", [
    {"released": None}, {"released": ["latest"]}, {"missing": ("reader",)}, {"missing": ("reader-daily",)},
    {"released": ["v0.3.0"], "missing": ("agent-proxy",)}, {"manifest": lambda self, tag: ({}, "sha256:a")},
])
def test_an_image_that_cant_be_read_is_refused(changes):
    with pytest.raises(v.Refused):
        v.to_scan(registry(**changes))


def test_trivy_that_fails_is_refused(monkeypatch):
    for program in ("false", "/no/such/program"):
        monkeypatch.setattr(v, "TRIVY", program)
        with pytest.raises(v.Refused):
            v.trivy("version")


def test_an_old_database_is_refused():
    now = datetime.datetime(2027, 1, 1, tzinfo=datetime.timezone.utc)
    v.fresh('{"VulnerabilityDB": {"UpdatedAt": "2026-12-30T07:18:06.2Z"}}', now)
    for version in ("{}", '{"VulnerabilityDB": {"UpdatedAt": "2026-12-28T07:18:06.2Z"}}'):
        with pytest.raises(v.Refused):
            v.fresh(version, now)


@pytest.mark.parametrize("kinds, state, says", [
    ([v.RELEASED], "Fixed by #1, 2026-12-21", "still in an image"),
    ([v.RELEASED], "Fixed by #1, 2026-12-21. In releases, accepted until 2026-12-31: why", "still in an image"),
    ([v.RELEASED], "Fixed by #1, 2026-12-21. In releases, accepted until 2027-01-01: why", None),
    ([v.RELEASED, v.DAILY], "Fixed by #1, 2026-12-21. In releases, accepted until 2027-01-01: why", "still in an image"),
    ([v.RELEASED, "Go"], "Fixed by #1, 2026-12-21. In releases, accepted until 2027-01-01: why", "is back"),
    ([v.DAILY], "Accepted until 2027-01-01: why", None),
    ([v.DAILY], "Open", "is open"),
])
def test_a_flaw_in_an_image(kinds, state, says):
    places = {(kind, "a", "1"): {"here"} for kind in kinds}
    lines = v.problems([FLAW | {"parts": set(places)}], v.listed(row(state)), places, TODAY)
    assert [says in line for line in lines] == ([True] if says else [])


@pytest.mark.parametrize("state", ["Fixed by #1, 2026-12-21. In releases, accepted until 2027-01-01", "Fixed by #1, 2026-12-21. In releases: why"])
def test_a_release_needs_a_day_and_a_reason(state):
    with pytest.raises(v.Refused):
        v.listed(row(state))


def test_without_a_scan_a_flaw_of_an_image_may_stay_open():
    assert v.problems([], v.listed(row("Open")), {}, TODAY, scanned=False) == []


def test_a_failed_scan_fails_the_check_and_shows_the_other_result(monkeypatch, capsys):
    def no(now):
        raise v.Refused("no scan")
    monkeypatch.setattr(v, "scan", no)
    monkeypatch.setattr(v, "flaws", lambda used: [FLAW | {"parts": {next(iter(used))}}])
    monkeypatch.setattr(v.sys, "argv", ["vulnerabilities.py", "--images"])
    with pytest.raises(SystemExit) as end:
        v.main()
    assert "Images not checked: no scan" in str(end.value) and "CVE-2026-11111" in str(end.value)


def test_the_scanner_is_fixed_and_dependabot_moves_it():
    assert re.search(r"^FROM ghcr\.io/aquasecurity/trivy:\d+\.\d+\.\d+@sha256:[0-9a-f]{64}$", (ROOT / "src/release/scanner/Dockerfile").read_text(), re.M)
    updates = yaml.safe_load((ROOT / ".github/dependabot.yml").read_text())["updates"]
    assert [u for u in updates if u["package-ecosystem"] == "docker" and u.get("directory") == "/src/release/scanner"]
