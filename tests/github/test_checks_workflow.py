"""checks.yaml splits the slow tests over jobs. Does each test still run, and does "Checks passed" wait for every job?"""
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

    def passes(code, **results):
        env = {"PATH": "/usr/bin:/bin", "CODE": code, **{env_of[n]: r for n, r in results.items()}}
        return subprocess.run(["bash", "-e", "-c", job["steps"][0]["run"]], env=env, capture_output=True).returncode == 0

    ran, skipped = dict.fromkeys(others, "success"), {**dict.fromkeys(others, "skipped"), "changes": "success"}
    assert passes("true", **ran) and passes("false", **skipped)
    assert not passes("true", **skipped) and not passes("", **skipped)
    for name in others:
        for bad in ("failure", "cancelled", "skipped"):
            assert not passes("true", **{**ran, name: bad}), (name, bad)
        for bad in ("failure", "cancelled"):
            assert not passes("false", **{**skipped, name: bad}), (name, bad)
