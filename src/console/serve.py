"""Run the console on this machine, against a simulated platform:  uv run src/console/serve.py [--empty] [--port 8700]

--langfuse FILE reads traces from a real Langfuse (server v4) instead of making them up. The file says where each Org's project is:

    acme: { url: "https://langfuse.example.net", public-key: pk-lf-…, secret-key: sk-lf-… }

--send-demo also sends the demo's made-up traces there, as agents would. Never use it with a project that's in use.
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
    return {org: Langfuse(s["url"], s) for org, s in yaml.safe_load(open(file)).items()}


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


if __name__ == "__main__":
    import uvicorn
    ap = argparse.ArgumentParser(description="The loopstrata console, against a simulated platform.")
    ap.add_argument("--port", type=int, default=8700)
    ap.add_argument("--empty", action="store_true", help="start with nothing set up, instead of the demo")
    ap.add_argument("--langfuse", metavar="FILE", help="read traces from Langfuse: a file with each Org's url, public-key and secret-key")
    ap.add_argument("--send-demo", action="store_true", help="with --langfuse: send the demo's made-up traces there too")
    args = ap.parse_args()
    if args.send_demo and not args.langfuse:
        ap.error("--send-demo needs --langfuse")
    port = args.port
    with tempfile.TemporaryDirectory(prefix="loopstrata-console-") as folder:
        app = make(folder, "empty" if args.empty else "demo", args.langfuse and stores(args.langfuse), args.send_demo)
        print(f"\n  The console: http://127.0.0.1:{port}   (simulated; nothing is kept when it stops)\n", flush=True)
        uvicorn.run(app, host="127.0.0.1", port=port, log_level="warning")
