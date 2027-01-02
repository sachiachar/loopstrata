"""Reads a real platform: its resources from the cluster with kubectl, and their history from the git repository that Argo CD installs them from.

It only reads. `kubectl get` and `git clone` and `git fetch` are all it runs, with the rights of whoever started the console. It never asks for Secrets.
"""
import copy
import json
import os
import subprocess
import threading
import time

import yaml

import checks
import model
from cluster import Cluster
from repo import SEPARATOR, Repo, Tree, key

EVERY = 5                   # seconds between two readings of the cluster
FETCH = 30                  # and of git
LIMIT = 30                  # seconds that one reading may take
NOT_ANSWERING = {"NoAnswer"}     # the reasons of an Org's TracesReady that mean its store is down, and not set up wrongly


class NotReadable(Exception):
    """The cluster or the repository gave no answer. Says why."""


def run(*command, env=None):
    try:
        r = subprocess.run(command, capture_output=True, text=True, timeout=LIMIT, env={**os.environ, **(env or {})})
    except FileNotFoundError:
        raise NotReadable(f"{command[0]} isn't installed") from None
    except subprocess.TimeoutExpired:
        raise NotReadable(f"{command[0]} gave no answer in {LIMIT} seconds") from None
    if r.returncode:
        raise NotReadable((r.stderr.strip().splitlines() or [f"{command[0]} failed"])[-1])
    return r.stdout


def kubectl(context=None):
    """A function that lists every resource of ours."""
    kinds = ",".join(f"{k['plural']}.{model.GROUP}" for k in model.KINDS)
    where = ["--context", context] if context else []
    return lambda: json.loads(run("kubectl", *where, "get", kinds, "--all-namespaces", "-o", "json", f"--request-timeout={LIMIT - 5}s"))["items"]


def conditions(kind, status, generation):
    """All of the kind's conditions, in their order. One that the controller hasn't written is Unknown, and so is `Ready` if it's about an older version."""
    there = {c["type"]: c for c in status.get("conditions", [])}
    out = []
    for t in model.CONDITIONS[kind]:
        c = there.get(t) or {"type": t, "status": "Unknown", "reason": "NotReported", "message": "The controller hasn't said yet.", "lastTransitionTime": None}
        out.append({**c, "message": c.get("message", "")})
    if status.get("observedGeneration", generation) != generation:
        out[-1] = {**out[-1], "status": "Unknown", "reason": "Outdated", "message": "The controller hasn't read the newest version yet."}
    return out


def taken(items):
    """The resources as the console keeps them, from a list that the API server gave."""
    objects = {}
    for x in items:
        kind, meta = x["kind"], x["metadata"]
        doc = {"apiVersion": x["apiVersion"], "kind": kind, "metadata": {f: meta[f] for f in ("name", "namespace") if f in meta}, "spec": copy.deepcopy(x.get("spec", {}))}
        checks.apply_defaults(checks.KINDS[kind]["spec"], doc["spec"])
        status = copy.deepcopy(x.get("status", {}))
        status["conditions"] = conditions(kind, status, meta.get("generation", 1))
        objects[(kind, meta.get("namespace"), meta["name"])] = {"doc": doc, "generation": meta.get("generation", 1), "status": status, "created": meta["creationTimestamp"]}
    for (kind, ns, _), o in objects.items():
        if kind == "Agent":
            o["status"].setdefault("revisions", {})
        if kind == "Hold":
            o["status"].setdefault("since", o["created"])
        if "heldBy" in o["status"]:      # the lists aren't from one moment, so a Hold can be gone already
            o["status"]["heldBy"] = [h for h in o["status"]["heldBy"] if ("Hold", ns, h) in objects]
        for p in o["status"].get("providers", {}).values() if kind == "Platform" else ():
            p.setdefault("message", "Not answering." if not p["ready"] else "")
    return objects


class NoTraces:
    """No trace is made up for a real platform: they come from an Org's Langfuse, or from nowhere."""
    kept = {}


class Live(Cluster):
    real, traces = True, NoTraces()

    def __init__(self, name, read):
        super().__init__()
        self.name, self._read, self._at, self.lock = name, read, None, threading.RLock()

    def now(self):
        return time.time()

    def reconcile(self):
        """Nothing to do: the controller does it. The simulator has this to move on."""

    def refresh(self):
        """Reads everything again. If that fails, what was read before stays, and `problem` says since when."""
        try:
            objects = taken(self._read())
        except (NotReadable, ValueError) as x:
            if self._at is None:
                raise
            self.problem = f"The cluster can't be read: {x}. What you see is from {time.strftime('%H:%M:%S', time.gmtime(self._at))} UTC."
            return
        providers = next((o["status"].get("providers", {}) for k, o in objects.items() if k[0] == "Platform"), {})
        down = {n for n, p in providers.items() if not p["ready"]}
        down |= {f"{k[2]}/traces" for k, o in objects.items() if k[0] == "Org" for c in o["status"]["conditions"] if c["type"] == "TracesReady" and c["status"] == "False" and c["reason"] in NOT_ANSWERING}
        with self.lock:         # nobody sees half of the old and half of the new
            self.objects, self.down, self.problem, self._at = objects, down, None, time.time()


