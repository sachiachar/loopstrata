"""Is each known flaw in what Loopstrata is built from in the list, docs/VULNERABILITIES.md, and fixed or accepted?

  python3 src/release/vulnerabilities.py            check the versions that this folder uses now. vulnerabilities.yaml does this once a day
  python3 src/release/vulnerabilities.py --parts    only show these versions. It asks nobody

It asks OSV, https://osv.dev, a public database of flaws. It sends only names and versions of public packages.
It uses only Python's standard library, and Python 3.11 or newer.
"""
import argparse
import datetime
import json
import re
import sys
import tomllib
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
LIST = "docs/VULNERABILITIES.md"
OSV = "https://api.osv.dev/v1/"
NUMBER = re.compile(r"\b(?:CVE-\d{4}-\d{4,}|GO-\d{4}-\d{4,}|GHSA(?:-[0-9a-z]{4}){3}|PYSEC-\d{4}-\d+)\b")
ACTIONS = "GitHub Actions"
STATE = re.compile(r"(Open)\b|(Fixed) .*\d{4}-\d\d-\d\d|(Accepted) until (\d{4}-\d\d-\d\d): \S")


class Refused(Exception):
    """What can't be read, or what OSV didn't answer. Then nobody knows if there's a flaw, so the check fails."""


def go_mod(text):
    """The modules of a go.mod, with the versions that `replace` gives them. A module from a folder of ours has none."""
    wanted, replaced, block = {}, {}, ""
    for line in text.splitlines():
        line = line.split("//")[0].strip()
        if line.endswith("("):
            block = line[:-1].strip() + " "
        elif line == ")":
            block = ""
        elif found := re.fullmatch(r"replace (\S+)(?: v\S+)? => (\S+)(?: v(\S+))?", block + line):
            replaced[found[1]] = (found[2], found[3])
        elif found := re.fullmatch(r"require (\S+) v(\S+)", block + line):
            wanted[found[1]] = (found[1], found[2])
    return {replaced.get(name, part) for name, part in wanted.items() if replaced.get(name, part)[1]}


def parts(root=ROOT):
    """Each (ecosystem, name, version) that the folder uses, and the files that say so."""
    found = {}

    def add(path, ecosystem, name, version):
        found.setdefault((ecosystem, name, version), set()).add(str(path.relative_to(root)))

    for package in tomllib.loads((root / "uv.lock").read_text())["package"]:
        if "registry" in package["source"]:
            add(root / "uv.lock", "PyPI", package["name"], package["version"])
    for folder in ("src", "tests"):
        for path in sorted((root / folder).rglob("go.mod")):
            for name, version in go_mod(path.read_text()):
                add(path, "Go", name, version)
        # Go itself. go.mod names only the lowest version, so it's not the one that a program is built with.
        for path in sorted((root / folder).rglob("Dockerfile")):
            for version in re.findall(r"^FROM .*\bgolang:(\d+\.\d+\.\d+)", path.read_text(), re.M):
                add(path, "Go", "stdlib", version)
    for path in sorted((root / ".github/workflows").glob("*.y*ml")):
        text = path.read_text()
        for version in re.findall(r'go-version: "(\d+\.\d+\.\d+)"', text):
            add(path, "Go", "stdlib", version)
        for name, version in re.findall(r"uses: ([\w.-]+/[\w.-]+)\S*@[0-9a-f]{40}\s+# v(\S+)", text):
            add(path, ACTIONS, name, version)
    return found


