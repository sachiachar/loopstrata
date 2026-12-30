"""The script that makes the key of an Org's Langfuse. kubectl is a stand-in here, which keeps Secrets in a folder. tests/schema/test_apiserver.py runs it on a real API server."""
import base64
import json
import os
import subprocess
import sys

import pytest

ROOT = os.path.join(os.path.dirname(__file__), "..", "..")
SCRIPT = os.path.join(ROOT, "src/controller/drivers/traces/langfuse/new-key.sh")
UID = "816f80cd-571f-4fa3-8a27-9d4c5722738c"
KUBECTL = f"""#!{sys.executable}
import json, os, pathlib, re, sys
at, args = pathlib.Path(os.environ["CLUSTER"]), sys.argv[1:]
with open(at / "calls", "a") as f:
    f.write(json.dumps(args) + "\\n")
if args[:2] == ["get", "orgs.loopstrata.org"]:
    sys.exit(print("{UID}", end="") if args[2] == "acme" else "NotFound")
if args[0] == "-n":
    secret = at / args[1] / args[4]
    if "--ignore-not-found" in args:
        print("secret/" + args[4] if secret.exists() else "", end="")
    else:
        print(json.loads(secret.read_text())["data"].get(re.search(r"data[.](\\w+)", args[-1])[1], ""), end="")
    sys.exit()
assert args[0] == "create", args
new = json.load(sys.stdin)
where = at / new["metadata"]["namespace"]
if (where / new["metadata"]["name"]).exists() or (where / "forbidden").exists():
    sys.exit("AlreadyExists, or Forbidden")
if "--dry-run=server" not in args:
    if (where / "breaks").exists():
        sys.exit("no answer")
    (where / new["metadata"]["name"]).write_text(json.dumps(new))
"""


@pytest.fixture
def cluster(tmp_path):
    for d in ("bin", "langfuse-acme", "loopstrata-system"):
        (tmp_path / d).mkdir()
    (tmp_path / "bin/kubectl").write_text(KUBECTL)
    (tmp_path / "bin/kubectl").chmod(0o755)
    return tmp_path


def run(cluster, shell=("sh",), **change):
    options = {"org": "acme", "namespace": "langfuse-acme", "url": "https://traces.acme.example.net/base", "check-url": "http://langfuse-web.langfuse-acme.svc:3000"} | {
        k.replace("_", "-"): v for k, v in change.items()}
    r = subprocess.run([*shell, SCRIPT, *(x for k, v in options.items() if v is not None for x in (f"--{k}", v))], capture_output=True, text=True,
                       env={"PATH": f"{cluster}/bin:{os.environ['PATH']}", "CLUSTER": str(cluster)})
    # Whatever happens, nobody sees a key: not on the screen, and not in the arguments of a program.
    shown = r.stdout + r.stderr + (cluster / "calls").read_text() if (cluster / "calls").exists() else r.stdout + r.stderr
    for text in ["pk-lf-", "sk-lf-", *(v for s in secrets(cluster).values() for k, v in s["data"].items() if "KEY" in k or "key" in k)]:
        assert text not in shown
    return r


def secrets(cluster):
    return {f"{p.parent.name}/{p.name}": json.loads(p.read_text()) for d in ("langfuse-acme", "loopstrata-system") for p in (cluster / d).iterdir() if p.name not in ("forbidden", "breaks")}


def values(secret):
    return {k: base64.b64decode(v).decode() for k, v in secret["data"].items()}


