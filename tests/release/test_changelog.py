"""src/release/changelog.py: the entry files in changes/, and how a release moves them into CHANGELOG.md."""
import datetime
import importlib.util
import subprocess
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "src/release/changelog.py"
spec = importlib.util.spec_from_file_location("changelog", SCRIPT)
changelog = importlib.util.module_from_spec(spec)
spec.loader.exec_module(changelog)

CHANGELOG = """# Changelog

Intro.

## Unreleased

What is in `main`.

### Added

- An old entry.

### Fixed

- An old fix.
  It goes on here.

## 0.1.0 (17 December 2026)

### Added

- The first release.
"""


@pytest.fixture
def repo(tmp_path):
    (tmp_path / "CHANGELOG.md").write_text(CHANGELOG)
    (tmp_path / "changes").mkdir()
    (tmp_path / "changes/README.md").write_text("# What this folder is for\n\nNot an entry.\n")
    (tmp_path / "docs").mkdir()
    (tmp_path / "docs/A.md").write_text("# A\n")
    return tmp_path


def add(repo, name, text):
    (repo / "changes" / name).write_text(text)


def run(repo, *args):
    return changelog.main(list(args), root=repo)


def test_this_repository_passes():
    """The workflow runs this on every pull request, with the system's Python and nothing installed."""
    done = subprocess.run([sys.executable, "-I", str(SCRIPT), "--check"], cwd=ROOT, capture_output=True, text=True)
    assert done.returncode == 0, done.stderr


def test_its_syntax_works_with_an_older_python():
    """The workflow runs it with the runner's own python3, which can be older than uv's."""
    import ast
    ast.parse(SCRIPT.read_text(), feature_version=(3, 9))


def test_it_uses_only_the_standard_library():
    imported = {line.split()[1].split(".")[0] for line in SCRIPT.read_text().splitlines() if line.startswith(("import ", "from "))}
    assert imported <= set(sys.stdlib_module_names)


def test_the_next_release_has_the_old_entries_then_the_files(repo, capsys):
    add(repo, "80-b.md", "### Changed\n\n- From 80.\n")
    add(repo, "75-a.md", "### Fixed\n\n- From 75.\n\n### Added\n\n- Also from 75, with [a link](docs/A.md#a).\n")
    assert run(repo) == 0
    assert capsys.readouterr().out == (
        "### Added\n\n- An old entry.\n- Also from 75, with [a link](docs/A.md#a).\n\n"
        "### Changed\n\n- From 80.\n\n"
        "### Fixed\n\n- An old fix.\n  It goes on here.\n- From 75.\n")


def test_a_release_moves_the_entries_and_deletes_the_files(repo):
    add(repo, "75-a.md", "### Security\n\n- From 75.\n\n### Removed\n\n- Gone in 75.\n")
    assert run(repo, "--release", "0.2.0", "--date", "2027-01-05") == 0
    assert (repo / "CHANGELOG.md").read_text() == """# Changelog

Intro.

## Unreleased

What is in `main`.

## 0.2.0 (5 January 2027)

### Added

- An old entry.

### Removed

- Gone in 75.

### Fixed

- An old fix.
  It goes on here.

### Security

- From 75.

## 0.1.0 (17 December 2026)

### Added

- The first release.
"""
    assert [f.name for f in (repo / "changes").iterdir()] == ["README.md"]


def test_after_a_release_the_next_one_starts_empty(repo, capsys):
    add(repo, "75-a.md", "### Added\n\n- From 75.\n")
    assert run(repo, "--release", "0.2.0") == 0
    capsys.readouterr()
    assert run(repo) == 0 and capsys.readouterr().out.strip() == ""
    assert run(repo, "--release", "0.3.0") == 1
    assert "no entry to release" in capsys.readouterr().err


def test_without_a_date_the_release_has_today(repo):
    assert run(repo, "--release", "0.2.0") == 0
    today = datetime.date.today()
    assert f"## 0.2.0 ({today.day} {changelog.MONTHS[today.month - 1]} {today.year})" in (repo / "CHANGELOG.md").read_text()


