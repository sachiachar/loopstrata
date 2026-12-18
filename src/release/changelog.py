"""The changelog's entries for the next release: one file in changes/ for each pull request, so that two never change the same lines.

  python3 src/release/changelog.py                           show the next release's entries, from CHANGELOG.md and changes/
  python3 src/release/changelog.py --check                   fail if a file in changes/ can't be read as entries
  python3 src/release/changelog.py --release 0.2.0           move the entries into CHANGELOG.md under 0.2.0, with today's date,
                                                             and delete the files
  python3 src/release/changelog.py --release 0.2.0 --date 2026-12-24

An entry file is named after the pull request's branch, such as changes/74-changelog-files.md. It holds a part of the
changelog: one or more of the headings below, each with its entries.

    ### Changed

    - One line that says what is different for the reader.

It uses only Python's standard library, and Python 3.9 or newer: the workflow runs --check with the runner's own python3.
"""
import argparse
import datetime
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PARTS = ["Added", "Changed", "Removed", "Fixed", "Security"]         # in this order, as Keep a Changelog has them
NAME = re.compile(r"[0-9]+-[a-z0-9]+(-[a-z0-9]+)*\.md")             # the branch's name: the issue, then a short name
VERSION = re.compile(r"[0-9]+\.[0-9]+\.[0-9]+")
UNRELEASED = "## Unreleased"
MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"]


class Refused(Exception):
    """What can't be read, with where it is."""


def entries(lines, where, first=1):
    """The entries in these lines, by part: {"Added": ["- …", …]}. An entry may go on over lines that start with two spaces."""
    found, part, blank = {}, None, False
    for n, line in enumerate(lines, first):
        line = line.rstrip()
        if not line.strip():
            blank = True
            continue
        gap, blank = blank, False
        if line.startswith("#"):
            m = re.fullmatch(r"### (.+)", line)
            if not m or m[1] not in PARTS:
                raise Refused(f"{where}:{n}: a heading must be one of ### {', ### '.join(PARTS)}")
            part = m[1]
            found.setdefault(part, [])
        elif line.startswith("- ") and line[2:].strip():
            if part is None:
                raise Refused(f"{where}:{n}: an entry must come after a heading, such as ### Changed")
            found[part].append(line)
        elif line.startswith("  ") and part is not None and found[part]:
            if gap:
                raise Refused(f"{where}:{n}: an entry can't have a blank line in it. Remove it, or start a new entry")
            found[part][-1] += "\n" + line
        else:
            raise Refused(f"{where}:{n}: each line must be a heading, an entry that starts with '- ', or the rest of an entry, indented by two spaces")
    return found


def files(root):
    """The entry files in changes/, in the order of their names. README.md says what the folder is for."""
    folder = root / "changes"
    if not folder.is_dir():
        return []
    found = []
    for f in sorted(folder.iterdir()):
        if f.name == "README.md" or f.name.startswith("."):       # such as .DS_Store; .github/allowed-files.sh refuses those in git
            continue
        if not f.is_file() or f.is_symlink() or not NAME.fullmatch(f.name):
            raise Refused(f"changes/{f.name}: name an entry file after its branch, such as changes/74-changelog-files.md")
        found.append(f)
    return found


def links(root, lines, where):
    """Refuse a link to a file that isn't there. The entries move into CHANGELOG.md, so a link starts from the top folder."""
    for line in lines:
        for target in re.findall(r"\]\(\s*<?([^\s)>]+)", line):          # the target, without a title such as "t"
            path = target.split("#")[0]
            if not path or re.match(r"[a-z][a-z0-9+.-]*:", path, re.I):
                continue
            there = (root / path).resolve()
            if not there.is_relative_to(root.resolve()) or not there.exists():
                raise Refused(f"{where}: the link {target} leads nowhere. Write it from the top folder, as CHANGELOG.md is there")


def read(path, where):
    """A file's text. A mark of UTF-8 at its start is left out."""
    try:
        return path.read_text(encoding="utf-8-sig")
    except FileNotFoundError:
        raise Refused(f"{where}: it isn't there") from None
    except UnicodeDecodeError as e:
        raise Refused(f"{where}: it isn't UTF-8, at byte {e.start}") from None


