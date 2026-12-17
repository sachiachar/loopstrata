"""A stand-in for `kubectl`, `kubectl-ate`, the test broker and `crane`, under whose names it's started: enough to run broker-tests.sh and questions.sh.

It shows that the scripts work, and nothing about Substrate. What FAKE says changes what it plays: words such as wakes, cuts, refuses.
"""
import json
import os
import pathlib
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

KEPT = pathlib.Path(os.environ["LOOPSTRATA_CLUSTER_DIR"]) / "fake.json"
PLAYS = os.environ.get("FAKE", "").split()
RECORD = "LogRecord #0\nEventName: ate.actor.{}\nBody: Str(x)\nAttributes:\n     -> ate.atespace: Str(broker-test)\n     -> ate.actor.name: Str({})\n"


def load():
    return json.loads(KEPT.read_text()) if KEPT.exists() else {"actors": {}, "templates": {}, "ports": {}, "policies": {}, "log": []}


def save(d):
    new = KEPT.with_suffix(f".{os.getpid()}")
    new.write_text(json.dumps(d))
    new.replace(KEPT)


def turn(d, name, state, why):
    d["actors"][name] = state
    d["log"].append({"time": "2026-12-16T12:00:00Z", "msg": "Actor state changed", "ate.actor.name": name, "ate.actor.operation.name": why, "ate.actor.state": state})
    running = [a for a, s in d["actors"].items() if s == "ACTOR_STATE_RUNNING"]
    assert len(running) <= 2, f"two workers, and {running} are running"


def ate(args):
    d = load()
    actor = lambda n: {"metadata": {"name": n, "atespace": "broker-test"}, "status": {"state": d["actors"][n], "assignedNode": "node-1"}}
    match args:
        case ["get", "actors", *_]:
            print(json.dumps({"actors": [actor(a) for a in d["actors"]]}))
        case ["get", "actor", n, *_]:
            print(json.dumps(actor(n)))
        case ["get", "actor-template", n, *_]:
            assert n in d["templates"]
            golden = {"errorMessage": "made to fail"} if "no-golden" in PLAYS else {"goldenTag": {"name": "tag"}}
            print(json.dumps({"metadata": {"name": n}, "status": {"goldenSnapshotStatus": golden}}))
        case ["get", "egress-policy", n, *_]:
            # As the real one: an actor without a policy is no error.
            assert n in d["actors"]
            print(json.dumps(d["policies"][n]) if n in d["policies"] else f'actor "{n}" in atespace "broker-test" has no egress policy')
        case ["create", "actor", n, "-a", "broker-test", "--template", t]:
            d["ports"][n] = d["templates"][t]
            turn(d, n, "ACTOR_STATE_SUSPENDED", "create")
        case ["create", "actor-template", "-f", "-"]:
            import yaml
            new = yaml.safe_load(sys.stdin)
            agent, = new["containers"]
            port = agent["wakeupProbe"]["httpGet"]["port"]
            assert agent["args"] == (["agent"] if port == 80 else ["agent", "-listen", f":{port}"])
            d["templates"][new["metadata"]["name"]] = port
        case ["create" | "update", "egress-policy", n, "-a", _, "-f", path]:
            import yaml
            rules = yaml.safe_load(pathlib.Path(path).read_text())["rules"]
            hosts = [h for r in rules for h in next(iter(r.values()))["hostnames"]]
            # Substrate would take it, and then the sandbox couldn't look the name up.
            assert all(f"{h}.cluster.local" in hosts for h in hosts if h.endswith(".svc")), f"no .cluster.local name for one of {hosts}"
            d["policies"][n] = {"metadata": {"name": "default", "version": "1"}, "rules": rules}
        case ["resume", "actor", n, *_]:
            assert n in d["policies"], f"{n} has no egress policy, so it could look up no name"
            turn(d, n, "ACTOR_STATE_RUNNING", "resume")
        case ["suspend", "actor", n, *_]:
            turn(d, n, "ACTOR_STATE_SUSPENDED", "suspend")
        case ["delete", "actor", n, *_]:
            assert d["actors"].pop(n) == "ACTOR_STATE_SUSPENDED"
            d["policies"].pop(n)
        case ["proxy", "actor", n, ports, *_]:
            serve(n, *map(int, ports.split(":")))
        case ["get", "atespace" | "atespaces", *_] | ["delete", *_]:
            pass
        case _:
            sys.exit(f"the stand-in doesn't know: {args}")
    save(d)


