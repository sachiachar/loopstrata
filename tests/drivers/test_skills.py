"""Each driver has a skill, and the skills and AGENTS.md point to things that exist. Run as test_model.py says."""
import pathlib
import re

import pytest
import yaml

import drivers

ROOT = pathlib.Path(__file__).resolve().parent.parent.parent
SKILLS = {f.parent.name: f for f in sorted((ROOT / ".claude/skills").glob("*/SKILL.md"))}
OF_DRIVERS = [n for n in SKILLS if n.startswith("driver-")]
FENCE = re.compile(r"^```.*?^```", re.M | re.S)


def anchors(f):
    """The anchors GitHub gives a document's headings (but not the -1 of one that's repeated)."""
    found = re.findall(r"^#+ (.+)$", FENCE.sub("", f.read_text()), re.M)
    return {re.sub(r"[^\w\- ]", "", h.lower()).replace(" ", "-") for h in found}


def broken(f):
    """Its links to files, or to headings, that don't exist."""
    out = []
    for link in re.findall(r"\]\(([^)\s]+)\)", FENCE.sub("", f.read_text())):
        if link.startswith(("https://", "http://", "mailto:")):
            continue
        path, _, anchor = link.partition("#")
        to = (f.parent / path).resolve() if path else f
        if not to.exists() or anchor and anchor not in anchors(to):
            out.append(link)
    return out


def test_every_driver_has_a_skill_and_every_driver_skill_a_driver():
    assert set(OF_DRIVERS) == {f"driver-{n}" for n in drivers.DRIVERS}


@pytest.mark.parametrize("name", SKILLS)
def test_a_skill_says_when_to_use_it(name):
    _, head, body = SKILLS[name].read_text().split("---\n", 2)
    head = yaml.safe_load(head)
    assert set(head) == {"name", "description"} and head["name"] == name
    assert "Use when" in head["description"] and len(head["description"]) <= 1024
    assert body.strip()


@pytest.mark.parametrize("name", OF_DRIVERS)
def test_a_drivers_skill_links_to_its_files_and_says_what_is_not_known(name):
    text, n = SKILLS[name].read_text(), name.removeprefix("driver-")
    for module, found in drivers.CATALOGUE.items():
        if n in found:
            assert f"src/drivers/{module}/{n.replace('-', '_')}.py)" in text
    for heading in ("How it does its part", "Watch out for", "Not built or checked"):
        assert f"\n## {heading}\n" in text


@pytest.mark.parametrize("f", [*SKILLS.values(), ROOT / "AGENTS.md"], ids=lambda f: str(f.relative_to(ROOT)))
def test_links_lead_somewhere(f):
    assert broken(f) == []


def test_a_broken_link_is_found(tmp_path):
    f = tmp_path / "a.md"
    f.write_text("# One thing\n[a](#one-thing) [b](#another) [c](missing.md) [d](a.md#one-thing)\n")
    assert broken(f) == ["#another", "missing.md"]
