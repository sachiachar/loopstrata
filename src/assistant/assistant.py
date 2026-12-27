"""What the assistant's tools do: say what can be described, read the resources in a folder, and work out a change. Nothing here writes, or reaches another system."""
import copy
import os
import re

import yaml

import checks
import drivers
import model
import references
from drafts import MAX_TEXT, OWNERS, ROLE_NAMES, Drafts, Refused, defaults
from folder import Folder
from repo import SEPARATOR, NotRead, key, load
from version1 import BEGUN, HANDLED, comes_later, not_built

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
MOST_RESOURCES = 100        # the time for a draft grows with the square of it
PLATFORM = ("Platform", None, "default")


class Everyone:
    """Whoever runs the server can open the folder's files, so they see each Org. It decides nothing: who may merge is the git host's rule."""

    @staticmethod
    def sees(org):
        return True


def shown(k):
    return f"{k[0]} {k[1] + '/' if k[1] else ''}{k[2]}"


def document(*path):
    with open(os.path.join(ROOT, *path), encoding="utf-8") as f:
        return f.read()


def built():
    """What exists today, as the roadmap says it, so that it's said in one place."""
    text = re.search(r"^## Where it is today\n+(.*?)(?=^## )", document("ROADMAP.md"), re.M | re.S)[1]
    return re.sub(r"\[([^]]+)\]\([^)]+\)", r"\1", text).replace("**", "").replace("\n", " ").strip()


def example(kind):
    """The first resource of a kind in examples/, from what version 1 accepts if it's there."""
    for folder in ("acme", "demo"):
        for f in sorted(os.listdir(os.path.join(ROOT, "examples", folder))):
            if f.endswith(".yaml"):
                for part in SEPARATOR.split(document("examples", folder, f)):
                    if (doc := yaml.safe_load(part)) and doc["kind"] == kind:
                        return part.strip("\n") + "\n"
    return None


