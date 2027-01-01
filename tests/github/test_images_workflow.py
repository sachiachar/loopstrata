"""images.yaml publishes only a commit whose checks passed. It runs the step `check` itself, with stand-ins for gh, git and sleep."""
import datetime
import os
import re
import shutil
import subprocess
from pathlib import Path

import pytest
import yaml

from release import images, sbom

WORKFLOWS = Path(__file__).parents[2] / ".github/workflows"
ROOT = WORKFLOWS.parents[1]
JOBS = yaml.safe_load((WORKFLOWS / "images.yaml").read_text())["jobs"]
STEPS = JOBS["ready"]["steps"]
BUILDS = JOBS["publish"]["strategy"]["matrix"]["include"]
PROGRAMS = {"controller", "reader", "agent-proxy", "identity-broker"}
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


# docker says of which commit an image is, from the file `images`. git says that the folders in `changed` differ from the commit `old`.
DOCKER = """#!/bin/bash
[ "$1" = buildx ] || exit 0
commit=$(sed -n "s|^${@: -1} ||p" "$STAND_IN/images")
[ -n "$commit" ] || exit 1
echo '{"annotations":{"org.opencontainers.image.revision":"'$commit'"}}'
"""
GIT = """#!/bin/bash
case "$1" in
  cat-file) [ "$3" != "gone^{commit}" ] ;;
  diff) [ "$3" = old ] || exit 0; for path in "$@"; do ! grep -qx -- "$path" "$STAND_IN/changed" || exit 1; done ;;
  tag) echo v0.2.0 ;;
esac
"""
DAILY = {f"{p}-daily:main": "old" for p in PROGRAMS}
RELEASE = {f"{p}:latest": "old" for p in PROGRAMS}


@pytest.mark.skipif(not shutil.which("jq"), reason="needs jq")
@pytest.mark.parametrize("images, changed, publishes", [
    (DAILY, "", False),
    (RELEASE, "", False),                                                       # there are no daily images
    (DAILY, "docs", False),
    *((DAILY, f"src/{folder}", True) for folder in ("controller", "proxy", "broker", "requestid")),
    (RELEASE, "src/proxy", True),
    ({}, "", True),
    *(({k: v for k, v in DAILY.items() if k != f"{p}-daily:main"}, "", True) for p in sorted(PROGRAMS)),   # one has no image
    (DAILY | {"reader-daily:main": "gone"}, "", True),                          # its commit isn't in the history
    (RELEASE | {"agent-proxy-daily:main": "new"}, "src/proxy", True),           # only one was built the last time
    ({k: "new" for k in DAILY} | RELEASE, "src/proxy", False),                  # the daily image counts, not the older release
])
def test_a_day_without_a_change_publishes_nothing(tmp_path, images, changed, publishes):
    done, written = daily(tmp_path, images, changed)
    assert done.returncode == 0, done.stdout + done.stderr
    assert f"publish={str(publishes).lower()}" in written
    assert any(re.fullmatch(r"version=0\.3\.0-dev\.\d{8}", line) for line in written) == publishes


def daily(tmp_path, images, changed, **env):
    """Run the step for a branch, main unless `env` says another. Returns the run, and the lines of its output."""
    gh = GH.replace("echo call", 'case "$*" in *milestones*) echo 0.3.0; exit ;; esac\necho call')
    for name, text in {"gh": gh, "git": GIT, "docker": DOCKER, "sleep": "#!/bin/sh\n"}.items():
        (tmp_path / name).write_text(text)
        (tmp_path / name).chmod(0o755)
    (tmp_path / "answers").write_text(runs("success") + "\n")
    (tmp_path / "images").write_text("".join(f"ghcr.io/o/r/{name} {commit}\n" for name, commit in images.items()))
    (tmp_path / "changed").write_text(changed + "\n")
    output = tmp_path / "output"
    output.touch()
    script = SCRIPT.replace("${GITHUB_REPOSITORY,,}", "o/r")        # the bash of macOS can't write small letters so
    done = subprocess.run(
        ["bash", "-e", "-c", script], capture_output=True, text=True, timeout=60,
        env={"PATH": f"{tmp_path}:{os.environ['PATH']}", "STAND_IN": str(tmp_path), "GITHUB_OUTPUT": str(output), "GH_TOKEN": "x",
             "GITHUB_ACTOR": "a", "GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "main", "GITHUB_REF": "refs/heads/main", "GITHUB_EVENT_NAME": "schedule",
             "GITHUB_SHA": "new", "GITHUB_REPOSITORY": "O/R"} | env)
    return done, output.read_text().splitlines()


@pytest.mark.skipif(not shutil.which("jq"), reason="needs jq")
@pytest.mark.parametrize("images, publishes", [(DAILY, False), ({}, True)])
def test_a_run_by_hand_on_main_is_the_days_run(tmp_path, images, publishes):
    done, written = daily(tmp_path, images, "", GITHUB_EVENT_NAME="workflow_dispatch")
    assert done.returncode == 0, done.stdout + done.stderr
    assert f"publish={str(publishes).lower()}" in written


@pytest.mark.skipif(not shutil.which("jq"), reason="needs jq")
@pytest.mark.parametrize("ref_type, name, ref", [
    ("branch", "mine", "refs/heads/mine"),
    ("tag", "v0.2.0", "refs/tags/v0.2.0"),        # it would publish the release again
    ("tag", "main", "refs/tags/main"),
])
def test_a_run_by_hand_is_refused_off_main(tmp_path, ref_type, name, ref):
    done, written = daily(tmp_path, {}, "", GITHUB_EVENT_NAME="workflow_dispatch",
                          GITHUB_REF_TYPE=ref_type, GITHUB_REF_NAME=name, GITHUB_REF=ref)
    assert done.returncode == 1 and "start it on main" in done.stdout, done.stdout + done.stderr
    assert written == [] and not (tmp_path / "calls").exists()      # it asked nothing, and publishes nothing