class LiveRepo(Repo):
    """The repository that Argo CD reads. Of it, only the folder of this cluster, and in that only Loopstrata's resources."""

    def __init__(self, path, url, folder, branch="main", before=None):
        self.folder, self.branch = folder.strip("/"), branch
        self.folders = [self.folder, *([before.strip("/")] if before else [])]      # the newest name first
        # Without `--mirror`, a fetch wouldn't move main. And git must never wait for a password that nobody can type.
        run("git", "clone", "-q", "--mirror", url, path, env={"GIT_TERMINAL_PROMPT": "0"})
        super().__init__(path)
        self._blobs = {}
        if not self.tree().files:
            raise NotReadable(f"{self.folder} on {branch} holds no Loopstrata resource")

    def git(self, *args, **kw):
        if args[0] not in ("rev-parse", "ls-tree", "cat-file", "log"):
            raise RuntimeError("A real platform's repository is only read here.")
        return super().git(*(self._named(a) for a in args), **kw)

    def _named(self, arg):
        return {"main": self.branch, "main^{tree}": f"{self.branch}^{{tree}}"}.get(arg, arg)

    def fetch(self):
        """Gives a function that takes the news in. The fetch itself can take a while, so it needs no lock."""
        run("git", "--git-dir", self.path, "fetch", "-q", "--prune", env={"GIT_TERMINAL_PROMPT": "0"})

        def take():
            before = self._known.get(("_oid", "main"))
            self._known.clear()
            if self._oid("main") != before:
                self.version += 1
        return take

    def tree(self, ref="main"):
        oid = self._oid(ref)
        if oid not in self._trees:
            self._trees[oid] = next(filter(None, (self._files(oid, f) for f in self.folders)), {})
        return Tree(self._trees[oid])

    def _files(self, oid, folder):
        files = {}
        for line in self.git("ls-tree", "-r", oid, "--", folder).splitlines():
            meta, path = line.split("\t", 1)
            blob = meta.split()[2]
            if path.endswith((".yaml", ".yml")):
                if blob not in self._blobs:
                    self._blobs[blob] = ours(self.git("cat-file", "blob", blob))
                if self._blobs[blob]:
                    files[path] = self._blobs[blob]
        return files

    def changes(self):
        return []           # pull requests are at the git host, and the console doesn't read them yet

    def change(self, change):
        return None

    def log(self, limit=60):
        out, k = [], ("log", limit)
        if k in self._known:
            return self._known[k]
        for line in self.git("log", "--first-parent", f"-{limit}", "--format=%H%x00%P%x00%an%x00%at%x00%s", "main", "--", *self.folders).splitlines():
            oid, parents, name, at, subject = line.split("\0")
            parents = parents.split()
            made = self._info(parents[1]) if len(parents) > 1 else None
            out.append({"commit": oid, "parent": parents[0] if parents else None, "at": int(at), "title": made["title"] if made else subject,
                        "author": made["author"] if made else name, "approver": name if made else None})
        self._known[k] = out
        return out


    def history(self, k, limit=30):
        """As in Repo, but also from the time when the folder had its earlier name. Git can't be left to guess that one: two clusters' files are often the same."""
        found = self.tree().find(k)
        if not found:
            return []
        paths = [f + found[0].removeprefix(self.folder) for f in self.folders]
        out = []
        for line in self.git("log", "--no-merges", f"-{limit}", "--format=%H%x00%an%x00%at%x00%s", "main", "--", *paths).splitlines():
            oid, name, at, subject = line.split("\0")
            doc = next((d for d in self.tree(oid).docs() if key(d) == k), None)
            out.append({"commit": oid[:8], "author": name, "at": int(at), "title": subject, "doc": doc})
        return out


def ours(text):
    """The parts of a file that are Loopstrata's resources. An Org's folder can hold other Kubernetes objects too."""
    parts = []
    for part in SEPARATOR.split(text):
        try:
            doc = yaml.safe_load(part)
        except yaml.YAMLError:
            continue
        if isinstance(doc, dict) and doc.get("apiVersion") == checks.API_VERSION and doc.get("kind") in checks.KINDS and isinstance(doc.get("metadata"), dict) and "name" in doc["metadata"]:
            parts.append(part.strip("\n") + "\n")
    return "---\n".join(parts)


def watch(console):
    """Keeps both up to date, until the program ends."""
    cluster, repo = console.cluster, console.repo
    cluster.lock = console.lock

    def forever(seconds, work):
        while True:
            time.sleep(seconds)
            work()

    def fetch():
        try:
            take = repo.fetch()
        except NotReadable as x:
            print(f"  git can't be read: {x}", flush=True)
            return
        with console.lock:
            take()
    for seconds, work in ((EVERY, cluster.refresh), (FETCH, fetch)):
        threading.Thread(target=forever, args=(seconds, work), daemon=True).start()