def test_files_from_two_branches_merge_without_a_conflict(repo):
    """Why there's a file for each pull request: both add a new file, and neither changes the other's."""
    def git(*args):
        return subprocess.run(["git", "-c", "user.name=T", "-c", "user.email=t@example.net", *args],
                              cwd=repo, capture_output=True, text=True)
    git("init", "-q", "-b", "main")
    git("add", "-A")
    git("commit", "-qm", "start")
    for branch in ("75-a", "76-b"):
        git("checkout", "-qb", branch, "main")
        add(repo, f"{branch}.md", f"### Added\n\n- From {branch}.\n")
        git("add", "-A")
        git("commit", "-qm", branch)
    git("checkout", "-q", "main")
    assert git("merge", "-q", "75-a").returncode == 0
    assert git("merge", "-q", "--no-edit", "76-b").returncode == 0
    assert run(repo, "--check") == 0


@pytest.mark.parametrize("text, says", [
    ("- No heading above it.\n", "after a heading"),
    ("### Notes\n\n- An unknown part.\n", "one of ### Added"),
    ("## Added\n\n- The wrong level.\n", "one of ### Added"),
    ("### Added\n\nText that isn't an entry.\n", "each line must be"),
    ("### Added\n\n-\n", "each line must be"),
    ("  The rest of nothing.\n", "each line must be"),
    ("### Added\n", "has no entry"),
    ("", "has no entry"),
    ("### Added\n\n- A [link](missing.md).\n", "leads nowhere"),
    ("### Added\n\n- A link [from changes/](../docs/A.md).\n", "leads nowhere"),
    ('### Added\n\n- A link with a [title](missing.md "Missing").\n', "leads nowhere"),
    ("### Added\n\n- A link in [angle brackets](<missing.md>).\n", "leads nowhere"),
    ("### Added\n\n- Run:\n\n  a\n", "can't have a blank line"),
])
def test_what_an_entry_file_may_not_hold(repo, capsys, text, says):
    add(repo, "75-a.md", text)
    assert run(repo, "--check") == 1
    assert says in capsys.readouterr().err


@pytest.mark.parametrize("name", ["notes.md", "75.md", "75-A.md", "75-a.txt", "75_a.md", "75-a-.md", "x-75.md"])
def test_an_entry_file_is_named_after_its_branch(repo, capsys, name):
    add(repo, name, "### Added\n\n- Fine.\n")
    assert run(repo, "--check") == 1
    assert "name an entry file after its branch" in capsys.readouterr().err


def test_a_link_or_a_folder_is_not_an_entry_file(repo, capsys):
    (repo / "changes/75-a.md").symlink_to(repo / "docs/A.md")
    assert run(repo, "--check") == 1
    assert "name an entry file after its branch" in capsys.readouterr().err
    (repo / "changes/75-a.md").unlink()
    (repo / "changes/75-a.md").mkdir()
    assert run(repo, "--check") == 1
    assert "name an entry file after its branch" in capsys.readouterr().err


def test_hidden_files_such_as_ds_store_are_left_alone(repo):
    """macOS makes .DS_Store. .github/allowed-files.sh refuses hidden files in git, so none reaches a release."""
    (repo / "changes/.DS_Store").write_bytes(b"\x00\x01")
    add(repo, "75-a.md", "### Added\n\n- From 75.\n")
    assert run(repo, "--check") == 0
    assert run(repo, "--release", "0.2.0") == 0
    assert (repo / "changes/.DS_Store").exists()


def test_windows_line_ends_and_a_utf8_mark_are_read(repo, capsys):
    (repo / "changes/75-a.md").write_bytes("\ufeff### Added\r\n\r\n- From 75,\r\n  on two lines.\r\n".encode())
    assert run(repo) == 0
    assert "- From 75,\n  on two lines.\n" in capsys.readouterr().out


