"""checks.yaml splits the slow tests over jobs. Does each test still run, and does "Checks passed" wait for every job?"""
import os
import re
import subprocess
import sys
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).parents[2]
JOBS = yaml.safe_load((ROOT / ".github/workflows/checks.yaml").read_text())["jobs"]
LOOPS = [n for f in sorted((ROOT / "src/controller/loops").glob("*_test.go"))
         for n in re.findall(r"^func ((?:Test|Example|Fuzz)\w*)\(", f.read_text(), re.M) if n != "TestMain"]


def split(part, parts, names):
    listed = "\n".join([*names, "ok  \tloopstrata.org/controller/loops\t9.1s"])
    return subprocess.run([sys.executable, ROOT / "tests/split.py", str(part), str(parts)], input=listed, capture_output=True, text=True)


def test_each_test_of_the_loops_is_in_one_part():
    parts = JOBS["loops"]["strategy"]["matrix"]["part"]
    many = next(s["env"]["PARTS"] for s in JOBS["loops"]["steps"] if "PARTS" in s.get("env", {}))
    assert parts == list(range(1, many + 1)) and f"of {many})" in JOBS["loops"]["name"]
    patterns = [split(p, many, LOOPS).stdout.strip() for p in parts]
    assert len(LOOPS) > 200
    for name in [*LOOPS, "TestNew"]:
        assert sum(bool(re.search(p, name)) for p in patterns) == (name != "TestNew"), name


def test_a_new_test_gets_a_part():
    assert sum("TestNew" in split(p, 4, [*LOOPS, "TestNew"]).stdout for p in range(1, 5)) == 1


@pytest.mark.parametrize("part, names", [(1, []), (1, LOOPS[:3]), (0, LOOPS), (5, LOOPS)])
def test_a_part_with_nothing_to_run_is_refused(part, names):
    done = split(part, 4, names)
    assert done.returncode != 0 and "nothing to run" in done.stderr and not done.stdout


def test_the_folder_left_out_of_one_job_has_its_own():
    assert {m["pytest"] for m in JOBS["checks"]["strategy"]["matrix"]["include"]} == {"tests/cluster", "--ignore=tests/cluster"}
    assert any("grep -v '^loopstrata.org/controller/loops$'" in s.get("run", "") for s in JOBS["go"]["steps"])


def test_checks_passed_needs_every_job():
    job = JOBS["passed"]
    others = set(JOBS) - {"passed"}
    assert set(job["needs"]) == others and job["if"] == "always()"
    assert {f"${{{{ needs.{n}.result }}}}" for n in others} <= set(job["env"].values())

    env_of = {n: next(k for k, v in job["env"].items() if v == f"${{{{ needs.{n}.result }}}}") for n in others}

    def passes(code, documents, /, **results):      # `documents` is a job's name too
        env = {"PATH": "/usr/bin:/bin", "CODE": code, "DOCUMENTS": documents, **{env_of[n]: r for n, r in results.items()}}
        return subprocess.run(["bash", "-e", "-c", job["steps"][0]["run"]], env=env, capture_output=True).returncode == 0

    # What changed, and the jobs that must run then.
    must = {("true", "false"): others - {"documents"}, ("false", "true"): {"changes", "documents"}, ("false", "false"): {"changes"}}
    for changed, jobs in must.items():
        right = {n: "success" if n in jobs else "skipped" for n in others}
        assert passes(*changed, **right), changed
        for name in others:
            for bad in {"failure", "cancelled", "skipped" if name in jobs else "failure"}:
                assert not passes(*changed, **{**right, name: bad}), (changed, name, bad)
        for other in {("true", "false"), ("false", "true"), ("false", "false"), ("true", "true"), ("", ""), ("false", "")} - {changed}:
            assert not passes(*other, **right), (changed, other)


@pytest.mark.parametrize("files, code, documents", [
    (["docs/API.md"], "false", "true"),
    ([".claude/skills/driver-new/SKILL.md"], "false", "true"),
    (["src/controller/README.md"], "false", "true"),
    (["site/index.html"], "false", "true"),
    (["site/api/contact.mjs"], "false", "true"),
    ([".github/CODEOWNERS"], "false", "true"),
    (["changes/README.md"], "false", "true"),
    (["changes/12-new.md", "docs/API.md"], "false", "true"),
    (["changes/12-new.md"], "false", "false"),
    (["src/schema/model.py"], "true", "false"),
    (["src/schema/model.py", "docs/API.md", "changes/12-new.md"], "true", "false"),
    ([".github/workflows/checks.yaml"], "true", "false"),
    (None, "true", "false"),                                     # the two can't be compared
])
def test_what_changed(tmp_path, files, code, documents):
    def git(*args):
        subprocess.run(["git", "-c", "user.name=x", "-c", "user.email=x@example.net", "-c", "commit.gpgsign=false", *args], cwd=tmp_path, check=True, capture_output=True)

    git("init", "-q")
    git("commit", "-q", "--allow-empty", "-m", "before")
    for f in files or []:
        (tmp_path / f).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / f).write_text("new")
    git("add", "-A")
    git("commit", "-q", "--allow-empty", "-m", "after")
    step = next(s for s in JOBS["changes"]["steps"] if s.get("id") == "diff")
    env = {"PATH": os.environ["PATH"], "BEFORE": "HEAD^1" if files else "0" * 40, "GITHUB_OUTPUT": str(tmp_path / "out")}
    subprocess.run(["bash", "-e", "-c", step["run"]], cwd=tmp_path, env=env, check=True, capture_output=True)
    assert (tmp_path / "out").read_text() == f"code={code}\ndocuments={documents}\n"
    assert set(JOBS["changes"]["outputs"]) == {"code", "documents"}


def test_only_the_folders_that_read_no_document_are_left_out_for_documents():
    run = next(s["run"] for s in JOBS["documents"]["steps"] if "pytest" in s.get("run", ""))
    left_out = re.findall(r"--ignore=(\S+)", run)
    assert left_out == ["tests/cluster", "tests/console"] and run == "uv run pytest " + " ".join(f"--ignore={f}" for f in left_out)
    for f in (f for folder in left_out for f in (ROOT / folder).glob("*.py")):
        # A link in a comment or a docstring is none. These are the ways in which the other tests open a document.
        assert not re.search(r"""["'/](docs|site|\.claude)["'/].*(read_text|open\()|(README|AGENTS|ROADMAP|CHANGELOG)\.md["']""", f.read_text()), f
