"""Only maintainers may change the architecture decisions: .github/CODEOWNERS says so to GitHub."""
import pathlib
import re

ROOT = pathlib.Path(__file__).parents[2]


def test_the_maintainers_own_the_decisions():
    lines = [x.split() for x in (ROOT / ".github/CODEOWNERS").read_text().splitlines() if x.strip() and not x.startswith("#")]
    owners = {path: set(who) for path, *who in lines}
    maintainers = {"@" + name for name in re.findall(r"^\|[^|]*\| \[([A-Za-z0-9-]+)\]\(https://github", (ROOT / "MAINTAINERS.md").read_text(), re.M)}
    assert maintainers
    assert owners == {"/docs/decisions/": maintainers, "/.github/CODEOWNERS": maintainers}