def test_a_file_that_is_not_utf8_is_refused_with_a_reason(repo, capsys):
    (repo / "changes/75-a.md").write_bytes("### Added\n\n- Caf\u00e9.\n".encode("latin-1"))
    assert run(repo, "--check") == 1
    assert "isn't UTF-8" in capsys.readouterr().err


def test_without_changelog_md_it_says_so(repo, capsys):
    (repo / "CHANGELOG.md").unlink()
    assert run(repo, "--check") == 1
    assert "CHANGELOG.md: it isn't there" in capsys.readouterr().err


def test_a_failed_delete_says_how_to_undo(repo, capsys):
    add(repo, "75-a.md", "### Added\n\n- From 75.\n")
    (repo / "changes").chmod(0o555)
    try:
        assert run(repo, "--release", "0.2.0") == 1
    finally:
        (repo / "changes").chmod(0o755)
    err = capsys.readouterr().err
    assert "can't be deleted" in err and "git checkout -- CHANGELOG.md changes/" in err
    assert not (repo / "CHANGELOG.md.new").exists()


def test_web_links_are_not_looked_up(repo):
    add(repo, "75-a.md", "### Added\n\n- A [page](https://example.net/a), [another](HTTPS://example.net/b) and [an anchor](#unreleased).\n"
                         '- A [title](docs/A.md "A") and [angle brackets](<docs/A.md>).\n')
    assert run(repo, "--check") == 0


@pytest.mark.parametrize("args, says", [
    (["--release", "2"], "has the form 0.2.0"),
    (["--release", "v0.2.0"], "has the form 0.2.0"),
    (["--release", "0.1.0"], "is in it already"),
    (["--release", ""], "has the form 0.2.0"),
    (["--date", "2027-01-05"], "goes with --release"),
])
def test_what_a_release_refuses(repo, capsys, args, says):
    add(repo, "75-a.md", "### Added\n\n- From 75.\n")
    before = (repo / "CHANGELOG.md").read_text()
    assert run(repo, *args) == 1
    assert says in capsys.readouterr().err
    assert (repo / "CHANGELOG.md").read_text() == before and (repo / "changes/75-a.md").exists()


@pytest.mark.parametrize("heading", ["## 0.1.0", "## [0.1.0] - 2026-12-17", "##  0.1.0\t(17 December 2026)", "## v0.1.0"])
def test_a_version_that_is_there_in_another_form_is_refused(repo, capsys, heading):
    (repo / "CHANGELOG.md").write_text(CHANGELOG.replace("## 0.1.0 (17 December 2026)", heading))
    assert run(repo, "--release", "0.1.0") == 1
    assert "is in it already" in capsys.readouterr().err


def test_a_version_that_only_starts_the_same_is_not_the_same(repo):
    assert run(repo, "--release", "0.1.01") == 0 and run(repo, "--release", "0.1") == 1


def test_check_and_release_go_not_together(repo, capsys):
    with pytest.raises(SystemExit):
        run(repo, "--check", "--release", "0.2.0")
    assert "not allowed with" in capsys.readouterr().err


def test_a_bad_file_stops_the_release_before_anything_is_written(repo, capsys):
    add(repo, "75-a.md", "### Added\n\n- From 75.\n")
    add(repo, "76-b.md", "### Notes\n\n- Unknown.\n")
    before = (repo / "CHANGELOG.md").read_text()
    assert run(repo, "--release", "0.2.0") == 1
    assert (repo / "CHANGELOG.md").read_text() == before and (repo / "changes/75-a.md").exists()


@pytest.mark.parametrize("changed, says", [
    ("## Unreleased\n", "has no line '## Unreleased'"),
    ("### Added\n\n- An old entry.\n", "one of ### Added"),
])
def test_an_unreleased_part_that_cant_be_read_is_refused(repo, capsys, changed, says):
    old = {"## Unreleased\n": "## Next\n", "### Added\n\n- An old entry.\n": "### New\n\n- An old entry.\n"}[changed]
    (repo / "CHANGELOG.md").write_text(CHANGELOG.replace(changed, old, 1))
    assert run(repo) == 1
    assert says in capsys.readouterr().err
