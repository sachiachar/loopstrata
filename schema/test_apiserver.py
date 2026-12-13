"""The CRDs on a real Kubernetes API server: they install, take the examples, and refuse what they should.

The API server is stricter than the checks in generate.py: it wants structural schemas and compiles
and prices every CEL rule. It and etcd are the test binaries controller-runtime publishes ("envtest");
without them these tests are skipped. They listen on this machine only, on free ports.

  KUBEBUILDER_ASSETS=<folder with etcd, kube-apiserver and kubectl> uv run --no-project \\
    --with pyyaml,jsonschema,cel-python,pytest pytest schema
"""
import json
import os
import secrets
import socket
import subprocess
import time

import pytest

from generate import KINDS, ROOT, rules_of
from test_model import CASES, EXAMPLES, example

ASSETS = os.environ.get("KUBEBUILDER_ASSETS")
pytestmark = pytest.mark.skipif(not ASSETS, reason="KUBEBUILDER_ASSETS isn't set")


RULES = []
for _k in KINDS.values():
    RULES += [m for _, m in _k["root_rules"]]
    _out = []
    rules_of(_k["spec"], "spec", _out)
    RULES += [m for _, _, m in _out]


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


@pytest.fixture(scope="module")
def kubectl(tmp_path_factory):
    d = tmp_path_factory.mktemp("apiserver")
    client, peer, port, token = free_port(), free_port(), free_port(), secrets.token_hex(16)
    subprocess.run(["openssl", "genrsa", "-out", d / "sa.key", "2048"], check=True, capture_output=True)
    subprocess.run(["openssl", "rsa", "-in", d / "sa.key", "-pubout", "-out", d / "sa.pub"], check=True, capture_output=True)
    (d / "tokens.csv").write_text(f"{token},admin,admin,system:masters\n")
    (d / "kubeconfig").write_text(json.dumps({
        "apiVersion": "v1", "kind": "Config", "current-context": "test",
        "clusters": [{"name": "test", "cluster": {"server": f"https://127.0.0.1:{port}", "insecure-skip-tls-verify": True}}],
        "users": [{"name": "test", "user": {"token": token}}],
        "contexts": [{"name": "test", "context": {"cluster": "test", "user": "test"}}]}))

    def run(*args, stdin=None):
        return subprocess.run([f"{ASSETS}/kubectl", f"--kubeconfig={d}/kubeconfig", *args], input=stdin, capture_output=True, text=True)

    started = []
    try:
        with open(d / "log", "w") as log:
            started.append(subprocess.Popen([
                f"{ASSETS}/etcd", f"--data-dir={d}/etcd", f"--listen-client-urls=http://127.0.0.1:{client}",
                f"--advertise-client-urls=http://127.0.0.1:{client}", f"--listen-peer-urls=http://127.0.0.1:{peer}",
                f"--initial-advertise-peer-urls=http://127.0.0.1:{peer}", f"--initial-cluster=default=http://127.0.0.1:{peer}",
            ], stdout=log, stderr=log))
            started.append(subprocess.Popen([
                f"{ASSETS}/kube-apiserver", f"--etcd-servers=http://127.0.0.1:{client}", "--bind-address=127.0.0.1",
                f"--secure-port={port}", f"--cert-dir={d}/certs", f"--service-account-key-file={d}/sa.pub",
                f"--service-account-signing-key-file={d}/sa.key", "--service-account-issuer=https://test.example.com",
                f"--token-auth-file={d}/tokens.csv", "--authorization-mode=RBAC", "--service-cluster-ip-range=10.0.0.0/24",
                "--disable-admission-plugins=ServiceAccount",
            ], stdout=log, stderr=log))
        for _ in range(60):
            if run("get", "--raw", "/readyz").returncode == 0:
                break
            time.sleep(1)
        else:
            pytest.fail("the API server didn't start:\n" + (d / "log").read_text()[-2000:])
        yield run
    finally:
        for p in reversed(started):
            p.terminate()
            p.wait(timeout=30)


@pytest.fixture(scope="module")
def installed(kubectl):
    r = kubectl("apply", "--server-side", "-f", os.path.join(ROOT, "crds"))
    assert r.returncode == 0, r.stderr
    r = kubectl("wait", "--for=condition=Established", "crd", "--all", "--timeout=30s")
    assert r.returncode == 0, r.stderr
    assert kubectl("create", "namespace", "acme").returncode == 0
    return kubectl


def test_crds_install(installed):
    pass


# Before the examples are there, so that each bad resource is new.
@pytest.mark.parametrize("kind,name,change,expected", CASES, ids=[f"{c[0]}:{c[3]}" for c in CASES])
def test_rule_rejects(installed, kind, name, change, expected):
    doc = example(kind, name)
    change(doc)
    r = installed("create", "--dry-run=server", "--validate=strict", "-f", "-", stdin=json.dumps(doc))
    assert r.returncode != 0, "accepted"
    if any(expected in m for m in RULES):
        assert expected in r.stderr       # the CEL rule itself refused it
    else:
        assert any(w in r.stderr for w in ("Invalid value", "Required value", "Unsupported value", "unknown field",
                                           "field not declared in schema")), r.stderr


@pytest.mark.parametrize("doc", EXAMPLES, ids=[f"{d['kind']}-{d['metadata']['name']}" for d in EXAMPLES])
def test_example_is_accepted(installed, doc):
    r = installed("apply", "--server-side", "--validate=strict", "-f", "-", stdin=json.dumps(doc))
    assert r.returncode == 0, r.stderr


def hold(name, **spec):
    return json.dumps({"apiVersion": "agent-layer.io/v1alpha1", "kind": "Hold", "metadata": {"name": name, "namespace": "acme"},
                       "spec": {"agent": "task-agent", "reason": "a test", "by": "admin", **spec}})


def test_a_hold_cannot_be_changed(installed):
    assert installed("create", "-f", "-", stdin=hold("fixed")).returncode == 0
    r = installed("apply", "--server-side", "--force-conflicts", "-f", "-", stdin=hold("fixed", agent="first-stage"))
    assert r.returncode != 0 and "a Hold can't be changed" in r.stderr


def test_a_hold_names_who_created_it(installed):
    r = installed("apply", "--server-side", "-f", os.path.join(ROOT, "policies", "holds.yaml"))
    assert r.returncode == 0, r.stderr
    for _ in range(30):      # the API server takes a moment to start enforcing a policy
        r = installed("create", "--dry-run=server", "-f", "-", stdin=hold("forged", by="someone-else"))
        if r.returncode != 0:
            break
        time.sleep(1)
    assert "by` is the user creating it" in r.stderr
    assert installed("create", "--dry-run=server", "-f", "-", stdin=hold("honest")).returncode == 0