def test_both_secrets_have_the_same_key(cluster):
    r = run(cluster)
    assert r.returncode == 0, r.stderr
    made = secrets(cluster)
    assert set(made) == {"langfuse-acme/langfuse-init", "loopstrata-system/traces-acme"}
    ours, theirs = made["loopstrata-system/traces-acme"], values(made["langfuse-acme/langfuse-init"])
    assert ours["metadata"]["annotations"] == {"loopstrata.org/hosts": "traces.acme.example.net,langfuse-web.langfuse-acme.svc"}
    key = values(ours)
    assert theirs == {"LANGFUSE_INIT_ORG_ID": f"acme-{UID}", "LANGFUSE_INIT_PROJECT_ID": f"acme-{UID}",
                      "LANGFUSE_INIT_PROJECT_PUBLIC_KEY": key["public-key"], "LANGFUSE_INIT_PROJECT_SECRET_KEY": key["secret-key"]}
    assert key["public-key"].startswith("pk-lf-") and key["secret-key"].startswith("sk-lf-")
    assert len(key["public-key"]) == len(key["secret-key"]) == 70 and key["public-key"][6:] != key["secret-key"][6:]
    assert "name: traces-acme" in r.stdout and 'checkUrl: "http://langfuse-web.langfuse-acme.svc:3000"' in r.stdout


def test_a_trace_of_the_shell_shows_no_key(cluster):
    assert run(cluster, shell=("sh", "-x")).returncode == 0


def test_it_changes_no_secret(cluster):
    assert run(cluster).returncode == 0
    before = secrets(cluster)
    r = run(cluster)
    assert r.returncode != 0 and "nothing was made" in r.stderr
    # Another name for one only: Langfuse keeps its key, and the controller gets the same.
    assert run(cluster, secret="traces-acme-2").returncode == 0
    after = secrets(cluster)
    assert after.pop("loopstrata-system/traces-acme-2")["data"] == before["loopstrata-system/traces-acme"]["data"]
    assert after == before


def test_a_new_key(cluster):
    assert run(cluster).returncode == 0
    assert run(cluster, secret="traces-acme-2", init_secret="langfuse-init-2").returncode == 0
    made = secrets(cluster)
    assert len(made) == 4
    assert values(made["loopstrata-system/traces-acme"])["secret-key"] != values(made["loopstrata-system/traces-acme-2"])["secret-key"]


def test_a_run_that_stopped_halfway_goes_on(cluster):
    (cluster / "loopstrata-system/breaks").touch()
    r = run(cluster)
    assert r.returncode != 0 and "run this again" in r.stderr
    before = values(secrets(cluster)["langfuse-acme/langfuse-init"])
    (cluster / "loopstrata-system/breaks").unlink()
    assert run(cluster).returncode == 0
    assert values(secrets(cluster)["loopstrata-system/traces-acme"])["secret-key"] == before["LANGFUSE_INIT_PROJECT_SECRET_KEY"]


@pytest.mark.parametrize("where", ["langfuse-acme", "loopstrata-system"])
def test_without_the_right_nothing_is_made(cluster, where):
    (cluster / where / "forbidden").touch()
    r = run(cluster)
    assert r.returncode != 0 and "nothing was made" in r.stderr and secrets(cluster) == {}


@pytest.mark.parametrize("change,says", [
    ({"org": "globex"}, "Apply it first"),
    ({"org": None}, "give --org"),
    ({"url": None}, "give --org"),
    ({"org": 'a"b'}, "can't be a name"),
    ({"secret": "A b"}, "can't be a name"),
    ({"namespace": "-x"}, "can't be a name"),
    ({"url": "traces.example.net"}, "isn't an address"),
    ({"url": "https://user:pass@traces.example.net"}, "has a user in it"),
    ({"url": "https://*.example.net"}, "no host name"),
    ({"url": "https://[::1]:3000"}, "no host name"),
    ({"check_url": "https://TRACES.acme.example.net.:8443/x"}, "the same host"),
    ({"other": "x"}, "no option --other"),
])
def test_what_it_refuses(cluster, change, says):
    r = run(cluster, **change)
    assert r.returncode != 0 and says in r.stderr and secrets(cluster) == {}


def test_the_key_of_another_project(cluster):
    assert run(cluster).returncode == 0
    at = cluster / "langfuse-acme/langfuse-init"
    other = json.loads(at.read_text())
    other["data"]["LANGFUSE_INIT_PROJECT_ID"] = base64.b64encode(b"globex-1").decode()
    at.write_text(json.dumps(other))
    r = run(cluster, secret="another")
    assert r.returncode != 0 and "another project" in r.stderr and len(secrets(cluster)) == 2
