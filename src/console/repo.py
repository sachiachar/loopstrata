"""The git repository the resources live in, and changes to it.

A change is a branch with one commit, as a pull request is. This adapter keeps them in a bare repository
on this machine, where the console itself merges. For a git host it would open pull requests with the
person's own sign-in, and the host would merge by its own rules.
"""
import copy
import difflib
import functools
import io
import os
import re
import subprocess
import uuid

import yaml
from ruamel.yaml import YAML

SEPARATOR = re.compile(r"^---[ \t]*\n", re.M)
FILES = {"Platform": "platform.yaml", "Model": "models.yaml", "EgressProfile": "egress-profiles.yaml", "Org": "orgs/{name}/org.yaml",
         "AccessPolicy": "orgs/{ns}/access-policy.yaml", "Tool": "orgs/{ns}/tools.yaml", "Knowledge": "orgs/{ns}/knowledge.yaml", "Memory": "orgs/{ns}/memory.yaml",
         "Eval": "orgs/{ns}/evals.yaml", "Loop": "orgs/{ns}/loops.yaml", "Agent": "orgs/{ns}/agents/{name}.yaml"}


class NotRead(ValueError):
    """A text isn't one YAML document as we take them. Says why and where, without what it holds."""


class _Strict(yaml.SafeLoader):
    def construct_mapping(self, node, deep=False):
        seen = set()
        for k, _ in node.value:
            if (k.tag, str(k.value)) in seen:
                raise NotRead(f"line {k.start_mark.line + 1}: the same field twice")
            seen.add((k.tag, str(k.value)))
        return super().construct_mapping(node, deep)


def load(text):
    """One document, from somebody else. Some lines of aliases can stand for gigabytes, a change through one reaches what shares it, and of a field
    that's there twice only the last would be checked. So it takes neither."""
    try:
        depth = documents = 0
        for e in yaml.parse(text, Loader=yaml.SafeLoader):
            line = e.start_mark.line + 1
            documents += isinstance(e, yaml.DocumentStartEvent)
            depth += isinstance(e, yaml.CollectionStartEvent) - isinstance(e, yaml.CollectionEndEvent)
            if isinstance(e, yaml.AliasEvent):
                raise NotRead(f"line {line}: an alias (*). Write the value out")
            if documents > 1:
                raise NotRead(f"line {line}: a second document. Separate them with a line that has only ---")
            if depth > 50:
                raise NotRead(f"line {line}: more than 50 levels")
        return yaml.load(text, Loader=_Strict)
    except yaml.YAMLError as x:
        mark = getattr(x, "problem_mark", None)
        raise NotRead(f"line {mark.line + 1 if mark else '?'}: {x.problem if isinstance(x, (yaml.scanner.ScannerError, yaml.parser.ParserError)) else 'not valid YAML'}") from None
    except NotRead:
        raise
    except ValueError:
        raise NotRead("a date or a number that doesn't exist") from None


class Conflict(Exception):
    """The change no longer fits what's on main."""


def key(doc):
    return doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]


def ryaml():
    y = YAML()
    y.width, y.preserve_quotes = 4096, True
    y.indent(mapping=2, sequence=4, offset=2)
    return y


def to_yaml(doc):
    out = io.StringIO()
    ryaml().dump(doc, out)
    return out.getvalue()


def merge_into(old, new):
    """Change only what differs, so comments and layout stay."""
    for k in [k for k in old if k not in new]:
        del old[k]
    for k, v in new.items():
        if isinstance(v, dict) and isinstance(old.get(k), dict):
            merge_into(old[k], v)
        elif isinstance(v, list) and isinstance(old.get(k), list):
            if list(old[k]) != v:
                for x in [x for x in old[k] if x not in v]:
                    old[k].remove(x)
                for x in v:
                    if x not in old[k]:
                        old[k].append(x)
                if list(old[k]) != v:     # the order changed too
                    old[k][:] = v
        elif old.get(k) != v:
            old[k] = v