def serve(name, port, its_port):
    class Sandbox(BaseHTTPRequestHandler):
        def do_GET(self):
            url, d = urlparse(self.path), load()
            ask = {k: v[0] for k, v in parse_qs(url.query).items()}
            if d["actors"][name] != "ACTOR_STATE_RUNNING":
                if url.path == "/healthz" and "no-reply" in PLAYS:
                    return
                if url.path == "/healthz" and "wakes" not in PLAYS:
                    return self.send_error(503)
                turn(d, name, "ACTOR_STATE_RUNNING", "resume")
                save(d)
            away = name == "two" and "two-is-away" in PLAYS or url.path == "/healthz" and "never-healthy" in PLAYS
            away = away or its_port != d["ports"][name] and "any-port" not in PLAYS or its_port != 80 and "only-80" in PLAYS
            self.send_response(503 if away else 200)
            self.end_headers()
            if away:                                                               # as Envoy says it. `load` still gets to its point where a replica stops
                self.wfile.write(b"Now stop one of the broker's replicas\nno healthy upstream")
                return
            say = lambda *lines: (self.wfile.write(("\n".join(lines) + "\n").encode()), self.wfile.flush())
            reaches = lambda: any(next(iter(r.values()))["hostnames"][0].startswith("broker.") for r in load()["policies"][name]["rules"])
            if url.path == "/proof" and "breaks" in PLAYS:
                return
            if url.path == "/proof":
                if "never-applied" in PLAYS:
                    reaches = lambda: True
                good = ask["me"] == f"broker-test/{name}" and reaches() and "refuses" not in PLAYS
                ran = 6 + ("otherid" in ask) + ("expired" in ask) + 2 * ("id" in ask)            # as agent.go counts them
                say(*(["PASS  the placeholder gets my own name", "", f"PASSED: {ran}"] if good else ["FAIL  the placeholder gets my own name: saw 403", "", "FAILED: 1 of 1"]))
            elif url.path == "/streams":
                say("PASS  a model's answer: the first event comes at once", "PASS  a tool call over MCP: the first event comes at once")
                if ask["silence"] == "90s":
                    time.sleep(4)
                    if "breaks" in PLAYS and not reaches():
                        return
                say(*(["FAIL  a model's answer: the last event", "FAIL  a tool call over MCP: the last event", "", "FAILED: 2 of 4"] if "always-cuts" in PLAYS or "cuts" in PLAYS and not reaches() else
                      ["PASS  a model's answer: the last event", "PASS  a tool call over MCP: the last event", "", "PASSED: 4"]))
            elif url.path == "/load":
                say("PASS  1000 streams open", "", "Now stop one of the broker's replicas. Watching for 1m0s ...")
                time.sleep(3)
                say("PASS  calls go on", "", "PASSED: 4" if "fewer-checks" in PLAYS else "PASSED: 5")

        def log_message(self, *_):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", port), Sandbox)
    print(f"Proxying 127.0.0.1:{port} -> broker-test/{name}:{its_port}", file=sys.stderr, flush=True)
    server.serve_forever()


def kubectl(args):
    match args:
        case ["version", "--client", *_]:
            print(json.dumps({"clientVersion": {"major": "1", "minor": "37"}}))
        case ["version", *_]:
            print(json.dumps({"serverVersion": {"gitVersion": "v1.37.1"}}))
        case ["get", "nodes", *_]:
            print(json.dumps({"items": [{"status": {"nodeInfo": {"kernelVersion": "6.12", "containerRuntimeVersion": "containerd://2"}}}]}))
        case ["-n", "ate-system", "logs", *_]:
            print("not json", *map(json.dumps, load()["log"]), sep="\n")
        case ["-n", "otel-system", "logs", *how]:
            assert "-f" in how, "Kubernetes cuts this log, so what is read later can be missing"
            sent = [] if "no-collector" in PLAYS else [("state_changed", "one")] if "silent" in PLAYS else [("usage_sampled", "one"), ("usage_sampled", "two"), ("usage_sampled", "one"), ("state_changed", "one")]
            print(*(RECORD.format(*r) for r in sent))
        case ["-n", "broker-test-workers", "logs", *_]:
            print(json.dumps({"msg": "Actor usage sampled", "ate.actor.name": "two" if "not-written" in PLAYS else "one", "ate.stats.memory.usage": 1}))
        case ["-n", "broker-test", "get", "pods", *_]:
            print("pod/broker-1\npod/broker-2")
        case ["apply", *_, "-"]:
            with open(KEPT.with_name("applied"), "a") as f:
                f.write(sys.stdin.read() + "\n---\n")
        case ["-n", "broker-test", "get", "deployment", "broker", *_]:             # as it was applied
            import yaml
            print(json.dumps(next(d for d in yaml.safe_load_all(KEPT.with_name("applied").read_text()) if d and d["kind"] == "Deployment" and d["metadata"]["name"] == "broker")))
        case ["-n", "broker-test", "get", "service", "broker-tls", *_]:
            print("10.128.1.2", end="")
        case ["-n", "broker-test", "run", *_]:
            print("10.128.1.2" if "named" in PLAYS else "203.0.113.5", "broker.example.net  broker.example.net")
        case ["-n", "broker-test", "delete", *_] if "no-delete" in PLAYS:
            sys.exit("made to fail")
        case ["-n", "broker-test", "create" | "delete", *_] | ["-n", _, "rollout", *_]:
            pass
        case _:
            sys.exit(f"the stand-in doesn't know: {args}")


me, args = pathlib.Path(sys.argv[0]).name, sys.argv[1:]
if args and args[0] == "--kubeconfig":
    args = args[2:]
if me == "kubectl":
    kubectl(args)
elif me == "kubectl-ate":
    ate(args)
elif me == "crane":
    print("sha256:" + "0" * 64)
elif me == "broker-test" and args[0] == "seal":
    if "no-seal" in PLAYS or not pathlib.Path(args[args.index("-public") + 1]).exists():
        sys.exit("no such key")
    print("sealed")
elif me == "broker-test" and args[0] == "keys":
    for which in ("-private", "-public"):
        with open(args[args.index(which) + 1], "x") as f:                           # as the real one: never over a key that's there
            f.write("made up")
