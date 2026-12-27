"""The resources in a folder on this machine, read again for each question. Nothing here writes.

The folder may hold other things, and some must not reach a model: a file with anything else in it, such as a Secret, is left out as a whole,
and named. So is what isn't valid, since the checks between resources need valid ones: only that resource, if the rest of its file can be read.
"""
import copy
import functools
import os
import re
import stat

import checks
import model
from repo import SEPARATOR, NotRead, Tree, key, load

MOST_FILES, MOST_BYTES = 5000, 1024 * 1024
ELSEWHERE = {"node_modules", "vendor", "venv"}        # and every folder with a name that starts with a dot


class TooMany(Exception):
    """The folder is too large to be one with resources."""


def named(doc):
    """What an invalid resource calls itself, if that's a kind and a name. Anything else could be a value in the wrong place."""
    m = doc.get("metadata") if isinstance(doc.get("metadata"), dict) else {}
    if doc.get("kind") in list(checks.KINDS) and isinstance(m.get("name"), str) and re.fullmatch(model.NAME, m["name"]):
        return f"{doc['kind']} {m['name']}"
    return "a resource"


@functools.lru_cache(maxsize=4096)
def look(part):
    """One document: whether it's ours, its key if it can be used, and what's wrong with it."""
    doc = load(part)
    if doc is None:
        return "empty", None, None
    if not isinstance(doc, dict) or not str(doc.get("apiVersion", "")).startswith(checks.API_VERSION.split("/")[0] + "/"):
        return "other", None, None
    if checks.check_resource(copy.deepcopy(doc), ""):
        return "ours", None, f"{named(doc)} isn't valid, so it's left out. Send its text to draft, which says what's wrong."
    if doc["kind"] == "Hold":
        return "ours", None, f"{named(doc)} is left out: a Hold isn't kept in git."
    return "ours", key(doc), None


def content(full):
    """A file's text, or why it isn't read. Never a link, or something that only looks like a file and could keep us waiting."""
    try:
        with open(os.open(full, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)), "rb") as f:
            if not stat.S_ISREG(os.fstat(f.fileno()).st_mode):
                return None, "it isn't an ordinary file"
            data = f.read(MOST_BYTES + 1)
        if len(data) > MOST_BYTES:
            return None, "it's larger than 1 MiB"
        return data.decode("utf-8").replace("\r\n", "\n"), None
    except (OSError, UnicodeDecodeError) as x:
        return None, f"it can't be ({type(x).__name__})"


class Folder:
    def __init__(self, path):
        self.path = os.path.realpath(path)
        if not os.path.isdir(self.path):
            raise NotADirectoryError(self.path)

    def files(self):
        seen = 0
        for where, folders, names in os.walk(self.path):        # it follows no link to a folder
            folders[:] = sorted(f for f in folders if not f.startswith(".") and f not in ELSEWHERE)
            for n in sorted(names):
                seen += 1
                if seen > MOST_FILES:
                    raise TooMany(f"{self.path} has more than {MOST_FILES} files. Start the server with --folder, and the folder that has the resources.")
                full = os.path.join(where, n)
                if n.endswith((".yaml", ".yml")) and not n.startswith(".") and not os.path.islink(full):
                    yield os.path.relpath(full, self.path).replace(os.sep, "/"), full

    def read(self):
        """The valid resources as a Tree; what was left out, in words that repeat nothing but names; and the files that are in the Tree only in part."""
        files, problems, where, partly = {}, [], {}, set()
        for path, full in self.files():
            text, why = content(full)
            if why:
                problems.append(f"{path}: not read, since {why}.")
                continue
            if "loopstrata.org/" not in text:
                continue
            parts = SEPARATOR.split(text)
            try:
                found = [look(p) for p in parts]
            except NotRead as x:
                problems.append(f"{path}: left out, since one of its documents can't be read. In that document, {x}.")
                continue
            kinds = {k for k, _, _ in found}
            if "ours" not in kinds:
                continue        # it only mentions the name
            if "other" in kinds:
                problems.append(f"{path}: left out, since it also holds something that isn't Loopstrata's. Keep those in a file of their own.")
                continue
            keep = []
            for n, (part, (is_, k, wrong)) in enumerate(zip(parts, found), 1):
                if wrong:
                    problems.append(f"{path}, document {n}: {wrong}")
                elif k in where:
                    problems.append(f"{path}, document {n}: {k[0]} {k[1] + '/' if k[1] else ''}{k[2]} is in {where[k]} already. This one is left out.")
                else:
                    if k:
                        where[k] = path
                    keep.append(part)
            if any(p.strip() for p in keep):
                files[path] = text if len(keep) == len(parts) else "---\n".join(keep)
                if len(keep) < len(parts):
                    partly.add(path)
        return Tree(files), problems, partly