@functools.lru_cache(maxsize=2048)
def parsed(text):
    """The resources of one file. Shared: whoever gives one away copies it."""
    return [(i, part, doc) for i, part in enumerate(SEPARATOR.split(text)) if (doc := yaml.safe_load(part))]


def remembered(f):
    """Only this process writes to the repository, so an answer holds until it does."""
    @functools.wraps(f)
    def run(self, *args):
        k = (f.__name__, *args)
        if k not in self._known:
            self._known[k] = f(self, *args)
        return self._known[k]
    return run


MISSING = object()


def merge_docs(base, ours, theirs):
    """Both sides' changes to a resource, where they don't touch the same thing. Lists of names are sets: each side adds and removes its own."""
    if ours == theirs or theirs == base:
        return ours
    if ours == base:
        return theirs
    if isinstance(ours, dict) and isinstance(theirs, dict) and (base is MISSING or isinstance(base, dict)):
        old, out = {} if base is MISSING else base, {}
        for k in [*ours, *(k for k in theirs if k not in ours)]:
            v = merge_docs(old.get(k, MISSING), ours.get(k, MISSING), theirs.get(k, MISSING))
            if v is not MISSING:
                out[k] = v
        return out
    if all(isinstance(x, list) and all(isinstance(i, str) for i in x) for x in (ours, theirs)):
        old = base if isinstance(base, list) else []
        return [x for x in ours if x in theirs or x not in old] + [x for x in theirs if x not in ours and x not in old]
    raise Conflict("Someone changed the same thing since. Close this change and make it again from what's there now.")


def keep_layout(old, new):
    """Where a line says the same as before, keep it as it was written: a diff then shows only what changed."""
    def plain(line):
        return re.sub(r"\s+(?=#)", " ", re.sub(r"(?<=\{)\s+|\s+(?=\})", "", line)).rstrip()
    a, b = old.splitlines(), new.splitlines()
    out = []
    for op, i, j, m, n in difflib.SequenceMatcher(None, [plain(x) for x in a], [plain(x) for x in b], autojunk=False).get_opcodes():
        out += a[i:j] if op == "equal" else b[m:n]
    return "\n".join(out) + "\n"


class Tree:
    """The files of one commit, and edits to them by resource."""

    def __init__(self, files):
        self.files = dict(files)

    def segments(self):
        for path, text in sorted(self.files.items()):
            for i, part, doc in parsed(text):
                yield path, i, part, doc

    def docs(self):
        return [copy.deepcopy(d) for _, _, _, d in self.segments()]

    def find(self, k):
        return next(((p, i, part) for p, i, part, d in self.segments() if key(d) == k), None)

    def text(self, k):
        found = self.find(k)
        return found[2].strip("\n") + "\n" if found else None

    def _replace(self, path, i, part):
        parts = SEPARATOR.split(self.files[path])
        if part is None:
            del parts[i]
        else:
            parts[i] = part.strip("\n") + "\n"
        if any(p.strip() for p in parts):
            self.files[path] = "---\n".join(parts)
        else:
            del self.files[path]

    def put_text(self, text):
        k = key(yaml.safe_load(text))
        found = self.find(k)
        if found:
            return self._replace(found[0], found[1], text)
        path = FILES[k[0]].format(ns=k[1], name=k[2])
        old = self.files.get(path)
        self.files[path] = (old.rstrip("\n") + "\n---\n" if old else "") + text.strip("\n") + "\n"

    def put(self, doc):
        found = self.find(key(doc))
        if not found:
            return self.put_text(to_yaml(doc))
        y = ryaml()
        old = y.load(found[2])
        merge_into(old, doc)
        out = io.StringIO()
        y.dump(old, out)
        self._replace(found[0], found[1], keep_layout(found[2], out.getvalue()))

    def delete(self, k):
        path, i, _ = self.find(k)
        self._replace(path, i, None)

    def diff(self, other):
        """From this tree to the other, as [(path, unified diff)]."""
        out = []
        for path in sorted(set(self.files) | set(other.files)):
            a, b = self.files.get(path, ""), other.files.get(path, "")
            if a != b:
                lines = difflib.unified_diff(a.splitlines(), b.splitlines(), lineterm="", n=3)
                out.append({"path": path, "new": path not in self.files, "deleted": path not in other.files, "diff": "\n".join(list(lines)[2:])})
        return out