def test_only_these_start_it():
    on = yaml.safe_load((WORKFLOWS / "images.yaml").read_text())[True]       # YAML reads the key `on` as true
    assert set(on) == {"schedule", "push", "workflow_dispatch"} and on["push"] == {"tags": ["v*"]}
    assert not on["workflow_dispatch"]                                       # no inputs: a person chooses nothing


def test_each_program_is_built_compared_and_in_the_catalogue():
    assert {b["program"] for b in BUILDS} == PROGRAMS
    loops = re.findall(r"for program in (.+); do", SCRIPT)
    assert len(loops) == 2 and all(set(found.split()) == PROGRAMS for found in loops)
    assert set(images.PROGRAMS) == PROGRAMS


@pytest.mark.skipif(not shutil.which("jq"), reason="needs jq")
@pytest.mark.parametrize("before, ending", [([], ""), ([""], ".2"), (["", ".2"], ".3")])
def test_a_second_run_on_one_day_gets_a_version_of_its_own(tmp_path, before, ending):
    today = datetime.datetime.now(datetime.timezone.utc)
    days = [f"{today + datetime.timedelta(minutes=m):%Y%m%d}" for m in (0, 5)]          # the test can run at midnight
    there = {f"reader-daily:0.3.0-dev.{day}{end}": "old" for day in days for end in before}
    done, written = daily(tmp_path, DAILY | there, "src/controller")
    assert done.returncode == 0, done.stdout + done.stderr
    assert any(f"version=0.3.0-dev.{day}{ending}" in written for day in days), written


def test_a_release_deletes_no_image():
    everything = (WORKFLOWS / "images.yaml").read_text()
    assert "DELETE" not in everything and everything.count("--delete-old") == 1
    step = next(s for s in JOBS["catalogue"]["steps"] if "--delete-old" in s.get("run", ""))
    assert step["if"] == "github.ref == 'refs/heads/main'"


def test_each_build_has_what_it_needs():
    for build in BUILDS:
        dockerfile = ROOT / build["dockerfile"]
        assert (dockerfile.parent / "cmd" / build["program"] / "main.go").is_file(), build
        for line in re.findall(r"^COPY (?!--from)(.+)$", dockerfile.read_text(), re.M):
            for source in line.split()[:-1]:
                assert (ROOT / build["context"] / source).exists(), f"{build['dockerfile']}: {source}"
        # A module that go.mod takes from this repository must be in the image that builds.
        for other in re.findall(r"=> \.\./(\S+)$", (dockerfile.parent / "go.mod").read_text(), re.M):
            assert f"COPY {other} /src/{other}\n" in dockerfile.read_text(), f"{build['dockerfile']}: {other}"


def test_the_dockerfiles_have_the_same_base_images_and_the_go_of_the_checks():
    found = {b["dockerfile"]: re.findall(r"^FROM (.+)$", (ROOT / b["dockerfile"]).read_text(), re.M) for b in BUILDS}
    bases = found["src/controller/Dockerfile"]
    assert all(b == bases for b in found.values()), found
    assert len(bases) == 2 and all(re.search(r"@sha256:[0-9a-f]{64}( AS build)?$", b) for b in bases)
    version = re.search(r'go-version: "(.+)"', (WORKFLOWS / "checks.yaml").read_text())[1]
    assert f"golang:{version}@" in bases[0]


def test_the_job_that_runs_trivy_can_write_nothing_and_the_one_that_signs_runs_no_trivy():
    texts = {name: yaml.safe_dump(job["steps"]).lower() for name, job in JOBS.items()}
    assert [name for name, text in texts.items() if "trivy" in text] == ["parts"]
    assert set(JOBS["parts"]["permissions"].values()) == {"read"}
    steps = JOBS["sign"]["steps"]
    checked = next(i for i, s in enumerate(steps) if "sbom.py check" in s.get("run", ""))
    signed = [i for i, s in enumerate(steps) if s.get("uses", "").startswith("actions/attest@")]
    assert min(signed) > checked and not any(s.get("continue-on-error") or "if" in s for s in steps)


def test_each_program_and_platform_gets_an_sbom():
    assert set(JOBS["publish"]["outputs"]) == set(sbom.MODULES) == PROGRAMS
    for job in ("parts", "sign"):
        assert set(JOBS[job]["strategy"]["matrix"]["program"]) == PROGRAMS
    for build in BUILDS:
        assert build["dockerfile"] == f"src/{sbom.MODULES[build['program']]}/Dockerfile"
    build = next(s["run"] for s in JOBS["publish"]["steps"] if s.get("id") == "image")
    assert set(re.search(r"--platform (\S+)", build)[1].split(",")) == {f"linux/{p}" for p in sbom.PLATFORMS}
    signed = {(s["with"]["subject-digest"], s["with"]["sbom-path"]) for s in JOBS["sign"]["steps"] if "sbom-path" in s.get("with", {})}
    assert signed == {("${{ steps.sbom.outputs.%s }}" % p, "${{ runner.temp }}/sbom/%s.spdx.json" % p) for p in sbom.PLATFORMS}
