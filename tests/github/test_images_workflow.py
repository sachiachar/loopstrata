"""images.yaml publishes only a commit whose checks passed. It runs the step `check` itself, with stand-ins for gh, git and sleep."""
import os
import shutil
import subprocess
from pathlib import Path

import pytest
import yaml

WORKFLOWS = Path(__file__).parents[2] / ".github/workflows"
STEPS = yaml.safe_load((WORKFLOWS / "images.yaml").read_text())["jobs"]["ready"]["steps"]
SCRIPT = next(s["run"] for s in STEPS if s.get("id") == "check")

# Each call answers with the next line of `answers`, and the last line again after that. "error" is a call that fails.
GH = """#!/bin/bash
echo call >> "$STAND_IN/calls"
n=$(wc -l < "$STAND_IN/calls"); total=$(wc -l < "$STAND_IN/answers")
answer=$(sed -n "$((n < total ? n : total))p" "$STAND_IN/answers")
[ "$answer" != error ] || exit 1
while [ "$1" != --jq ]; do shift; done
jq -r "$2" <<< "$answer"
"""


def runs(*conclusions):
    items = ",".join('{"conclusion":%s}' % (f'"{c}"' if c else "null") for c in conclusions)
    return '{"check_runs":[%s]}' % items


def check(folder, *answers):
    """Run the step for a release tag. Returns if it publishes, and how often it asked for the checks."""
    for name, text in {"gh": GH, "git": "#!/bin/sh\n", "sleep": "#!/bin/sh\n"}.items():
        (folder / name).write_text(text)
        (folder / name).chmod(0o755)
    (folder / "answers").write_text("\n".join(answers) + "\n")
    output = folder / "output"
    output.touch()
    done = subprocess.run(
        ["bash", "-e", "-c", SCRIPT], capture_output=True, text=True, timeout=60,
        env={"PATH": f"{folder}:{os.environ['PATH']}", "STAND_IN": str(folder), "GITHUB_OUTPUT": str(output),
             "GITHUB_REF_TYPE": "tag", "GITHUB_REF_NAME": "v0.2.0", "GITHUB_SHA": "abc", "GITHUB_REPOSITORY": "o/r"})
    publishes = "publish=true" in output.read_text()
    assert publishes == (done.returncode == 0), done.stdout + done.stderr
    return publishes, len((folder / "calls").read_text().splitlines())


@pytest.mark.skipif(not shutil.which("jq"), reason="needs jq")
@pytest.mark.parametrize("answers, expected", [
    ([runs("success")], (True, 1)),
    ([runs(), runs(None), "error", runs("success")], (True, 4)),   # it waits, also after a call that failed
    ([runs("failure")], (False, 1)),                               # refused at once
    ([runs(), runs("cancelled")], (False, 2)),
    ([runs("success", "failure")], (False, 1)),
    ([runs(None, "failure")], (False, 1)),
    ([runs("success", None)], (False, 80)),                        # not all are done
    ([runs()], (False, 80)),                                       # no result ever comes
    (["error"], (False, 80)),
])
def test_only_a_commit_whose_checks_passed(tmp_path, answers, expected):
    assert check(tmp_path, *answers) == expected


def test_a_merge_does_not_cancel_the_checks_of_the_commit_before():
    group = yaml.safe_load((WORKFLOWS / "checks.yaml").read_text())["concurrency"]["group"]
    assert group == "checks-${{ github.event_name == 'push' && github.sha || github.ref }}"