class Repo:
    def __init__(self, path):
        self.path = path
        self._trees, self._known, self.version = {}, {}, 0
        if not os.path.exists(os.path.join(path, "HEAD")):
            subprocess.run(["git", "init", "-q", "--bare", "-b", "main", path], check=True)

    def git(self, *args, stdin=None, env=None, ok=(0,)):
        r = subprocess.run(["git", "--git-dir", self.path, *args], input=stdin, capture_output=True, text=True, env={**os.environ, **(env or {})})
        if r.returncode not in ok:
            raise RuntimeError(f"git {args[0]}: {r.stderr.strip()}")
        if args[0] == "update-ref":
            self._known.clear()
            self.version += 1
        return r.stdout

    @remembered
    def _oid(self, ref):
        return self.git("rev-parse", f"{ref}^{{tree}}").strip()

    def tree(self, ref="main"):
        oid = self._oid(ref)
        if oid not in self._trees:
            files = {}
            for line in self.git("ls-tree", "-r", oid).splitlines():
                meta, path = line.split("\t", 1)
                files[path] = self.git("cat-file", "blob", meta.split()[2])
            self._trees[oid] = files
        return Tree(self._trees[oid])

    def _write(self, tree):
        index = os.path.join(self.path, f"index-{uuid.uuid4().hex}")
        env = {"GIT_INDEX_FILE": index}
        try:
            for path, text in tree.files.items():
                blob = self.git("hash-object", "-w", "--stdin", stdin=text).strip()
                self.git("update-index", "--add", "--cacheinfo", f"100644,{blob},{path}", env=env)
            return self.git("write-tree", env=env).strip()
        finally:
            if os.path.exists(index):
                os.remove(index)

    def _commit(self, tree_oid, parents, message, author, when=None):
        who = {"NAME": author["name"], "EMAIL": author["email"]}
        env = {f"GIT_{r}_{k}": v for r in ("AUTHOR", "COMMITTER") for k, v in who.items()}
        if when:
            env.update(GIT_AUTHOR_DATE=f"{int(when)} +0000", GIT_COMMITTER_DATE=f"{int(when)} +0000")
        return self.git("commit-tree", tree_oid, *[x for p in parents for x in ("-p", p)], stdin=message, env=env).strip()

    def seed(self, tree, message, author, when=None):
        head = self.git("rev-parse", "-q", "--verify", "main", ok=(0, 1)).strip()
        self.git("update-ref", "refs/heads/main", self._commit(self._write(tree), [head] if head else [], message, author, when))

    # --- changes ---

    def open(self, tree, title, reason, author, related=()):
        change = uuid.uuid4().hex[:8]
        message = " ".join(title.split()) + "\n\n" + reason.strip() + "\n"
        message += "".join(f"\nRelated-Change: {r}" for r in related)
        head = self.git("rev-parse", "main").strip()
        self.git("update-ref", f"refs/heads/change/{change}", self._commit(self._write(tree), [head], message, author))
        return change

    @remembered
    def _info(self, ref):
        oid, name, email, at, subject, body = self.git("log", "-1", "--format=%H%x00%an%x00%ae%x00%at%x00%s%x00%b", ref).rstrip("\n").split("\0")
        related = re.findall(r"^Related-Change: (\w+)$", body, re.M)
        return {"commit": oid, "author": name, "email": email, "at": int(at), "title": subject,
                "reason": re.sub(r"^Related-Change: \w+\n?", "", body, flags=re.M).strip(), "related": related}

    @remembered
    def changes(self):
        ids = [r[len("change/"):] for r in self.git("for-each-ref", "--format=%(refname:short)", "refs/heads/change").split()]
        return sorted(({"id": i, **self._info(f"change/{i}")} for i in ids), key=lambda c: -c["at"])

    def change(self, change):
        if not re.fullmatch(r"[0-9a-f]{8}", change) or not self.git("rev-parse", "-q", "--verify", f"refs/heads/change/{change}", ok=(0, 1)).strip():
            return None
        return {"id": change, **self._info(f"change/{change}")}

    def result(self, change):
        """What main would be with the change."""
        found = self._result(change)
        if isinstance(found, Conflict):
            raise Conflict(str(found))
        return Tree(found.files)

    @remembered
    def _result(self, change):
        try:
            return self._merged(change)
        except Conflict as x:
            return x

    def _merged(self, change):
        r = subprocess.run(["git", "--git-dir", self.path, "merge-tree", "--write-tree", "main", f"change/{change}"], capture_output=True, text=True)
        if r.returncode == 1:
            return self._merge_by_resource(change)
        if r.returncode:
            raise RuntimeError(r.stderr)
        return self.tree(r.stdout.split()[0])

    def _merge_by_resource(self, change):
        """Git compares lines, so two additions side by side conflict. Compare the resources instead; what really clashes still does."""
        base = {key(d): d for d in self.tree(self.git("merge-base", "main", f"change/{change}").strip()).docs()}
        out, theirs = self.tree(), {key(d): d for d in self.tree(f"change/{change}").docs()}
        ours = {key(d): d for d in out.docs()}
        for k in sorted(set(base) | set(theirs), key=str):
            merged = merge_docs(base.get(k, MISSING), ours.get(k, MISSING), theirs.get(k, MISSING))
            if merged is MISSING and k in ours:
                out.delete(k)
            elif merged is not MISSING and merged != ours.get(k):
                out.put(merged)
        return out

    def merge(self, change, person):
        info, tree = self.change(change), self.result(change)
        parents = [self.git("rev-parse", r).strip() for r in ("main", f"change/{change}")]
        self.git("update-ref", "refs/heads/main", self._commit(self._write(tree), parents, f"Merge: {info['title']}\n\nChange: {change}\n", person), parents[0])
        self.git("update-ref", "-d", f"refs/heads/change/{change}")

    def close(self, change):
        self.git("update-ref", "-d", f"refs/heads/change/{change}")

    @remembered
    def log(self, limit=60):
        """What reached main, newest first: each change once, with who made it and who approved it."""
        out = []
        for line in self.git("log", "--first-parent", f"-{limit}", "--format=%H%x00%P%x00%an%x00%at%x00%s", "main").splitlines():
            oid, parents, name, at, subject = line.split("\0")
            parents = parents.split()
            made = self._info(parents[1]) if len(parents) > 1 else None
            out.append({"commit": oid, "parent": parents[0] if parents else None, "at": int(at), "title": made["title"] if made else subject,
                        "author": made["author"] if made else name, "approver": name if made else None})
        return out

    def history(self, k, limit=30):
        """The commits that changed a resource's file, newest first, with the resource as each left it."""
        found = self.tree().find(k)
        path = found[0] if found else FILES[k[0]].format(ns=k[1], name=k[2])
        out = []
        for line in self.git("log", "--no-merges", f"-{limit}", "--format=%H%x00%an%x00%at%x00%s", "main", "--", path).splitlines():
            oid, name, at, subject = line.split("\0")
            doc = next((d for d in self.tree(oid).docs() if key(d) == k), None)
            out.append({"commit": oid[:8], "author": name, "at": int(at), "title": subject, "doc": doc})
        return out