def read_changes(root):
    """Every entry in changes/, by part."""
    found = {}
    for f in files(root):
        mine = entries(read(f, f"changes/{f.name}").splitlines(), f"changes/{f.name}")
        if not any(mine.values()):
            raise Refused(f"changes/{f.name}: it has no entry. Add one, such as '- What is different for the reader', under a heading")
        links(root, [line for lines in mine.values() for line in lines], f"changes/{f.name}")
        for part, lines in mine.items():
            found.setdefault(part, []).extend(lines)
    return found


def split(text):
    """CHANGELOG.md as (before *Unreleased*, its heading line and the text under it up to the first ###, its entries, the rest)."""
    lines = text.splitlines()
    try:
        start = lines.index(UNRELEASED)
    except ValueError:
        raise Refused(f"CHANGELOG.md: it has no line '{UNRELEASED}'") from None
    end = next((i for i in range(start + 1, len(lines)) if lines[i].startswith("## ")), len(lines))
    first = next((i for i in range(start + 1, end) if lines[i].startswith("#")), end)
    intro = lines[start:first]
    return lines[:start], intro, entries(lines[first:end], "CHANGELOG.md", first + 1), lines[end:]


def combined(old, new):
    """The entries of both, by part, in the order of PARTS."""
    return {p: old.get(p, []) + new.get(p, []) for p in PARTS if old.get(p) or new.get(p)}


def written(parts):
    out = []
    for part, lines in parts.items():
        out += [f"### {part}", "", *lines, ""]
    return out


def release(root, version, day):
    """Write the entries under the version in CHANGELOG.md, leave *Unreleased* empty, and delete the entry files."""
    if not VERSION.fullmatch(version):
        raise Refused(f"{version}: a version has the form 0.2.0")
    path = root / "CHANGELOG.md"
    text = read(path, "CHANGELOG.md")
    if re.search(rf"^##\s+\[?v?{re.escape(version)}(?![0-9.])", text, re.M):       # also "## [0.2.0] - 2026-12-24"
        raise Refused(f"CHANGELOG.md: {version} is in it already")
    before, intro, old, rest = split(text)
    gone = files(root)
    parts = combined(old, read_changes(root))
    if not parts:
        raise Refused("there is no entry to release, in CHANGELOG.md or in changes/")
    heading = f"## {version} ({day.day} {MONTHS[day.month - 1]} {day.year})"       # in English, whatever the locale
    intro = intro + [""] if intro[-1].strip() else intro
    new = root / "CHANGELOG.md.new"
    new.write_text("\n".join(before + intro + [heading, ""] + written(parts) + rest) + "\n", encoding="utf-8")
    new.replace(path)                     # all of it or nothing
    try:
        for f in gone:
            f.unlink()
    except OSError as e:
        raise Refused(f"CHANGELOG.md has {heading}, but {e.filename} can't be deleted: {e.strerror}. "
                      "Undo both with 'git checkout -- CHANGELOG.md changes/', and run it again") from None
    return heading, gone


def main(argv=None, root=ROOT):
    ask = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    do = ask.add_mutually_exclusive_group()
    do.add_argument("--check", action="store_true", help="fail if a file in changes/ can't be read as entries")
    do.add_argument("--release", metavar="VERSION", help="move the entries into CHANGELOG.md under this version")
    ask.add_argument("--date", type=datetime.date.fromisoformat, help="the release's date, such as 2026-12-24; today if left out")
    args = ask.parse_args(argv)
    try:
        if args.release is not None:
            heading, gone = release(root, args.release, args.date or datetime.date.today())
            said = "1 entry file is" if len(gone) == 1 else f"{len(gone)} entry files are"
            print(f"CHANGELOG.md has {heading}, and {said} deleted. Read it, and commit both.")
            return 0
        if args.date:
            raise Refused("--date goes with --release")
        new = read_changes(root)
        _, _, old, _ = split(read(root / "CHANGELOG.md", "CHANGELOG.md"))
        if args.check:
            count = sum(len(v) for v in new.values())
            print(f"ok: {count} {'entry' if count == 1 else 'entries'} in changes/, and CHANGELOG.md's {UNRELEASED[3:]} part, can be read")
            return 0
        print("\n".join(written(combined(old, new))).rstrip())
        return 0
    except Refused as e:
        print(f"Refused. {e}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