class Assistant:
    def __init__(self, folder):
        self.folder = Folder(folder)

    def describe(self, topic=None):
        if not topic:
            return {"today": built(),
                    "kinds": [{"kind": k["kind"], "is": k["summary"], "scope": k["scope"], "decidedBy": ROLE_NAMES.get(OWNERS.get(k["kind"]), "nobody in git: it's created in the cluster"),
                               "controllerHandlesIt": k["kind"] in HANDLED} for k in model.KINDS],
                    "parts": {p: d.replace("`", "") for p, d in model.PARTS.items()},
                    "drivers": [{"driver": n, "is": d["about"], "parts": d["parts"], "begun": n in BEGUN} for n, d in drivers.DRIVERS.items()]}
        kind = next((k for k in checks.KINDS if k.lower() == topic.lower()), None)
        if kind:
            section = re.search(rf"^## {kind}\n.*?(?=^## |\Z)", document("docs", "REFERENCE.md"), re.M | re.S)[0]
            return {"reference": section, "example": example(kind), "controllerHandlesIt": kind in HANDLED, "note": "The example's names, addresses and images are made up. Never copy them into a real resource."}
        if topic in drivers.DRIVERS:
            d = drivers.DRIVERS[topic]
            return {"driver": topic, "is": d["about"], "parts": d["parts"], "needsUrl": d["url"], "secretHasOneOfTheseSetsOfKeys": d["keys"], "aboutTheKeys": d.get("keys_note"),
                    "features": d["features"], "settings": d["config"], "begun": topic in BEGUN,
                    "note": "This is its description. `begun` says whether the controller has code for it, which can still lack parts.", "today": built()}
        raise Refused(f"There's nothing named {topic}. The kinds are {', '.join(checks.KINDS)}. The drivers are {', '.join(drivers.DRIVERS)}.")

    def read(self, kind=None, org=None, name=None):
        tree, problems, _ = self.folder.read()
        found = [(path, part, key(doc)) for path, _, part, doc in tree.segments()]
        if kind and kind not in checks.KINDS:
            raise Refused(f"There's no kind {kind}. The kinds are {', '.join(checks.KINDS)}.")
        mine = [(p, t, k) for p, t, k in found if kind in (None, k[0]) and org in (None, Drafts.org_of(k)) and name in (None, k[2])]
        if name and not mine:
            raise Refused(f"The folder has no valid {kind or 'resource'} named {name}{f' in {org}' if org else ''}. Call read without a name: it lists what's there, and what was left out.")
        out = {"folder": self.folder.path, "resources": [{"kind": k[0], "org": k[1], "name": k[2], "file": p, **({"yaml": t.strip("\n") + "\n"} if name else {})} for p, t, k in mine]}
        if not name:
            out["problems"] = problems + sorted({str(f) for f in self.wrong(tree)})
        return out

    def draft(self, resources=(), delete=(), used_by=None, opens=None):
        base, problems, partly = self.folder.read()
        if sum(map(len, resources)) > MAX_TEXT:
            raise Refused(f"One draft has at most {MAX_TEXT // 1024} KiB.")
        parts = [p for text in resources for p in SEPARATOR.split(text.replace("\r\n", "\n"))]
        if len(parts) + len(delete) > MOST_RESOURCES:
            raise Refused(f"One draft has at most {MOST_RESOURCES} resources. Make several.")
        edits, errors, mine = [], [], {}
        for n, part in enumerate(parts, 1):
            try:
                doc = load(part)
            except NotRead as x:
                errors.append(f"Document {n}: {x}.")
                continue
            if doc is None:
                continue
            if not isinstance(doc, dict) or doc.get("apiVersion") != checks.API_VERSION or not isinstance(doc.get("kind"), str) or doc["kind"] not in checks.KINDS:
                errors.append(f"Document {n}: it needs the apiVersion {checks.API_VERSION} and a kind of Loopstrata's.")
            elif wrong := checks.check_resource(copy.deepcopy(doc), ""):
                errors += [f"Document {n}: {w.strip()}" for w in wrong]
            elif doc["kind"] == "Hold":
                errors.append(f"Document {n}: a Hold isn't kept in git.")
            elif key(doc) in mine:
                errors.append(f"Document {n}: {shown(key(doc))} is in this draft already.")
            else:
                mine[key(doc)] = doc
                edits.append({"yaml": part})
        gone = [(d["kind"], d.get("namespace"), d["name"]) for d in delete]
        for k in gone:
            if k in mine:
                raise Refused(f"The draft both changes and deletes {shown(k)}. To replace it, leave it out of delete.")
            if not base.find(k):
                raise Refused(f"The folder has no valid {shown(k)} to delete.")
        if not errors and not edits and not gone:
            raise Refused("Give at least one resource to add, change or delete.")
        orgs = sorted({Drafts.org_of(k) for k in (*mine, *gone)} - {None})
        if len(orgs) > 1:
            raise Refused(f"One draft is for one Org, and this has {', '.join(orgs)}. Make one for each.")
        if used_by is not None and (not used_by or not any(k[0] == "Agent" for k in mine)):
            raise Refused("used_by names the roles that may use an Agent in this draft. Leave it out if there's no Agent, or if every role may.")
        tools = {k[2] for k in mine if k[0] == "Tool"}
        if not errors and (stray := [op for op in opens or {} if op.split(".", 1)[0] not in tools]):
            raise Refused(f"opens is for the operations of a Tool in this draft, and {', '.join(stray)} isn't one. To open another, draft the AccessPolicy.")
        out = {"errors": errors, "warnings": [], "missing": [], "changes": []} if errors else Drafts(_Fixed(base)).draft(Everyone, edits + [{"delete": d} for d in delete], used_by, opens=opens)
        before, notes = self.wrong(base), [f"Not looked at: {p}" for p in problems]
        if not out["errors"] and not base.find(PLATFORM) and PLATFORM not in mine:
            out["warnings"].insert(0, "There's no Platform, so each resource was checked by itself only. Whether they fit together, and whether what they name exists, wasn't checked.")
        for c in out["changes"]:
            for k, _, new in Drafts.differences(base, c.pop("_tree")):
                if new and (later := comes_later(defaults(new))):
                    notes.append(f"{shown(k)} uses what comes after version 1, so the controller refuses it: {', '.join(later)}.")
                if new and (missing := not_built(defaults(new))):
                    notes.append(f"{shown(k)} needs what the controller can't do yet: {', '.join(missing)}.")
            for f in c["files"]:
                if f["path"] in partly:
                    f["deleted"] = False
                    notes.append(f"{f['path']} also holds something that was left out. The difference doesn't show that, so don't replace or delete the whole file.")
                elif f["new"] and os.path.lexists(os.path.join(self.folder.path, f["path"])):
                    notes.append(f"{f['path']} is in the folder already, and was left out. The difference shows it as new.")
        return {"valid": not out["errors"], "errors": out["errors"], "warnings": out["warnings"], "rightsAdded": out["missing"], "changes": out["changes"],
                "wrongBefore": sorted({str(f) for f in before}), "notes": notes, "saved": False, "today": built()}

    @staticmethod
    def wrong(tree):
        return references.check_references([defaults(d) for d in tree.docs()]) if tree.files else []


class _Fixed:
    """One reading of the folder, as the repository that Drafts asks: so one answer is about one state."""

    def __init__(self, tree):
        self._tree = tree

    def tree(self):
        return type(self._tree)(self._tree.files)