def ask(path, body=None):
    request = urllib.request.Request(OSV + path, json.dumps(body).encode() if body else None, {"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=30) as answer:
            return json.load(answer)
    except (urllib.error.URLError, TimeoutError, ValueError) as error:
        raise Refused(f"OSV didn't answer {path}: {error}") from error


def numbers(version):
    """1.2.3 as [1, 2, 3], and 1.2 as [1, 2, 0]. None if it's written in another way."""
    found = re.fullmatch(r"v?(\d+)(?:\.(\d+))?(?:\.(\d+))?", version)
    return [int(n or 0) for n in found.groups()] if found else None


def has(flaw, name, version):
    """Does this version of an action have the flaw? If the versions can't be compared, yes: a person must look."""
    for affected in flaw.get("affected", []):
        if affected.get("package", {}).get("ecosystem") != ACTIONS or affected["package"]["name"].lower() != name.lower():
            continue
        for span in affected.get("ranges") or [{"events": []}]:
            ends = {kind: numbers(value) for event in span["events"] for kind, value in event.items()}
            ours, several = numbers(version), len(span["events"]) > 2
            if ours is None or None in ends.values() or several or not ends:
                return True
            if ours < ends.get("introduced", [0]) or "fixed" in ends and ours >= ends["fixed"]:
                continue
            if "last_affected" in ends and ours > ends["last_affected"]:
                continue
            return True
    return False


def flaws(used, ask=ask):
    """The flaws that OSV knows in these parts: for each, all its numbers, the parts and a short text."""
    hits, waiting = {}, [(part, None) for part in sorted(used)]
    while waiting:
        now, waiting = waiting[:500], waiting[500:]
        # For actions, OSV finds nothing if the question has a version (tried on 2027-01-01). So ask for all their flaws, and compare in has().
        queries = [{"package": {"ecosystem": e, "name": n}} | ({} if e == ACTIONS else {"version": v}) | ({"page_token": page} if page else {})
                   for (e, n, v), page in now]
        results = ask("querybatch", {"queries": queries}).get("results", [])
        if len(results) != len(now):
            raise Refused("OSV didn't answer for each part")
        for (part, _), result in zip(now, results):
            for flaw in result.get("vulns", []):
                hits.setdefault(flaw["id"], set()).add(part)
            if result.get("next_page_token"):
                waiting.append((part, result["next_page_token"]))
    with ThreadPoolExecutor(8) as pool:
        details = list(pool.map(lambda number: ask("vulns/" + number), sorted(hits)))
    known = []
    for flaw in details:
        with_it = {(e, n, v) for e, n, v in hits[flaw["id"]] if e != ACTIONS or has(flaw, n, v)}
        if flaw.get("withdrawn") or not with_it:
            continue
        new = {"numbers": {flaw["id"], *flaw.get("aliases", [])}, "parts": with_it, "text": flaw.get("summary", "")}
        for same in [k for k in known if k["numbers"] & new["numbers"]]:       # one flaw can have an entry in two databases
            known.remove(same)
            new = {"numbers": new["numbers"] | same["numbers"], "parts": new["parts"] | same["parts"], "text": same["text"] or new["text"]}
        known.append(new)
    return known


def listed(text):
    """The rows of the list: the numbers in the first column, and the state in the last."""
    rows = []
    for line in text.splitlines():
        cells = [c.strip() for c in line.strip().strip("|").split("|")]
        numbers = set(NUMBER.findall(cells[0])) if line.startswith("|") else set()
        if not numbers:
            continue
        state = STATE.match(cells[-1])
        if not state:
            raise Refused(f"{LIST}: {min(numbers)} needs a state: Open, Fixed … <date>, or Accepted until <date>: <why>")
        if again := [n for r in rows for n in r["numbers"] & numbers]:
            raise Refused(f"{LIST}: {again[0]} is there twice")
        try:
            until = datetime.date.fromisoformat(state[4]) if state[4] else None
        except ValueError as error:
            raise Refused(f"{LIST}: {min(numbers)}: {error}") from error
        rows.append({"numbers": numbers, "state": state[1] or state[2] or state[3], "until": until})
    return rows


def problems(known, rows, used, today):
    """What a person must do, one line for each."""
    found, seen = [], []
    for flaw in known:
        number = min(flaw["numbers"], key=lambda n: (not n.startswith("CVE-"), n))
        where = "; ".join(f"{n} {v} in {', '.join(sorted(used[e, n, v]))}" for e, n, v in sorted(flaw["parts"]))
        row = next((r for r in rows if r["numbers"] & flaw["numbers"]), None)
        seen.append(row)
        if row is None:
            why = f"isn't in {LIST}"
        elif row["state"] == "Open":
            why = "is open"
        elif row["state"] == "Fixed":
            why = "is back: the list says that it's fixed"
        elif row["until"] < today:
            why = f"was accepted only until {row['until']}"
        else:
            continue
        found.append(f"{number} {why}. {flaw['text']} ({where})")
    for row in rows:
        if row["state"] != "Fixed" and not any(row is s for s in seen):
            found.append(f"{min(row['numbers'])} isn't in what we use now. Write in {LIST} what fixed it, and when")
    return found


def main():
    options = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    options.add_argument("--parts", action="store_true", help="only show the versions in use")
    used = parts()
    if options.parse_args().parts:
        print("\n".join(f"{e}: {n} {v} ({', '.join(sorted(files))})" for (e, n, v), files in sorted(used.items())))
        return
    try:
        rows = listed((ROOT / LIST).read_text())
        found = problems(flaws(used), rows, used, datetime.datetime.now(datetime.timezone.utc).date())
    except Refused as error:
        sys.exit(f"Not checked: {error}")
    if found:
        sys.exit("\n".join(found))
    print(f"ok: {len(used)} parts, and no known flaw that is open. The list has {len(rows)}")


if __name__ == "__main__":
    main()
