"""The CRDs on a real Kubernetes API server: they install, take the examples, and refuse what they should.

The API server is stricter than the checks in checks.py: it wants structural schemas and compiles
and prices every CEL rule. It and etcd are the test binaries controller-runtime publishes ("envtest");
without them these tests are skipped. They listen on this machine only, on free ports.

  KUBEBUILDER_ASSETS=<folder with etcd, kube-apiserver and kubectl> uv run pytest tests/schema
"""
import json
import os
import secrets
import socket
import subprocess
import time

import pytest

from cases import HASHED
from checks import KINDS, revision_hash
from generate import ROOT, rules_of
from test_model import CASES, EXAMPLES, WHERE, example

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

    run.command = f"{ASSETS}/kubectl --kubeconfig={d}/kubeconfig"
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


@pytest.mark.parametrize("spec", HASHED, ids=[str(i) for i in range(len(HASHED))])
def test_a_hash_is_the_same_from_the_api_server(installed, spec):
    """It changes how a number is written, and the hash is for what it means."""
    r = installed("create", "--dry-run=server", "--validate=strict", "-o", "json", "-f", "-", stdin=json.dumps({
        "apiVersion": "loopstrata.org/v1alpha1", "kind": "Agent", "metadata": {"name": "hashed", "namespace": "acme"}, "spec": spec}))
    assert r.returncode == 0, r.stderr
    assert revision_hash(json.loads(r.stdout)["spec"]) == revision_hash(spec)


@pytest.fixture(scope="module")
def reached(installed):
    doc = example("Agent", "service-agent")
    doc["metadata"]["name"] = "reached"
    assert installed("create", "-f", "-", stdin=json.dumps(doc)).returncode == 0

    def write(revisions):
        return installed("patch", "agent", "reached", "-n", "acme", "--subresource=status", "--type=merge", "-p", json.dumps({"status": {"revisions": revisions}}))
    return write


# The local checks don't see that a name is there twice, in this list or another. The API server does.
@pytest.mark.parametrize("where,accepted", [*WHERE, ({"sandboxes": ["a--v1-a1b2c3", "a--v1-a1b2c3"]}, False)])
def test_where_a_revision_is_reached(reached, installed, where, accepted):
    for revision in ("current", "candidate"):
        reached({revision: None})
        r = reached({revision: {"number": 1, **where}})
        assert (r.returncode == 0) == accepted, r.stderr
        if accepted:
            kept = json.loads(installed("get", "agent", "reached", "-n", "acme", "-o", "json").stdout)["status"]["revisions"][revision]
            assert kept == {"number": 1, **where}
        else:
            assert f"status.revisions.{revision}" in r.stderr


