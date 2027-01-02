"""codeql.yaml and fuzz.yaml: do they scan and try everything, and does a public log stay without the input that breaks something?"""
import importlib.util
import os
import re
import subprocess
import sys
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).parents[2]
WORKFLOWS = ROOT / ".github/workflows"
CODEQL = yaml.safe_load((WORKFLOWS / "codeql.yaml").read_text())
FUZZ = yaml.safe_load((WORKFLOWS / "fuzz.yaml").read_text())
spec = importlib.util.spec_from_file_location("fuzz", ROOT / "tests/fuzz.py")
fuzz = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fuzz)


def test_every_language_here_is_scanned():
    scanned = {m["language"] for m in CODEQL["jobs"]["scan"]["strategy"]["matrix"]["include"]}
    files = subprocess.run(["git", "ls-files"], cwd=ROOT, check=True, capture_output=True, text=True).stdout.splitlines()
    of = {".go": "go", ".py": "python", ".js": "javascript-typescript", ".mjs": "javascript-typescript", ".ts": "javascript-typescript"}
    assert scanned == {of[Path(f).suffix] for f in files if Path(f).suffix in of} | {"actions"}
    # What CodeQL could scan too. If a file of one comes, its language must be added.
    assert not [f for f in files if Path(f).suffix in {".c", ".cc", ".cpp", ".cs", ".java", ".kt", ".rb", ".rs", ".swift"}]


def test_every_pull_request_is_scanned():
    on = CODEQL[True]           # YAML reads the key `on` as true
    assert "pull_request" in on and on["pull_request"] is None      # no filter: main waits for the result of each one
    assert on["push"] == {"branches": ["main"]} and len(on["schedule"]) == 1
    assert "if" not in CODEQL["jobs"]["scan"]


def test_the_rule_that_is_left_out_has_no_use_here():
    init = next(s["with"] for s in CODEQL["jobs"]["scan"]["steps"] if "codeql-action/init" in s.get("uses", ""))
    assert yaml.safe_load(init["config"]) == {"query-filters": [{"exclude": {"id": "go/log-injection"}}]}
    # Each program of ours makes its own logger, and it writes JSON.
    mains = [ROOT / "src" / p for p in ("controller/cmd/controller", "controller/cmd/reader", "proxy/cmd/agent-proxy", "broker/cmd/identity-broker")]
    assert all("slog.New(slog.NewJSONHandler(" in (m / "main.go").read_text() for m in mains)
    for f in (f for f in ROOT.glob("src/**/*.go") if not f.name.endswith("_test.go")):
        text = f.read_text()
        assert "NewTextHandler" not in text and '"log"\n' not in text, f
        assert len(re.findall(r"slog\.New\(", text)) == text.count("slog.New(slog.NewJSONHandler("), f


def test_every_fuzz_test_runs_at_night():
    assert sorted(FUZZ["jobs"]["fuzz"]["strategy"]["matrix"]["test"]) == sorted(fuzz.tests())
    assert len(fuzz.tests()) >= 6


def test_the_night_hides_what_a_test_wrote():
    run = FUZZ["jobs"]["fuzz"]["steps"][-1]["run"]
    assert "tests/fuzz.py --hide" in run
    minutes = float(re.search(r"--minutes (\S+)", run)[1])
    assert minutes >= 5 and FUZZ["jobs"]["fuzz"]["timeout-minutes"] >= 2 * minutes
    # No other step can hand the input to the public: an artifact and a cache can be read by others.
    assert not [s for s in FUZZ["jobs"]["fuzz"]["steps"] if re.search("artifact|cache@", s.get("uses", ""))]


def test_the_same_version_of_go_everywhere():
    found = {v for f in WORKFLOWS.glob("*.yaml") for v in re.findall(r'go-version: "([^"]+)"', f.read_text())}
    assert len(found) == 1


GO = """#!/bin/sh
cat <<'END'
{}
END
exit {}
"""


@pytest.mark.parametrize("output, code, passes, says", [
    ("fuzz: elapsed: 0s, execs: 0 (0/sec)\nfuzz: elapsed: 1m0s, execs: 900 (15/sec), new interesting: 2 (total: 9)\nPASS", 0, True, "nothing found"),
    ("fuzz: elapsed: 3s, execs: 9 (3/sec)\n--- FAIL: FuzzRead\n    SECRET INPUT", 1, False, "failed"),
    ("testing: warning: no fuzz tests to fuzz\nPASS", 0, False, "ran for 0 of 60 seconds"),
    ("fuzz: elapsed: 42s, execs: 9 (3/sec)\nPASS SECRET INPUT", 0, False, "ran for 42 of 60 seconds"),
])
def test_what_the_script_says(tmp_path, output, code, passes, says):
    (tmp_path / "go").write_text(GO.format(output, code))
    (tmp_path / "go").chmod(0o755)
    env = {"PATH": f"{tmp_path}{os.pathsep}/usr/bin:/bin"}

    def script(*options):
        return subprocess.run([sys.executable, ROOT / "tests/fuzz.py", *options], env=env, capture_output=True, text=True)

    hidden, shown = script("--hide", "FuzzRead"), script("FuzzRead")
    for done in (hidden, shown):
        assert (done.returncode == 0) == passes and f"FuzzRead: {says}" in done.stdout
    assert hidden.stdout.count("\n") == 1 and "SECRET" not in hidden.stdout + hidden.stderr
    assert output in shown.stdout


def test_a_name_that_no_fuzz_test_has_is_refused():
    done = subprocess.run([sys.executable, ROOT / "tests/fuzz.py", "FuzzNothing"], capture_output=True, text=True)
    assert done.returncode != 0 and "no such fuzz test: FuzzNothing" in done.stderr
