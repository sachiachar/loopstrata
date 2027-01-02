"""Run the console on this machine, against a simulated platform:  uv run src/console/serve.py [--empty] [--port 8700]

--live NAME shows a real platform instead, and only reads it. It needs kubectl with access to the cluster, and the git repository that Argo CD reads:

    uv run src/console/serve.py --live akamai --repo https://github.com/example/resources.git --folder clusters/akamai

--langfuse FILE reads traces from a real Langfuse (server v4) instead of making them up. The file says where each Org's project is:

    acme: { url: "https://langfuse.example.net", public-key: pk-lf-…, secret-key: sk-lf-… }

--send-demo also sends the demo's made-up traces there, as agents would. Never use it with a project that's in use.
In place of the two keys, `keys: <folder>` names a folder that has them as files.
"""
import argparse
import os
import sys
import tempfile
import uuid

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path[:0] = [HERE, os.path.join(os.path.dirname(HERE), "schema"), os.path.dirname(HERE)]        # for the schema, and drivers

import yaml  # noqa: E402


def stores(file):
    from langfuse import Langfuse
    out = {}
    for org, s in yaml.safe_load(open(file)).items():
        if "keys" in s:         # a folder with the two keys as files, as a cluster mounts a Secret. Without them, the page says that there's no key
            if not all(os.path.isfile(os.path.join(s["keys"], k)) for k in ("public-key", "secret-key")):
                continue
            s = {"url": s["url"], **{k: open(os.path.join(s["keys"], k)).read().strip() for k in ("public-key", "secret-key")}}
        out[org] = Langfuse(s["url"], s)
    return out


def make(folder, first="demo", stores=None, send=False):
    from app import build
    from repo import Repo
    from seed import IMAGES, start, start_empty
    from service import Console

    def begin(how):
        people = yaml.safe_load(open(os.path.join(HERE, "people.yaml")))
        if how == "empty":       # there's no Org to have a role in yet: they have it in each one that's added
            for role in (r for p in people for r in p["roles"]):
                role["orgs"] = ["*"] if role["role"] != "org-admin" else []      # an Org admin has one Org: the first
        repo = Repo(os.path.join(folder, f"resources-{uuid.uuid4().hex[:8]}.git"))
        return repo, (start_empty if how == "empty" else start)(repo), people
    console = Console(None, None, [], IMAGES)
    console.first, console.stores = first, stores or {}
    app = build(console, begin)
    if send:
        from langfuse import Sender
        Sender(console).start()
    return app


def make_live(folder, name, read, url, path, branch="main", stores=None, before=None):
    """The same console, over a real platform. Everybody who opens it can see all of it, and change nothing."""
    from app import build
    from live import Live, LiveRepo, watch
    from service import Console

    cluster = Live(name, read)
    cluster.refresh()
    repo = LiveRepo(os.path.join(folder, "resources.git"), url, path, branch, before)
    viewer = {"id": "viewer", "name": "Viewer", "email": "", "roles": [{"role": "viewer", "orgs": ["*"]}]}
    console = Console(repo, cluster, [viewer])
    console.first, console.stores = "live", stores or {}
    app = build(console, lambda how: (repo, cluster, [viewer]))
    watch(console)
    return app


if __name__ == "__main__":
    import uvicorn
    ap = argparse.ArgumentParser(description="The loopstrata console, against a simulated platform.")
    ap.add_argument("--port", type=int, default=8700)
    ap.add_argument("--empty", action="store_true", help="start with nothing set up, instead of the demo")
    ap.add_argument("--langfuse", metavar="FILE", help="read traces from Langfuse: a file with each Org's url, public-key and secret-key")
    ap.add_argument("--send-demo", action="store_true", help="with --langfuse: send the demo's made-up traces there too")
    ap.add_argument("--live", metavar="NAME", help="show a real platform, and only read it. NAME is what the pages call its cluster")
    ap.add_argument("--context", help="with --live: the kubectl context. Without it, the current one")
    ap.add_argument("--repo", help="with --live: the git repository that Argo CD reads the resources from")
    ap.add_argument("--folder", default="", help="with --live: this cluster's folder in that repository")
    ap.add_argument("--folder-before", help="with --live: an earlier name of that folder, to show the history from then too")
    ap.add_argument("--branch", default="main", help="with --live: the branch that Argo CD reads")
    args = ap.parse_args()
    if args.live and (args.empty or args.send_demo):
        ap.error("--live shows a real platform: it can't start empty, and never gets made-up traces")
    if bool(args.live) != bool(args.repo):
        ap.error("--live and --repo go together")
    if args.send_demo and not args.langfuse:
        ap.error("--send-demo needs --langfuse")
    port = args.port
    with tempfile.TemporaryDirectory(prefix="loopstrata-console-") as folder:
        if args.live:
            from live import NotReadable, kubectl
            try:
                app = make_live(folder, args.live, kubectl(args.context), args.repo, args.folder, args.branch, args.langfuse and stores(args.langfuse), args.folder_before)
            except NotReadable as x:
                sys.exit(f"The platform can't be read: {x}")
            about = f"{args.live}, a real platform; it only reads"
        else:
            app = make(folder, "empty" if args.empty else "demo", args.langfuse and stores(args.langfuse), args.send_demo)
            about = "simulated; nothing is kept when it stops"
        print(f"\n  The console: http://127.0.0.1:{port}   ({about})\n", flush=True)
        uvicorn.run(app, host="127.0.0.1", port=port, log_level="warning")
