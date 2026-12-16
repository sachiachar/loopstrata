"""What the demo starts with: the Org of examples/acme, and what examples/demo adds: agents, Evals, a Loop and the parts that come after version 1."""
import glob
import hashlib
import os
import time

import yaml

from repo import FILES, SEPARATOR, Tree, key
from simulator import Simulator

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
BOT = {"name": "Platform setup", "email": "setup@example.com"}


def digest(name):
    return "sha256:" + hashlib.sha256(name.encode()).hexdigest()


# What a registry would list: the console pins a tag to its digest.
IMAGES = [{"repository": f"registry.example.com/{r}", "tag": t, "digest": digest(r + t)} for r, tags in
          {"agent": ["1.0", "1.1", "1.2"], "session-agent": ["1.0", "1.1"], "harness-claude-code": ["1.0"]}.items() for t in tags]


def example_tree():
    tree, texts = Tree({}), {}
    for folder in ("acme", "demo"):      # the demo's resource replaces Acme's of the same name
        for f in sorted(glob.glob(os.path.join(ROOT, "examples", folder, "*.yaml"))):
            for part in SEPARATOR.split(open(f).read()):
                doc = yaml.safe_load(part)
                if doc:
                    texts[key(doc)] = part
    for k, text in texts.items():
        if k[0] == "Agent":
            repository = yaml.safe_load(text)["spec"]["image"].split("@")[0]
            text = text.replace("sha256:" + "0" * 64, digest(repository.split("/")[1] + "1.0"))
        path = FILES[k[0]].format(ns=k[1], name=k[2])
        tree.files[path] = (tree.files[path].rstrip("\n") + "\n---\n" if path in tree.files else "") + text.strip("\n") + "\n"
    return tree


def start_empty(repo):
    """Nothing but a repository: the platform is set up from the console."""
    repo.seed(Tree({}), "Start an empty repository", BOT)
    sim = Simulator()
    sim.watched = True
    return sim


def start(repo):
    """Three days of history: everything set up, then a second revision of one agent."""
    sim, now, day = Simulator(), time.time(), 86400
    tree = example_tree()
    repo.seed(tree, "Set up Acme, its agents and their rights", BOT, now - 3 * day)
    sim.offset = -3 * day
    sim.sync(tree.docs())
    sim.settle(3 * day)
    path = FILES["Agent"].format(ns="acme", name="service-agent")
    tree.files[path] = tree.files[path].replace(digest("agent1.0"), digest("agent1.1"))
    repo.seed(tree, "service-agent: use image 1.1", {"name": "Ana", "email": "ana@example.com"}, now - day)
    sim.offset = -day
    sim.sync(tree.docs())
    sim.settle(day)
    sim.traces.history()
    sim.watched = True
    return sim