def hold(name, **spec):
    return json.dumps({"apiVersion": "loopstrata.org/v1alpha1", "kind": "Hold", "metadata": {"name": name, "namespace": "acme"},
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


CONTROLLER = "system:serviceaccount:loopstrata-system:controller"
OWNER = "loopstrata.org/owner"


@pytest.fixture(scope="module")
def guarded(installed):
    """An API server with policies/controller.yaml. The controller may do everything here, so what's refused is refused by the policies."""
    def run(*args, doc=None, by=None):
        return installed(*args, *([f"--as={by}"] if by else []), stdin=json.dumps(doc) if doc else None)

    def ok(*args, **kw):
        r = run(*args, **kw)
        assert r.returncode == 0, r.stderr

    ok("create", "clusterrolebinding", "test-controller", "--clusterrole=cluster-admin", f"--user={CONTROLLER}")
    ok("create", "namespace", "a-team")
    ok("create", "-f", "-", doc=secret("theirs", "a-team"))
    ok("apply", "--server-side", "-f", os.path.join(ROOT, "policies", "controller.yaml"))
    # Each policy starts at its own moment, so wait until every one refuses something.
    refused = [(("label", "namespace", "a-team", "loopstrata.org/org=a-team"), {}),
               (("create", "-f", "-"), {"doc": secret("forged", "a-team", owner="x")}),
               (("create", "-f", "-"), {"doc": binding("a-team"), "by": CONTROLLER}),
               (("patch", "model", "waiting", "--subresource=status", "--type=merge", "-p", '{"status": {"observedGeneration": 1}}'), {})]
    ok("create", "-f", "-", doc={"apiVersion": "loopstrata.org/v1alpha1", "kind": "Model", "metadata": {"name": "waiting"}, "spec": {"provider": "x"}})
    for args, kw in refused:
        for _ in range(30):
            if run(*args, "--dry-run=server", **kw).returncode != 0:
                break
            time.sleep(1)
        else:
            pytest.fail(f"accepted: {args}")
    ok("create", "-f", "-", doc=namespace("birch"), by=CONTROLLER)
    return run


def namespace(name, org=None, owner="3f9c21ab"):
    return {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": name, "labels": {"loopstrata.org/org": org or name, **({OWNER: owner} if owner else {})}}}


def secret(name, ns, owner=None):
    return {"apiVersion": "v1", "kind": "Secret", "metadata": {"name": name, "namespace": ns, "labels": {OWNER: owner} if owner else {}}, "stringData": {"a": "b"}}


def binding(ns, role="loopstrata-org", **subject):
    return {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": {"name": "loopstrata", "namespace": ns},
            "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": role},
            "subjects": [{"kind": "ServiceAccount", "name": "controller", "namespace": "loopstrata-system", **subject}]}


def refuses(r, message):
    assert r.returncode != 0, "accepted"
    assert message in r.stderr


def test_only_the_controller_writes_status(guarded):
    patch = ("patch", "model", "waiting", "--subresource=status", "--type=merge", "-p", '{"status": {"observedGeneration": 1}}')
    refuses(guarded(*patch), "only the controller writes status")
    assert guarded(*patch, by=CONTROLLER).returncode == 0
    # A status in the resource itself is dropped, so it's no way round.
    assert guarded("patch", "model", "waiting", "--type=merge", "-p", '{"status": {"observedGeneration": 7}}').returncode == 0
    assert guarded("get", "model", "waiting", "-o", "jsonpath={.status.observedGeneration}").stdout == "1"


@pytest.mark.parametrize("doc,by,message", [
    (namespace("cedar"), None, "only the controller creates an Org's namespace"),
    (namespace("cedar", org="other"), CONTROLLER, "labelled with the Org's name and uid"),
    (namespace("cedar", owner=None), CONTROLLER, "labelled with the Org's name and uid"),
])
def test_an_orgs_namespace_is_made_by_the_controller(guarded, doc, by, message):
    refuses(guarded("create", "--dry-run=server", "-f", "-", doc=doc, by=by), message)


@pytest.mark.parametrize("by", [None, CONTROLLER])
@pytest.mark.parametrize("name,label", [("kube-system", "loopstrata.org/org=kube-system"), ("birch", "loopstrata.org/org=other"), ("birch", "loopstrata.org/org-"),
                                        ("birch", OWNER + "=other"), ("birch", OWNER + "-")])
def test_a_namespace_cannot_become_an_orgs_or_stop_being_one(guarded, by, name, label):
    refuses(guarded("label", "--overwrite", "namespace", name, label, by=by), "can't be added, changed or removed")


@pytest.mark.parametrize("subresource", ["status", "finalize"])
@pytest.mark.parametrize("name,labels", [("kube-system", {"loopstrata.org/org": "kube-system", OWNER: "x"}), ("birch", {OWNER: "other"}), ("birch", {})])
def test_a_namespaces_subresources_are_no_way_round(guarded, subresource, name, labels):
    there = json.loads(guarded("get", "namespace", name, "-o", "json").stdout)
    write = ("replace", "--raw", f"/api/v1/namespaces/{name}/{subresource}?dryRun=All", "-f", "-")
    assert guarded(*write, doc=there).returncode == 0      # Kubernetes' own controller writes these, and changes no label
    there["metadata"]["labels"] = labels
    refuses(guarded(*write, doc=there), "can't be added, changed or removed")


def test_the_controller_changes_only_orgs_namespaces(guarded):
    refuses(guarded("label", "namespace", "a-team", "x=y", by=CONTROLLER), "changes only an Org's namespace")
    refuses(guarded("delete", "namespace", "a-team", "--dry-run=server", by=CONTROLLER), "changes only an Org's namespace")
    assert guarded("label", "namespace", "birch", "x=y", by=CONTROLLER).returncode == 0
    assert guarded("delete", "namespace", "birch", "--dry-run=server", by=CONTROLLER).returncode == 0
    assert guarded("label", "namespace", "a-team", "x=y").returncode == 0      # others' namespaces are as they were
    assert guarded("create", "namespace", "another", "--dry-run=server").returncode == 0


@pytest.mark.parametrize("doc,message", [
    (binding("a-team"), "only in an Org's namespace"),
    (binding("birch", role="cluster-admin"), "only the ClusterRole loopstrata-org"),
    (binding("birch", name="other"), "only to itself"),
    (binding("birch", namespace="birch"), "only to itself"),
])
def test_the_controller_gives_rights_only_to_itself(guarded, doc, message):
    refuses(guarded("create", "--dry-run=server", "-f", "-", doc=doc, by=CONTROLLER), message)


def test_the_controller_may_bind_its_role_and_others_bind_theirs(guarded):
    assert guarded("create", "--dry-run=server", "-f", "-", doc=binding("birch"), by=CONTROLLER).returncode == 0
    assert guarded("create", "--dry-run=server", "-f", "-", doc=binding("a-team", role="view", name="other")).returncode == 0


def test_the_controller_changes_only_its_own_secrets(guarded):
    refuses(guarded("label", "secret", "theirs", "-n", "a-team", "x=y", by=CONTROLLER), "changes only the Secrets it made")
    refuses(guarded("label", "secret", "theirs", "-n", "a-team", OWNER + "=x", by=CONTROLLER), "changes only the Secrets it made")
    refuses(guarded("delete", "secret", "theirs", "-n", "a-team", by=CONTROLLER), "changes only the Secrets it made")
    refuses(guarded("create", "-f", "-", doc=secret("unmarked", "birch"), by=CONTROLLER), "labels each Secret it makes")
    assert guarded("create", "-f", "-", doc=secret("my-agent-client", "birch", owner="1"), by=CONTROLLER).returncode == 0
    assert guarded("label", "--overwrite", "secret", "my-agent-client", "-n", "birch", OWNER + "=2", by=CONTROLLER).returncode == 0
    refuses(guarded("label", "secret", "my-agent-client", "-n", "birch", OWNER + "-", by=CONTROLLER), "keeps the label")
    refuses(guarded("label", "secret", "my-agent-client", "-n", "birch", OWNER + "-"), "only the controller sets the label")
    assert guarded("delete", "secret", "my-agent-client", "-n", "birch", by=CONTROLLER).returncode == 0


def test_nobody_else_marks_a_secret_as_the_controllers(guarded):
    refuses(guarded("create", "-f", "-", doc=secret("planted-client", "a-team", owner="x")), "nobody else uses that label")
    refuses(guarded("label", "secret", "theirs", "-n", "a-team", OWNER + "=x"), "only the controller sets the label")
    assert guarded("label", "secret", "theirs", "-n", "a-team", "x=y").returncode == 0


HOSTS = "loopstrata.org/hosts"
ORG = "loopstrata.org/org"


def test_where_a_secret_may_be_sent_cannot_be_changed(guarded):
    doc = secret("bound", "a-team")
    doc["metadata"]["annotations"] = {HOSTS: "auth.example.net"}
    assert guarded("create", "-f", "-", doc=doc).returncode == 0
    for change in (HOSTS + "=evil.example.com", HOSTS + "-"):
        refuses(guarded("annotate", "--overwrite", "secret", "bound", "-n", "a-team", change), "can't be changed")
    refuses(guarded("annotate", "secret", "theirs", "-n", "a-team", HOSTS + "=evil.example.com"), "can't be changed")      # nor added later
    assert guarded("annotate", "secret", "bound", "-n", "a-team", "x=y").returncode == 0
    own = secret("own-client", "birch", owner="1")                                # the controller's own follow the provider's address
    assert guarded("create", "-f", "-", doc=own, by=CONTROLLER).returncode == 0
    assert guarded("annotate", "secret", "own-client", "-n", "birch", HOSTS + "=auth.example.net", by=CONTROLLER).returncode == 0


PROVIDER = {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "k8s-credential-provider", "namespace": "ate-system"},
            "spec": {"selector": {"matchLabels": {"app": "x"}}, "template": {"metadata": {"labels": {"app": "x"}, "annotations": {"someone": "else"}},
                                                                             "spec": {"containers": [{"name": "x", "image": "x"}]}}}}


@pytest.fixture(scope="module")
def restarting(guarded):
    """With policies/controller-substrate.yaml too, and a Deployment in the place of Substrate's credential provider."""
    assert guarded("create", "namespace", "ate-system").returncode == 0
    assert guarded("apply", "--server-side", "-f", os.path.join(ROOT, "policies", "controller-substrate.yaml")).returncode == 0
    assert guarded("create", "-f", "-", doc=PROVIDER).returncode == 0

    def patch(change, by=CONTROLLER):
        return guarded("patch", "deployment", "k8s-credential-provider", "-n", "ate-system", "--type=merge", "--dry-run=server", "-p", json.dumps({"spec": change}), by=by)
    for _ in range(30):
        if patch({"paused": True}).returncode != 0:
            return patch
        time.sleep(1)
    pytest.fail("the policy doesn't refuse")


def annotated(**annotations):
    return {"template": {"metadata": {"annotations": {k.replace("_", "/"): v for k, v in annotations.items()}}}}


# The controller may do everything here, so the policy alone refuses. src/controller/drivers/sandboxes/substrate has more cases, with its real rights.
@pytest.mark.parametrize("change,message", [
    ({"template": {"spec": {"containers": [{"name": "x", "image": "evil"}]}}}, "changes nothing of a Deployment but the annotation that restarts it"),
    ({"template": {"metadata": {"finalizers": ["example.net/stay"]}}}, "changes nothing of a Deployment but the annotation that restarts it"),
    ({"replicas": 0}, "changes nothing of a Deployment but the annotation that restarts it"),
    (annotated(x="y"), "changes no annotation but loopstrata.org/list"),
    (annotated(someone="new"), "changes no annotation but loopstrata.org/list"),
    (annotated(someone=None), "changes no annotation but loopstrata.org/list"),
])
def test_the_controller_only_restarts_the_credential_provider(restarting, change, message):
    refuses(restarting(change), message)
    assert restarting(change, by=None).returncode == 0      # others change it as before


def test_the_controller_may_restart_it_and_makes_no_deployment(restarting, guarded):
    assert restarting(annotated(**{"loopstrata.org_list": "x"})).returncode == 0
    another = {**PROVIDER, "metadata": {"name": "another", "namespace": "ate-system"}}
    refuses(guarded("create", "--dry-run=server", "-f", "-", doc=another, by=CONTROLLER), "the controller makes no Deployment")
    assert guarded("create", "--dry-run=server", "-f", "-", doc=another).returncode == 0


def test_which_org_may_use_a_secret_cannot_be_changed(guarded):
    doc = secret("acmes", "a-team")
    doc["metadata"]["annotations"] = {ORG: "acme"}
    assert guarded("create", "-f", "-", doc=doc).returncode == 0
    for change in (ORG + "=globex", ORG + "-"):
        refuses(guarded("annotate", "--overwrite", "secret", "acmes", "-n", "a-team", change), "which Org may use a Secret can't be changed")
    refuses(guarded("annotate", "secret", "theirs", "-n", "a-team", ORG + "=acme"), "which Org may use a Secret can't be changed")      # nor added later
    assert guarded("annotate", "secret", "acmes", "-n", "a-team", "x=y").returncode == 0


@pytest.fixture(scope="module")
def platform_admin(guarded):
    """Someone with policies/platform-admin.yaml and no other right."""
    for args in (("create", "namespace", "loopstrata-system"), ("apply", "--server-side", "-f", os.path.join(ROOT, "policies", "platform-admin.yaml")),
                 ("create", "rolebinding", "admins", "-n", "loopstrata-system", "--role=loopstrata-platform-admin", "--user=priya")):
        r = guarded(*args)
        assert r.returncode == 0, r.stderr
    return lambda *args, **kw: guarded(*args, "-n", "loopstrata-system", by="priya", **kw)


def test_a_platform_admin_can_make_a_secret_and_never_see_one(guarded, platform_admin):
    made = secret("login", "loopstrata-system")
    made["metadata"]["annotations"] = {HOSTS: "auth.example.net"}
    assert platform_admin("create", "-f", "-", doc=made).returncode == 0
    for args, doc in [(("get", "secret", "login"), None), (("get", "secrets"), None), (("create", "-f", "-"), made),
                      (("apply", "--server-side", "-o", "json", "-f", "-"), {**made, "stringData": {}}),
                      (("delete", "--raw", "/api/v1/namespaces/loopstrata-system/secrets/login", "-f", "-"), {"apiVersion": "v1", "kind": "DeleteOptions", "propagationPolicy": "Foreground"})]:
        r = guarded(*args, *([] if "--raw" in args else ["-n", "loopstrata-system"]), doc=doc, by="priya")
        assert r.returncode != 0 and "Yg==" not in r.stdout + r.stderr, args      # "b", as the API server writes it


def test_a_platform_admin_makes_an_orgs_key_and_cannot_give_it_to_another(guarded, platform_admin):
    made = secret("acme-search-1", "loopstrata-system")
    made["metadata"]["annotations"] = {HOSTS: "mcp.example.com", ORG: "acme"}
    assert platform_admin("create", "-f", "-", doc=made).returncode == 0
    assert platform_admin("annotate", "--overwrite", "secret", "acme-search-1", ORG + "=globex").returncode != 0


@pytest.mark.parametrize("verb,what", [
    *((v, "secrets") for v in ("get", "list", "watch", "update", "patch", "delete", "deletecollection")),
    *(("create", w) for w in ("pods", "pods/exec", "pods/attach", "pods/portforward", "serviceaccounts/token", "deployments.apps", "jobs.batch", "configmaps", "rolebindings.rbac.authorization.k8s.io")),
    ("update", "pods/ephemeralcontainers"), ("patch", "deployments.apps"), ("update", "configmaps"), ("patch", "configmaps"), ("impersonate", "serviceaccounts"),
])
def test_a_platform_admin_has_no_way_round(platform_admin, verb, what):
    assert platform_admin("auth", "can-i", verb, what).stdout.strip() == "no"


def test_the_consoles_command_makes_a_secret_with_its_hosts(guarded, platform_admin, tmp_path):
    (tmp_path / "api-key").write_text("b")
    r = guarded("create", "secret", "generic", "from-console", f"--from-file={tmp_path}/api-key", "-n", "loopstrata-system", "--dry-run=client", "-o", "yaml")
    r = subprocess.run([f"{ASSETS}/kubectl", "annotate", "--local", "-f", "-", HOSTS + "=api.example.com,ai.example.net", "-o", "json"], input=r.stdout, capture_output=True, text=True)
    assert r.returncode == 0, r.stderr
    assert platform_admin("create", "-f", "-", doc=json.loads(r.stdout)).returncode == 0
    assert json.loads(guarded("get", "secret", "from-console", "-n", "loopstrata-system", "-o", "json").stdout)["metadata"]["annotations"][HOSTS] == "api.example.com,ai.example.net"


ARGO_CD = "system:serviceaccount:argocd:argocd-application-controller"


@pytest.fixture(scope="module")
def holders(guarded):
    """People with rights on Holds: a team that may create and delete them, and a security owner, sam, who may release them too."""
    def ok(*args, **kw):
        r = guarded(*args, **kw)
        assert r.returncode == 0, r.stderr

    ok("apply", "--server-side", "-f", os.path.join(ROOT, "policies", "holds.yaml"))
    for ns in ("birch", "acme"):
        for name, verbs in (("team", "get,list,create,delete,deletecollection,patch,update"), ("owner", "get,delete,release")):
            if (ns, name) != ("acme", "owner"):          # sam is the security owner of birch only
                ok("create", "-f", "-", doc={"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": {"name": name, "namespace": ns},
                                           "rules": [{"apiGroups": ["loopstrata.org"], "resources": ["holds"], "verbs": verbs.split(",")}]})
    for ns, role, users in (("birch", "team", ("ana", "ben")), ("birch", "owner", ("sam",)), ("acme", "team", ("ana", "ben", "sam"))):
        ok("create", "rolebinding", role, "-n", ns, f"--role={role}", *(f"--user={u}" for u in users))
    ok("create", "-f", "-", doc=held("waiting", "birch", "ana"), by="ana")
    for _ in range(30):      # the API server takes a moment to start enforcing a policy
        if guarded("delete", "hold", "waiting", "-n", "birch", "--dry-run=server", by="ben").returncode != 0:
            return guarded
        time.sleep(1)
    pytest.fail("accepted: deleting another's Hold")


def held(name, ns, by):
    return {**json.loads(hold(name, by=by)), "metadata": {"name": name, "namespace": ns}}


RELEASE = "only whoever created a Hold deletes it, or someone who may release it"


def test_a_team_cannot_end_anothers_hold(holders):
    assert holders("create", "-f", "-", doc=held("by-ana", "birch", "ana"), by="ana").returncode == 0
    refuses(holders("delete", "hold", "by-ana", "-n", "birch", by="ben"), RELEASE)
    refuses(holders("delete", "--raw", "/apis/loopstrata.org/v1alpha1/namespaces/birch/holds", by="ben"), RELEASE)       # nor all of them at once
    assert holders("get", "hold", "by-ana", "-n", "birch").returncode == 0
    assert holders("delete", "hold", "by-ana", "-n", "birch", by="ana").returncode == 0


def test_a_security_owner_ends_a_hold_in_their_org_only(holders):
    for ns in ("birch", "acme"):
        assert holders("create", "-f", "-", doc=held("to-release", ns, "ana"), by="ana").returncode == 0
    assert holders("delete", "hold", "to-release", "-n", "birch", by="sam").returncode == 0
    refuses(holders("delete", "hold", "to-release", "-n", "acme", by="sam"), RELEASE)


@pytest.fixture(scope="module")
def from_git(guarded):
    """With policies/git.yaml too. Argo CD, the controller and `admin` may all do everything here, so what's refused is refused by the policy."""
    def ok(*args, **kw):
        r = guarded(*args, **kw)
        assert r.returncode == 0, r.stderr

    ok("create", "clusterrolebinding", "test-argocd", "--clusterrole=cluster-admin", f"--user={ARGO_CD}")
    ok("apply", "--server-side", "-f", os.path.join(ROOT, "policies", "git.yaml"))
    for _ in range(30):
        if guarded("create", "--dry-run=server", "-f", "-", doc=a_model("refused")).returncode != 0:
            break
        time.sleep(1)
    else:
        pytest.fail("accepted: a Model that isn't Argo CD's")
    return guarded


def a_model(name, **metadata):
    return {"apiVersion": "loopstrata.org/v1alpha1", "kind": "Model", "metadata": {"name": name, **metadata}, "spec": {"provider": "x"}}


def a_tool(name, ns="birch", **backend):
    return {"apiVersion": "loopstrata.org/v1alpha1", "kind": "Tool", "metadata": {"name": name, "namespace": ns},
            "spec": {"description": "a test", "actsAs": "agent", "backend": backend or {"openapi": {"url": f"http://x.{ns}.svc/x"}}, "operations": {"search": {"effect": "read"}}}}


IN_GIT, PUBLISHED = "only Argo CD changes this: change it in git", "the controller writes only the Tools that a Knowledge or a Memory publishes"
CHANGE = ("--type=merge", "-p", '{"spec": {"provider": "y"}}')


def test_only_argo_cd_changes_our_kinds(from_git):
    refuses(from_git("create", "-f", "-", doc=a_model("by-hand")), IN_GIT)
    assert from_git("create", "-f", "-", doc=a_model("in-git"), by=ARGO_CD).returncode == 0
    refuses(from_git("patch", "model", "in-git", *CHANGE), IN_GIT)
    refuses(from_git("label", "model", "in-git", "x=y"), IN_GIT)
    refuses(from_git("delete", "model", "in-git"), IN_GIT)
    assert from_git("patch", "model", "in-git", *CHANGE, by=ARGO_CD).returncode == 0
    assert from_git("delete", "model", "in-git", by=ARGO_CD).returncode == 0


@pytest.mark.parametrize("doc", [d for d in EXAMPLES if d["kind"] != "Hold"], ids=lambda d: f"{d['kind']}-{d['metadata']['name']}")
def test_every_kind_is_changed_in_git_only(from_git, doc):
    doc = {**doc, "metadata": {**doc["metadata"], "labels": {"x": "y"}}}
    refuses(from_git("apply", "--server-side", "--dry-run=server", "-f", "-", doc=doc), IN_GIT)
    r = from_git("apply", "--server-side", "--dry-run=server", "--force-conflicts", "-f", "-", doc=doc, by=ARGO_CD)
    assert r.returncode == 0, r.stderr


def test_a_hold_is_not_in_git(from_git):
    assert from_git("create", "-f", "-", doc=held("at-once", "birch", "admin")).returncode == 0


def test_the_controller_writes_only_the_tools_it_publishes(from_git):
    refuses(from_git("create", "-f", "-", doc=a_model("its-own"), by=CONTROLLER), PUBLISHED)
    refuses(from_git("create", "-f", "-", doc=a_tool("its-own"), by=CONTROLLER), PUBLISHED)
    for name, backend in (("knowledge-faq", {"knowledge": {"name": "faq"}}), ("memory-likes", {"memory": {"name": "likes"}})):
        r = from_git("create", "-f", "-", doc=a_tool(name, **backend), by=CONTROLLER)
        assert r.returncode == 0, r.stderr
        assert from_git("patch", "tool", name, "-n", "birch", "--type=merge", "-p", '{"spec": {"description": "new"}}', by=CONTROLLER).returncode == 0
        refuses(from_git("delete", "tool", name, "-n", "birch"), IN_GIT)
        assert from_git("delete", "tool", name, "-n", "birch", by=CONTROLLER).returncode == 0
    assert from_git("create", "-f", "-", doc=a_tool("teams"), by=ARGO_CD).returncode == 0
    refuses(from_git("delete", "tool", "teams", "-n", "birch", by=CONTROLLER), PUBLISHED)
    refuses(from_git("patch", "tool", "teams", "-n", "birch", "--type=merge", "-p", '{"spec": {"backend": {"openapi": null, "knowledge": {"name": "faq"}}}}', by=CONTROLLER), PUBLISHED)


def test_finalizers_are_the_controllers_until_something_is_deleted(from_git):
    def finalizers(value):
        return ("patch", "model", "finalized", "--type=merge", "-p", json.dumps({"metadata": {"finalizers": value}}))
    assert from_git("create", "-f", "-", doc=a_model("finalized"), by=ARGO_CD).returncode == 0
    assert from_git(*finalizers(["loopstrata.org/cleanup"]), by=CONTROLLER).returncode == 0
    refuses(from_git("patch", "model", "finalized", *CHANGE, by=CONTROLLER), PUBLISHED)
    refuses(from_git(*finalizers(None)), IN_GIT)
    assert from_git("delete", "model", "finalized", "--wait=false", by=ARGO_CD).returncode == 0
    refuses(from_git("patch", "model", "finalized", *CHANGE), IN_GIT)           # going, but nobody changes what it says
    assert from_git(*finalizers(None)).returncode == 0                           # a provider is gone for ever
    assert from_git("get", "model", "finalized").returncode != 0


def test_kubernetes_empties_a_namespace_that_is_deleted(from_git, holders):
    """There's no namespace controller here, so `ben`, who may delete everything in it, does what it would do."""
    ns = "dogwood"
    assert from_git("create", "-f", "-", doc=namespace(ns), by=CONTROLLER).returncode == 0
    role = {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": {"name": "all", "namespace": ns},
            "rules": [{"apiGroups": ["loopstrata.org"], "resources": ["tools", "holds"], "verbs": ["get", "create", "delete"]}]}
    assert from_git("create", "-f", "-", doc=role).returncode == 0
    assert from_git("create", "rolebinding", "all", "-n", ns, "--role=all", "--user=ana", "--user=ben").returncode == 0
    assert from_git("create", "-f", "-", doc=a_tool("orders", ns), by=ARGO_CD).returncode == 0
    assert from_git("create", "-f", "-", doc=held("stopped", ns, "ana"), by="ana").returncode == 0
    both = (("tool", "orders", IN_GIT), ("hold", "stopped", RELEASE))
    for kind, name, message in both:
        refuses(from_git("delete", kind, name, "-n", ns, by="ben"), message)
    assert from_git("delete", "namespace", ns, "--wait=false", by=CONTROLLER).returncode == 0
    for kind, name, _ in both:
        for _ in range(30):      # the policy sees the namespace's deletion a moment later
            r = from_git("delete", kind, name, "-n", ns, by="ben")
            if r.returncode == 0:
                break
            time.sleep(1)
        assert r.returncode == 0, r.stderr


def test_the_script_that_makes_an_orgs_langfuse_key(installed, from_git, tmp_path):
    (tmp_path / "kubectl").write_text(f'#!/bin/sh\nexec {installed.command} "$@"\n')
    (tmp_path / "kubectl").chmod(0o755)
    for name in ("langfuse-acme", "loopstrata-system"):
        installed("create", "namespace", name)
    org = {"apiVersion": "loopstrata.org/v1alpha1", "kind": "Org", "metadata": {"name": "keyed"}, "spec": {"roles": ["a"]}}
    assert from_git("create", "-f", "-", doc=org, by=ARGO_CD).returncode == 0

    def make():
        return subprocess.run([os.path.join(ROOT, "src/controller/drivers/traces/langfuse/new-key.sh"), "--org", "keyed", "--namespace", "langfuse-acme",
                               "--url", "https://traces.example.net", "--check-url", "http://web.langfuse-acme.svc:3000"],
                              capture_output=True, text=True, env={"PATH": f"{tmp_path}:{os.environ['PATH']}", "HOME": str(tmp_path)})

    def data(namespace, name):
        return json.loads(installed("-n", namespace, "get", "secret", name, "-o", "json").stdout)["data"]

    r = make()
    assert r.returncode == 0, r.stderr
    ours, theirs = data("loopstrata-system", "traces-keyed"), data("langfuse-acme", "langfuse-init")
    assert ours == {"public-key": theirs["LANGFUSE_INIT_PROJECT_PUBLIC_KEY"], "secret-key": theirs["LANGFUSE_INIT_PROJECT_SECRET_KEY"]}
    again = make()
    assert again.returncode != 0 and "nothing was made" in again.stderr and data("loopstrata-system", "traces-keyed") == ours
