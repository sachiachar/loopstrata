"""The scripts here against a stand-in for Linode, and their manifests on a real Kubernetes API server.

Nothing here reaches Linode or needs a token. What only a cluster can show isn't tested: README.md lists it.
"""
import json
import os
import pathlib
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import textwrap
import time

import pytest
import yaml

from fake_linode import FakeLinode

HERE = pathlib.Path(__file__).parent
ROOT = HERE.parent.parent
sys.path.insert(0, str(ROOT / "tests" / "schema"))
from test_apiserver import kubectl as api_server  # noqa: E402, F401  the same server as the CRDs' tests

TOKEN = "made-up-token"
pytestmark = pytest.mark.skipif(not all(map(shutil.which, ["bash", "curl", "jq"])), reason="the scripts need bash, curl and jq")

KUBECTL = textwrap.dedent("""\
    [ "$1" = --kubeconfig ] && shift 2
    [[ $1 = --request-timeout=* ]] && shift
    [ "$1" = version ] || [ -z "${KUBECTL_FAILS-}" ] || exit 1
    inside() { CURL -s -X "$1" "$LINODE_API/inside/$2"; }
    case "$1 $2" in
    "version --client") echo '{"clientVersion": {"major": "1", "minor": "VERSION"}}' ;;
    "get nodes") echo 'NODES' ;;
    "get persistentvolumes") inside GET persistentvolumes ;;
    "get persistentvolumeclaims,services") inside GET users ;;
    "patch persistentvolume") inside PUT "persistentvolumes/$3" ;;
    "delete namespace") inside DELETE "namespaces/$3" ;;
    *) exit 1 ;;
    esac""")
SOURCE = "substrate-" + re.search(r"^SUBSTRATE=(\S+)", (HERE / "lib.sh").read_text(), re.M)[1]


def configs(*versions):
    """What Substrate says of the gVisor releases that its sandboxes may use."""
    return json.dumps({"items": [{"spec": {"sandboxClass": "gvisor", "versions": [
        {"name": f"v{i}", "state": state, "assets": {"amd64": {"gvisor": {"url": f"gs://gvisor/releases/release/{release}/x86_64/gvisor.tar.zstd"}}}}
        for i, (state, release) in enumerate(versions)]}}]})


NODES = {"items": [{"status": {"conditions": [{"type": "Ready", "status": "True"}]}}] * 2}


class Scripts:
    """Runs the scripts as a person would, with programs in front that note how they were started."""

    def __init__(self, tmp_path):
        self.dir, self.bin, self.log = tmp_path / "kept", tmp_path / "bin", tmp_path / "started"
        self.bin.mkdir()
        self.linode = FakeLinode(TOKEN)
        self.put("kubectl", self.kubectl("37"))
        self.put("curl", f'exec {shutil.which("curl")} "$@"')

    def kubectl(self, version):
        return KUBECTL.replace("CURL", shutil.which("curl")).replace("VERSION", version).replace("NODES", json.dumps(NODES))

    def put(self, name, what):
        path = self.bin / name
        path.write_text(f'#!/bin/bash\n{{ echo "{name} $*"; env; }} >>"{self.log}"\n{what}\n')
        path.chmod(0o755)

    def run(self, script, *args, through=(), **env):
        everything = {"PATH": f"{self.bin}:{os.environ['PATH']}", "HOME": str(self.dir.parent), "LINODE_TOKEN": TOKEN, "LINODE_API": self.linode.address,
                      "LOOPSTRATA_CLUSTER_DIR": str(self.dir), "LOOPSTRATA_WAIT": "0", "LOOPSTRATA_PATIENCE": "3", **env}
        got = subprocess.run([*through, HERE / script, *args], env={k: v for k, v in everything.items() if v is not None}, capture_output=True, text=True, timeout=120)
        assert TOKEN not in got.stdout + got.stderr
        return got

    def ok(self, script, *args, **env):
        got = self.run(script, *args, **env)
        assert got.returncode == 0, got.stdout + got.stderr
        return got.stdout

    def stops(self, script, why, *args, **env):
        got = self.run(script, *args, **env)
        assert got.returncode != 0, got.stdout + got.stderr
        assert "STOP" in got.stderr and why in got.stderr, got.stdout + got.stderr

    @property
    def state(self):
        path = self.dir / "state.json"
        return json.loads(path.read_text()) if path.exists() else None

    def change(self, **fields):
        (self.dir / "state.json").write_text(json.dumps({**self.state, **fields}))

    def posts(self):
        return [c for c in self.linode.calls if c[0] == "POST"]


@pytest.fixture
def s(tmp_path):
    return Scripts(tmp_path)


@pytest.fixture
def made(s):
    s.ok("create.sh")
    return s


def volume(s, **fields):
    """A volume that our cluster made, and uses."""
    cluster = s.state["id"]
    return s.linode.add("volumes", **{"label": "pvc1", "tags": [s.state["name"], "ns-ate-system"], "linode_id": s.linode.nodes(cluster)[0], "region": "sg-sin-2",
                                      "created": "2026-12-16T12:30:00", "inside": {"namespace": "ate-system"}, **fields})


# Making it

def test_it_makes_a_marked_cluster(s):
    s.ok("create.sh")
    (_, _, body), = s.posts()
    assert re.fullmatch(r"throwaway-\d{8}-\d{4}-[0-9a-f]{6}", body["label"])
    assert body["tags"] == ["loopstrata", "throwaway", body["label"]]
    assert (body["region"], body["k8s_version"], body["node_pools"]) == ("sg-sin-2", "1.37", [{"type": "g6-standard-4", "count": 2}])
    assert body["control_plane"] == {"high_availability": False}
    assert s.state["name"] == body["label"] and s.state["id"] in s.linode.lists["lke/clusters"]


def test_the_token_goes_to_linode_only(made):
    for tool in ("dirname", "jq", "perl", "awk"):
        made.put(tool, f'exec {shutil.which(tool)} "$@"')
    for tool in ("go", "git"):
        made.put(tool, "exit 1")
    made.run("up.sh")
    made.ok("destroy.sh")
    log = made.log.read_text()
    assert all(f"{tool} " in log for tool in ("dirname", "jq", "perl", "awk"))
    assert "curl -q" in log and "kubectl " in log and TOKEN not in log       # neither in a program's arguments nor in its environment
    for path in made.dir.rglob("*"):
        assert path.is_dir() or TOKEN not in path.read_text()
    assert made.linode.tokens == {f"Bearer {TOKEN}", None}                      # cost.sh needs none, and sends none


@pytest.mark.parametrize("how", [{"through": ["bash", "-x"]}, {"through": ["bash", "-xv"]}, {"SHELLOPTS": "xtrace"}])
def test_a_trace_does_not_show_the_token(s, how):
    for tool in ("go", "git"):
        s.put(tool, "exit 1")
    for script in ("up.sh", "create.sh", "cost.sh", "preflight.sh", "network-check.sh", "install.sh", "image.sh", "broker-tests.sh", "questions.sh", "proxy-questions.sh", "sandboxes.sh", "suspend.sh", "destroy.sh"):
        assert "set +x" in s.run(script, **how).stderr                          # it was traced. run() looks for the token


def test_the_kubeconfig_is_private_and_on_its_own(made):
    assert (made.dir / "kubeconfig").read_text().strip() == "kind: Config"
    assert all(stat.S_IMODE(p.stat().st_mode) == 0o600 for p in made.dir.iterdir() if p.is_file())
    assert stat.S_IMODE(made.dir.stat().st_mode) == 0o700
    assert not (made.dir.parent / ".kube").exists()


def test_without_kubernetes_1_37_it_makes_nothing(s):
    s.linode.versions = ["1.35", "1.36"]
    s.stops("create.sh", "LKE doesn't offer Kubernetes 1.37 now, only: 1.35, 1.36")
    assert not s.posts() and not s.state


@pytest.mark.parametrize("kind", ["linode/instances", "volumes", "nodebalancers"])
def test_a_token_that_could_not_clean_up_makes_nothing(s, kind):
    s.linode.fail[("GET", kind)] = [401]
    s.stops("create.sh", f"can't read your {kind}")
    assert not s.posts() and not s.state


@pytest.mark.parametrize("token,why", [(None, "isn't set"), ("", "isn't set"), ('x"\nurl = "http://example.net', "characters"), ("wrong", "Invalid Token")])
def test_a_missing_or_bad_token_makes_nothing(s, token, why):
    s.stops("create.sh", why, LINODE_TOKEN=token)
    assert not s.posts() and not s.state


def test_if_linode_refuses_no_record_stays(s):
    s.linode.fail[("POST", "lke/clusters")] = [400]
    s.stops("create.sh", "Linode refused it: 400 made to fail")
    assert s.state is None
    s.ok("create.sh")


@pytest.mark.parametrize("answer", [(502, {}), (408, {"errors": [{"reason": "timeout"}]}), (400, b"<html>a proxy"), (200, b"<html>"), (200, {"id": None})])
def test_a_lost_answer_does_not_lose_the_cluster(s, answer):
    s.linode.post_answer, s.linode.late = answer, 2                             # and it's listed only after a while
    s.ok("create.sh")
    assert len(s.posts()) == 1 and list(s.linode.lists["lke/clusters"]) == [s.state["id"]]


@pytest.mark.parametrize("answer", [(504, {}), (408, {"errors": [{"reason": "timeout"}]})])
@pytest.mark.parametrize("second", ["create.sh", "destroy.sh"])
def test_a_cluster_that_is_listed_much_later_is_still_found(s, answer, second):
    s.linode.post_answer, s.linode.late = answer, 12
    s.stops("create.sh", "IT MAY STILL APPEAR")
    s.linode.fail[("POST", "lke/clusters")] = [400]                             # it would be refused now. But nobody asks twice
    s.stops(second, "IT MAY STILL APPEAR")
    assert s.state["name"] and s.linode.lists["lke/clusters"]
    s.linode.late = 0
    s.ok(second)
    assert len(s.posts()) == 1
    assert (s.state is None and not s.linode.lists["lke/clusters"]) if second == "destroy.sh" else s.state["id"] in s.linode.lists["lke/clusters"]


def test_a_crash_after_the_call_does_not_lose_the_cluster(s):
    s.put("curl", f'{shutil.which("curl")} "$@"; case "$*" in *POST*) kill -9 $PPID $(ps -o ppid= -p $PPID) ;; esac')
    assert s.run("create.sh").returncode != 0
    assert s.state["asked"] and "id" not in s.state and len(s.linode.lists["lke/clusters"]) == 1
    s.put("curl", f'exec {shutil.which("curl")} "$@"')
    s.ok("create.sh")
    assert len(s.posts()) == 1 and s.state["id"] in s.linode.lists["lke/clusters"]


def test_the_record_is_there_before_the_call(s):
    seen = []
    s.linode.on_call = lambda method, path: method == "POST" and seen.append(s.state)
    s.ok("create.sh")
    assert seen[0]["asked"] and seen[0]["name"] == s.state["name"]


def test_a_cluster_whose_record_is_lost_is_found_by_its_name(made):
    name, cluster = made.state["name"], made.state["id"]
    ours = volume(made)
    shutil.rmtree(made.dir)
    made.stops("create.sh", f"{name} (cluster {cluster})")
    made.stops("destroy.sh", f"{name} (cluster {cluster})")
    made.stops("destroy.sh", "isn't a name", "production")
    made.stops("destroy.sh", "exactly one", "throwaway-20261201-0900-abcdef")
    assert len(made.posts()) == 1 and not made.linode.deleted() and made.state is None
    made.ok("destroy.sh", name)
    assert made.linode.deleted() == [f"lke/clusters/{cluster}"] and ours not in made.linode.lists["volumes"]


def test_a_broken_record_says_what_to_do(made):
    for text in ("", "{", "[]"):
        (made.dir / "state.json").write_text(text)
        for script in ("create.sh", "destroy.sh"):
            made.stops(script, "can't be read. Rename it")
    assert len(made.posts()) == 1 and not made.linode.deleted()


GARBAGE = [b"<html>", b"", {}, {"data": []}, {"pages": 1}, {"data": [], "pages": 0, "results": 0}, {"data": [], "pages": 1, "results": 1}]


@pytest.mark.parametrize("answer", GARBAGE)
def test_what_is_no_list_is_not_an_empty_one(made, answer):
    linode, cluster, kept = made.linode, made.state["id"], made.state
    linode.garbage = {"lke/clusters": answer}
    made.change(id=None)
    made.stops("create.sh", "")
    made.stops("destroy.sh", "Nothing was deleted")
    (made.dir / "state.json").unlink()
    made.stops("create.sh", "Nothing was made")
    made.stops("destroy.sh", "Nothing was deleted")
    (made.dir / "state.json").write_text(json.dumps(kept))
    for kind in ("volumes", "nodebalancers", "linode/instances"):
        linode.garbage = {kind: answer}
        made.stops("destroy.sh", "can't be listed")
        assert made.state
    assert len(made.posts()) == 1 and not linode.deleted() and cluster in linode.lists["lke/clusters"]


def test_several_clusters_with_our_name_are_named_and_stay(made):
    twin = made.linode.add("lke/clusters", label=made.state["name"], tags=[made.state["name"]])
    cluster = made.state["id"]
    made.change(id=None)
    for script in ("create.sh", "destroy.sh"):
        made.stops(script, f"(cluster {cluster}), {made.state['name']} (cluster {twin})")
    assert not made.linode.deleted() and made.state
    made.change(id=cluster)                                                     # the id was known, and the other one came later
    made.stops("destroy.sh", f"another {made.state['name']} (cluster {twin})")
    assert made.state


def test_two_at_once_make_one(s):
    second = []
    s.linode.on_call = lambda method, path: path == "nodebalancers" and not second and second.extend([0, s.run("create.sh"), s.run("destroy.sh")])
    s.ok("create.sh")
    assert all("another script is at work" in got.stderr for got in second[1:])
    assert len(s.posts()) == 1 and list(s.linode.lists["lke/clusters"]) == [s.state["id"]]


def test_a_kubectl_that_fits_is_taken(s, tmp_path):
    good = tmp_path / "another"
    s.put("kubectl", s.kubectl("37"))
    (s.bin / "kubectl").rename(good)
    s.put("kubectl", s.kubectl("32"))
    system = tmp_path / "system"                                                # what the system has, without its kubectl: GitHub's runners have one
    system.mkdir()
    for tool in (t for folder in ("/bin", "/usr/bin") for t in pathlib.Path(folder).iterdir() if t.name != "kubectl"):
        if not (system / tool.name).is_symlink():
            (system / tool.name).symlink_to(tool)
    only = {"PATH": f"{s.bin}:{system}"}
    s.stops("create.sh", "set KUBECTL", **only)
    s.stops("create.sh", "isn't one", KUBECTL=str(tmp_path / "none"), **only)
    assert not s.linode.calls
    s.ok("create.sh", KUBECTL=str(good), **only)
    (tmp_path / "later").mkdir()
    good.rename(tmp_path / "later" / "kubectl")
    s.ok("create.sh", PATH=f"{s.bin}:{tmp_path / 'later'}:{system}")        # not the first on PATH, but the first that fits


def test_it_goes_on_where_it_stopped(s):
    s.linode.kubeconfig_after = 100
    s.stops("create.sh", "still no kubeconfig")
    s.linode.kubeconfig_after = 0
    s.ok("create.sh")
    s.ok("create.sh")
    assert len(s.posts()) == 1


def test_it_waits_for_every_node(s):
    s.stops("create.sh", "only 2 of 3 nodes are ready", NODES="3")


def test_up_says_what_still_costs_money(s):
    for tool in ("go", "git"):
        s.put(tool, "exit 1")
    s.stops("up.sh", "preflight failed. THE CLUSTER STILL COSTS MONEY")
    assert s.state["id"] and s.log.read_text().count(TOKEN) == 0


def test_the_install_takes_only_the_right_source_and_survives_a_cut_off_clone(made):
    commit = re.search(r"commit=([0-9a-f]{40})", (HERE / "install.sh").read_text())[1]
    git = """case "$*" in
        clone*) for to; do :; done; [ ! -e "$to" ] || { echo "already exists" >&2; exit 128; }; mkdir "$to" ;;
        *rev-parse*) echo COMMIT ;;
        esac"""
    made.put("git", git.replace("COMMIT", commit))
    made.put("go", f'for n in ate-setup kubectl-ate; do printf "#!/bin/sh\\n" >"{made.dir}/bin/$n"; chmod 700 "{made.dir}/bin/$n"; done')
    made.put("kubectl", """case "$*" in version*) echo '{"clientVersion": {"major": "1", "minor": "37"}}' ;; *"apply -f -") cat >/dev/null ;; *sandboxconfigs*) echo 'CONFIGS' ;; esac""".replace("CONFIGS", configs(("Enabled", "20261207.3"))))
    (made.dir / f"{SOURCE}.new" / "half").mkdir(parents=True)
    made.ok("install.sh")
    assert "ate-api-authentication" not in made.log.read_text()                 # the issuer isn't known, and ate-setup has its own default
    assert (made.dir / SOURCE).is_dir() and not (made.dir / SOURCE / "half").exists()
    made.put("git", git.replace("COMMIT", "0" * 40))                            # the folder is there already, and isn't the release's
    made.stops("install.sh", "isn't Substrate's commit")


@pytest.mark.parametrize("issuer,public,ours", [
    ("https://kubernetes.default.svc", False, False),
    ("https://kubernetes.default.svc.cluster.local", False, False),
    ("https://cluster.example.net:6443", False, True),
    ("https://public.example.net", True, False),
])
def test_the_install_knows_the_issuer_and_asks_substrate_something(made, issuer, public, ours):
    commit = re.search(r"commit=([0-9a-f]{40})", (HERE / "install.sh").read_text())[1]
    (made.dir / SOURCE).mkdir()
    (made.dir / "bin").mkdir()
    made.put("git", f"echo {commit}")
    made.put("go", "exit 1")
    document = json.dumps({"issuer": issuer})
    made.put("curl", f"echo '{document}'" if public else "exit 60")
    made.put("kubectl", f"""case "$*" in
        version*) echo '{{"clientVersion": {{"major": "1", "minor": "37"}}}}' ;;
        *"get --raw"*) echo '{document}' ;;
        *"create configmap ate-api-authentication"*) for a; do case $a in --from-file=*) cp "${{a#*=}}" "{made.dir}/authentication" ;; esac; done ;;
        *"apply -f -") cat >/dev/null ;;
        *sandboxconfigs*) echo '{configs(("Disabled", "20261102.0"), ("Enabled", "20261207.3"))}' ;;
        esac""")
    (made.dir / "bin" / "substrate-version").write_text(SOURCE.removeprefix("substrate-"))
    for name, what in (("ate-setup", ""), ("kubectl-ate", 'echo "asked: $*"')):
        (made.dir / "bin" / name).write_text(f'#!/bin/sh\n{what}\n')
        (made.dir / "bin" / name).chmod(0o700)
    made.ok("install.sh")
    written = made.dir / "authentication"
    assert written.exists() == ours
    if ours:
        provider, = json.loads(written.read_text())["jwtProviders"]
        assert provider["issuer"] == issuer and provider["audiences"] == ["api.ate-system.svc"]
        assert provider["certificateAuthorityFile"].endswith("/ca.crt") and provider["discoveryTokenFile"].endswith("/token")
    (made.dir / "bin" / "kubectl-ate").write_text("#!/bin/sh\necho Unauthenticated >&2; exit 1\n")
    made.stops("install.sh", f"refuses kubectl-ate. The issuer is {issuer}")


@pytest.fixture
def installed(made):
    """A computer that has this release's source and programs."""
    (made.dir / SOURCE).mkdir()
    (made.dir / "bin").mkdir()
    made.put("git", "echo " + re.search(r"commit=([0-9a-f]{40})", (HERE / "install.sh").read_text())[1])
    made.put("go", f'for n in ate-setup kubectl-ate; do printf "#!/bin/sh\\n# new\\n" >"{made.dir}/bin/$n"; chmod 700 "{made.dir}/bin/$n"; done')
    for name in ("ate-setup", "kubectl-ate"):
        (made.dir / "bin" / name).write_text("#!/bin/sh\n# old\n")
        (made.dir / "bin" / name).chmod(0o700)
    (made.dir / "bin" / "substrate-version").write_text(SOURCE.removeprefix("substrate-"))
    made.allows = lambda *versions: made.put("kubectl", f"""case "$*" in
        version*) echo '{{"clientVersion": {{"major": "1", "minor": "37"}}}}' ;;
        *"apply -f -") cat >/dev/null ;;
        *sandboxconfigs*) echo '{configs(*versions)}' ;;
        esac""")
    made.allows(("Enabled", "20261207.3"))
    return made


@pytest.mark.parametrize("kept", [None, "v1.0.1"])
def test_the_install_takes_no_program_of_another_release(installed, kept):
    program, version = installed.dir / "bin" / "ate-setup", installed.dir / "bin" / "substrate-version"
    installed.ok("install.sh")
    assert "# old" in program.read_text()                                       # this release's: it isn't built again
    version.unlink()
    if kept:
        version.write_text(kept)
    installed.put("go", "exit 1")
    assert installed.run("install.sh").returncode != 0 and not version.exists()  # a build that failed doesn't count
    installed.put("go", f'for n in ate-setup kubectl-ate; do printf "#!/bin/sh\\n# new\\n" >"{installed.dir}/bin/$n"; done')
    installed.ok("install.sh")
    assert "# new" in program.read_text() and version.read_text().strip() == SOURCE.removeprefix("substrate-")


def test_the_install_refuses_a_gvisor_without_the_fixes(installed):
    installed.allows(("Disabled", "20261102.0"), ("Enabled", "20261130.0"), ("Enabled", "20261207.3"))
    assert "with gVisor 20261130.0 20261207.3" in installed.ok("install.sh")
    for old in ("20261102.0", "20261129.9", "nightly"):
        installed.allows(("Enabled", old), ("Enabled", "20261207.3"))
        installed.stops("install.sh", f"could start with gVisor {'unknown' if old == 'nightly' else old}")
    installed.allows(("Disabled", "20261207.3"))
    installed.stops("install.sh", "names no gVisor release")


# Removing it

def neighbours(linode, name, cluster):
    """Other people's things, as close to ours as they can be."""
    add = linode.add
    theirs = add("lke/clusters", label="production", tags=["loopstrata", "throwaway"])
    add("lke/clusters", label="throwaway-20261201-0900-abcdef", tags=["throwaway", "throwaway-20261201-0900-abcdef"])
    add("lke/clusters", label=name + "0", tags=[name + "0"])
    node = add("linode/instances", label="theirs", lke_cluster_id=theirs)
    add("linode/instances", label=name, lke_cluster_id=None)
    add("volumes", label="pvc-theirs", tags=["throwaway"], linode_id=None, region="sg-sin-2")                             # older than the cluster
    add("volumes", label="pvc-elsewhere", linode_id=node, region="br-gru", created="2026-12-16T13:00:00")
    add("volumes", label=name, tags=[], linode_id=None, region="sg-sin-2", created="2026-12-16T13:00:00")                 # our name, but as a label only
    add("volumes", label="pvc-more", tags=[name + "-more"], linode_id=None)
    add("nodebalancers", label="ccm-theirs", lke_cluster={"id": theirs})
    add("nodebalancers", label="ccm-none", lke_cluster=None, tags=["throwaway"])
    return {kind: set(things) - {cluster, *linode.nodes(cluster)} for kind, things in linode.lists.items()}


def test_it_deletes_all_of_ours_and_nothing_else(made):
    linode, name, cluster = made.linode, made.state["name"], made.state["id"]
    others = neighbours(linode, name, cluster)
    volume(made)
    volume(made, tags=[], label="made-by-hand")
    volume(made, tags=[], linode_id=None, inside={"namespace": "more", "policy": "Retain"})
    linode.add("nodebalancers", label="ccm-ours", lke_cluster={"id": cluster}, inside={"namespace": "front"})
    linode.page = 2                                                             # so that the lists have several pages
    made.ok("destroy.sh")
    assert linode.deleted() == [f"lke/clusters/{cluster}"]                      # the token can delete nothing else
    assert {kind: set(things) for kind, things in linode.lists.items()} == others
    assert made.state is None and not (made.dir / "kubeconfig").exists()
    assert json.loads((made.dir / f"{name}.gone.json").read_text())["id"] == cluster
    started = made.log.read_text()
    assert started.count("delete namespace") == 3 and "delete namespace kube-system" not in started and "pv-of-another-driver" not in started


@pytest.mark.parametrize("how", [{}, {"tags": []}, {"linode_id": None, "label": "x"}])
@pytest.mark.parametrize("broken", ["the driver", "the cluster's API"])
def test_while_a_volume_stays_the_cluster_stays(made, how, broken):
    ours, cluster, env = volume(made, **how), made.state["id"], {}
    if broken == "the driver":
        made.linode.csi_works = False
    else:
        env = {"KUBECTL_FAILS": "1"}
    made.stops("destroy.sh", f"these don't go: volume {ours}", **env)
    assert not made.linode.deleted() and made.state
    for _ in range(2):                                                          # the cluster can go without it. But that's no success
        made.stops("destroy.sh", f"are left, and cost money: volume {ours}", "--anyway", **env)
        assert made.state and cluster not in made.linode.lists["lke/clusters"]
    del made.linode.lists["volumes"][ours]                                      # by hand
    made.ok("destroy.sh", **env)
    assert made.state is None


def test_a_volume_that_only_looks_like_ours_is_for_a_person_to_judge(made):
    cluster = made.state["id"]
    other = made.linode.add("volumes", label="pvcOTHER", tags=["someone-elses"], linode_id=None, region="sg-sin-2", created="2026-12-16T13:00:00")
    ours = volume(made, inside=None)
    what = f'volume {other} (PERHAPS NOT OURS: only its name and time fit. It is "pvcOTHER", with the tags ["someone-elses"]'
    made.stops("destroy.sh", what)
    made.stops("destroy.sh", "needs a volume's id", "--not-ours=x")
    assert made.state["volumes"] == [ours] and not made.linode.deleted()
    made.stops("destroy.sh", what, "--anyway")                                  # the cluster goes, and it's still no success
    made.stops("destroy.sh", f"are left, and cost money: volume {ours}", f"--not-ours={other}", f"--not-ours={ours}")      # what is proved stays ours
    del made.linode.lists["volumes"][ours]
    made.ok("destroy.sh")                                                       # what the person said is kept
    assert made.linode.deleted() == [f"lke/clusters/{cluster}"] and other in made.linode.lists["volumes"] and made.state is None


def test_an_empty_cluster_goes_without_its_own_api(made):
    made.ok("destroy.sh", KUBECTL_FAILS="1")
    assert made.state is None and not made.linode.lists["lke/clusters"]


def test_nodes_that_stay_are_named(made):
    node = made.linode.add("linode/instances", lke_cluster_id=made.state["id"])
    made.linode.nodes = lambda cluster: []                                      # they outlive their cluster
    made.stops("destroy.sh", f"Linode {node}")
    assert made.state


@pytest.mark.parametrize("by_hand", [False, True])
def test_nodes_that_linode_no_longer_links_to_the_cluster_are_named(made, by_hand):
    cluster = made.state["id"]
    nodes = made.linode.nodes(cluster)
    made.linode.nodes_stay = {"lke_cluster_id": None}
    if by_hand:                                                                 # then only create.sh has seen them
        made.linode.handle("DELETE", f"lke/clusters/{cluster}", {}, None, f"Bearer {TOKEN}")
    made.stops("destroy.sh", f"Linode {nodes[0]} Linode {nodes[1]}", "--anyway")
    assert made.state["nodes"] == nodes
    for n in nodes:
        del made.linode.lists["linode/instances"][n]
    made.ok("destroy.sh", "--anyway")


def test_the_time_of_creation_may_be_written_in_another_way(made):
    made.linode.lists["lke/clusters"][made.state["id"]]["created"] = "2026-12-16T12:00:01Z"
    made.ok("destroy.sh")
    assert not made.linode.lists["lke/clusters"]


@pytest.mark.parametrize("change", [{"label": "production"}, {"tags": ["throwaway"]}, {"tags": None}])
def test_a_cluster_that_is_not_the_one_we_made_stays(made, change):
    made.linode.lists["lke/clusters"][made.state["id"]].update(change)
    made.linode.add("volumes", label="v", tags=[made.state["name"]], linode_id=None)
    made.stops("destroy.sh", "Nothing was deleted")
    assert not made.linode.deleted() and made.state


@pytest.mark.parametrize("fields", [{"id": "OTHER"}, {"id": "../volumes/OTHER"}, {"id": "OTHER?x=1"}, {"name": "production"}, {"name": ""}, {"name": "throwaway"}, {"name": ".*"}])
def test_a_wrong_record_deletes_nothing(made, fields):
    other = made.linode.add("lke/clusters", label="production", tags=["throwaway"])
    made.change(**{k: v.replace("OTHER", str(other)) for k, v in fields.items()})
    assert made.run("destroy.sh").returncode != 0
    assert not made.linode.deleted() and made.state


def test_without_a_record_it_deletes_nothing(s):
    s.linode.add("lke/clusters", label="throwaway-20261201-0900-abcdef", tags=["throwaway"])
    s.stops("destroy.sh", "Nothing was deleted")
    assert not s.linode.deleted()


def test_it_finds_a_cluster_whose_id_was_never_written(made):
    cluster = made.state["id"]
    made.change(id=None)
    made.ok("destroy.sh")
    assert made.linode.deleted() == [f"lke/clusters/{cluster}"]


def test_a_cluster_that_was_never_made(s):
    s.linode.fail[("POST", "lke/clusters")] = [502]
    s.stops("create.sh", "no clear answer")
    s.stops("destroy.sh", "IT MAY STILL APPEAR")                                # nobody can know yet
    s.stops("destroy.sh", "Run this again in 60 minutes", "--anyway")           # nor now, whatever a person says
    s.stops("create.sh", "IT MAY STILL APPEAR")
    assert s.state and len(s.posts()) == 1
    s.change(asked="2026-12-01T09:00:00Z")
    assert "This token's list" in s.ok("destroy.sh", "--anyway")
    assert not s.linode.deleted() and s.state is None


def test_a_cluster_that_was_never_asked_for(s):
    s.ok("create.sh")
    (s.dir / "state.json").write_text(json.dumps({"name": "throwaway-20261201-0900-abcdef"}))
    assert "never asked" in s.ok("destroy.sh")
    assert not s.linode.deleted()


def test_a_token_of_another_account_is_no_proof(made):
    first = made.linode
    made.linode = FakeLinode(TOKEN)
    made.stops("destroy.sh", "Is the token of another account?")
    assert made.state and (made.dir / "kubeconfig").exists()
    made.linode = first
    made.ok("destroy.sh")
    assert not first.lists["lke/clusters"]


@pytest.mark.parametrize("answer", [200, 404])
def test_to_have_asked_for_its_deletion_is_no_proof_that_it_went(made, answer):
    first, cluster = made.linode, made.state["id"]
    first.delete_does = False
    if answer == 404:
        first.fail[("DELETE", r"lke/clusters/\d+")] = [404]
    made.stops("destroy.sh", f"cluster {cluster} is still there")
    made.linode = FakeLinode(TOKEN)                                             # and now the token of another account
    made.stops("destroy.sh", "Is the token of another account?")
    assert made.state and cluster in first.lists["lke/clusters"]


def test_it_says_nothing_is_left_only_if_it_saw_the_cluster_go(made):
    made.linode = FakeLinode(TOKEN)
    out = made.ok("destroy.sh", "--anyway")
    assert "Nothing of" not in out and "The lists of this token show nothing of" in out and "another account" in out


def test_volumes_of_a_cluster_that_somebody_deleted_by_hand(made):
    ours = volume(made, linode_id=None)
    del made.linode.lists["lke/clusters"][made.state["id"]]
    made.linode.lists["linode/instances"].clear()
    made.stops("destroy.sh", "these scripts never saw it go")
    made.stops("destroy.sh", f"volume {ours}", "--anyway")
    assert made.state


def test_if_it_is_cut_off_after_deleting_it_goes_on(made):
    made.linode.fail[("GET", "lke/clusters")] = [500] * 5
    made.stops("destroy.sh", "doesn't list your clusters")
    assert made.state["gone"] and not made.linode.lists["lke/clusters"]
    made.ok("destroy.sh")
    assert made.state is None


@pytest.mark.parametrize("call,statuses", [(("DELETE", r"lke/clusters/\d+"), [500]), (("GET", r"lke/clusters/\d+"), [500] * 5), (("GET", "nodebalancers"), [401]), (("GET", "volumes"), [401]), (("GET", "linode/instances"), [401])])
def test_after_a_failure_it_can_be_run_again(made, call, statuses):
    made.linode.fail[call] = statuses
    made.stops("destroy.sh", "")
    assert made.state and made.linode.lists["lke/clusters"]
    made.ok("destroy.sh")
    assert not made.linode.lists["lke/clusters"]


@pytest.mark.parametrize("i", ["", "0", "1/../2", "1 2", "*", "5?x", "../volumes/5"])
def test_the_only_way_to_delete_takes_one_id(s, i):
    got = subprocess.run(["bash", "-c", '. "$0/lib.sh"; remove_cluster "$1"', HERE, i], capture_output=True, text=True,
                         env={"PATH": os.environ["PATH"], "HOME": str(s.dir), "LINODE_TOKEN": TOKEN, "LINODE_API": s.linode.address, "LOOPSTRATA_CLUSTER_DIR": str(s.dir)})
    assert got.returncode != 0 and "STOP" in got.stderr and not s.linode.calls


def test_nothing_else_deletes_at_linode():
    for path in HERE.glob("*.sh"):
        found = [line for line in path.read_text().splitlines() if "request DELETE" in line or "-X DELETE" in line or "--request DELETE" in line]
        assert found == (['    request DELETE "lke/clusters/$1"'] if path.name == "lib.sh" else []), path
        assert "curl" not in path.read_text() or path.name in ("lib.sh", "image.sh", "install.sh", "up.sh", "broker-tests.sh", "questions.sh", "driver.sh", "suspend.sh"), path


# Where things go

@pytest.mark.parametrize("address", ["https://example.net", "http://api.linode.com", "http://127.0.0.1:80@example.net", "https://api.linode.com.example.net"])
def test_the_token_is_not_sent_elsewhere(s, address):
    s.stops("create.sh", "LINODE_API may only be", LINODE_API=address)


def test_nothing_is_kept_in_the_repository(s):
    inside = HERE / "kept"
    try:
        s.stops("create.sh", "is in the repository", LOOPSTRATA_CLUSTER_DIR=str(inside))
    finally:
        if inside.exists():
            inside.rmdir()
    assert not s.linode.calls


@pytest.mark.parametrize("folder", ["/tmp", "/var/tmp"])
def test_the_record_is_not_kept_in_a_temporary_folder(s, folder):
    s.put("curl", "exit 1")                                                     # so that nothing could reach Linode
    with tempfile.TemporaryDirectory(dir=folder) as d:
        s.stops("create.sh", "is a temporary folder", LOOPSTRATA_CLUSTER_DIR=d, LINODE_API=None)
    assert not s.log.exists() or "curl" not in s.log.read_text()


def test_the_cost_needs_no_token(s):
    out = s.ok("cost.sh", LINODE_TOKEN=None)
    assert "2 nodes g6-standard-4 in sg-sin-2: 0.0720 an hour each" in out and "USD 0.147 an hour, 3.53 a day" in out and "until destroy.sh" in out
    assert "0.1010 an hour each" in s.ok("cost.sh", REGION="br-gru")
    assert s.linode.tokens == {None}
    s.stops("cost.sh", "isn't in the price list", NODE_TYPE="g6-none")


# On a real API server

@pytest.fixture
def cluster(made, api_server):  # noqa: F811
    """The scripts, with a cluster whose API is real and whose nodes are only written down."""
    config = api_server("config", "view", "--raw", "-o", "json").stdout
    (made.dir / "kubeconfig").write_text(config)
    (made.bin / "kubectl").unlink()
    (made.bin / "kubectl").symlink_to(pathlib.Path(os.environ["KUBEBUILDER_ASSETS"]) / "kubectl")
    made.api = api_server
    return made


def node(api, name, kernel="6.12.48+deb13-amd64", cpu="3920m", memory="6900000Ki", arch="amd64"):
    api("delete", "node", name, "--ignore-not-found")
    assert api("create", "-f", "-", stdin=json.dumps({"apiVersion": "v1", "kind": "Node", "metadata": {"name": name}})).returncode == 0
    info = {k: "" for k in ("machineID", "systemUUID", "bootID", "osImage", "kubeletVersion", "kubeProxyVersion", "operatingSystem")}
    got = api("patch", "node", name, "--subresource=status", "--type=merge", "-p", json.dumps({"status": {
        "allocatable": {"cpu": cpu, "memory": memory, "ephemeral-storage": "149000000000", "pods": "110"},
        "nodeInfo": {**info, "kernelVersion": kernel, "containerRuntimeVersion": "containerd://2.2.0", "architecture": arch}}}))
    assert got.returncode == 0, got.stderr


def applied(api, text):
    got = api("apply", "--server-side", "--force-conflicts", "--validate=strict", "-f", "-", stdin=text)
    assert got.returncode == 0, got.stderr


def test_preflight(cluster):
    api = cluster.api
    applied(api, '{"apiVersion": "storage.k8s.io/v1", "kind": "CSIDriver", "metadata": {"name": "linodebs.csi.linode.com"}}')
    node(api, "one")
    node(api, "two")
    out = cluster.ok("preflight.sh")
    assert "FAIL" not in out and "2 of 2" in out and "podcertificaterequests" in out
    assert "NOTE  network plugin: none that is known" in out and "NOTE  issuer of service accounts' tokens: https://" in out     # neither stops it
    applied(api, '{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": "calico-system"}}')
    applied(api, json.dumps({"apiVersion": "apps/v1", "kind": "DaemonSet", "metadata": {"name": "calico-node", "namespace": "calico-system"}, "spec": {
        "selector": {"matchLabels": {"a": "b"}}, "template": {"metadata": {"labels": {"a": "b"}}, "spec": {"containers": [{"name": "c", "image": "c"}]}}}}))
    assert "NOTE  network plugin: daemonset.apps/calico-node" in cluster.ok("preflight.sh")

    for new in ("6.6.23", "6.6.137-x86_64", "6.7.0", "7.0"):
        node(api, "two", kernel=new)
        assert "FAIL" not in cluster.ok("preflight.sh"), new
    for bad, what in (*(({"kernel": old}, "two: Linux 6.7, or 6.6.23, or newer") for old in ("6.1.0-37-amd64", "5.15", "6.6.22", "6.5.99", "6.6")), ({"arch": "arm64"}, "two: amd64"),
                      ({"cpu": "1200m"}, "two can allocate"), ({"memory": "3500Mi"}, "all nodes together")):
        node(api, "two", **bad)
        got = cluster.run("preflight.sh")
        assert got.returncode != 0 and f"FAIL  {what}" in got.stdout and got.stdout.count("FAIL") == 1, got.stdout + got.stderr


def test_the_cluster_is_emptied_from_inside(cluster):
    """No controller runs here, so nothing goes. But the API server takes what destroy.sh asks, and marks the right things."""
    api, linode = cluster.api, cluster.linode
    linode.kubeconfig = (cluster.dir / "kubeconfig").read_text()
    for ns in ("with-claim", "with-balancer", "with-neither"):
        applied(api, json.dumps({"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": ns}}))
    for name, source in (("linode", {"csi": {"driver": "linodebs.csi.linode.com", "volumeHandle": "1-pvc"}}), ("other", {"csi": {"driver": "example.net", "volumeHandle": "1"}})):
        applied(api, json.dumps({"apiVersion": "v1", "kind": "PersistentVolume", "metadata": {"name": name}, "spec": {
            "capacity": {"storage": "1Gi"}, "accessModes": ["ReadWriteOnce"], "persistentVolumeReclaimPolicy": "Retain", **source}}))
    applied(api, json.dumps({"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": {"name": "c", "namespace": "with-claim"}, "spec": {
        "accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}}}))
    applied(api, json.dumps({"apiVersion": "v1", "kind": "Service", "metadata": {"name": "s", "namespace": "with-balancer"}, "spec": {"type": "LoadBalancer", "ports": [{"port": 80}]}}))
    ours = volume(cluster)
    cluster.stops("destroy.sh", f"these don't go: volume {ours}")
    gone = {n["metadata"]["name"] for n in json.loads(api("get", "namespaces", "-o", "json").stdout)["items"] if n["metadata"].get("deletionTimestamp")}
    assert gone == {"with-claim", "with-balancer"}
    policies = {p["metadata"]["name"]: p["spec"]["persistentVolumeReclaimPolicy"] for p in json.loads(api("get", "persistentvolumes", "-o", "json").stdout)["items"]}
    assert policies == {"linode": "Delete", "other": "Retain"}


def test_the_api_server_accepts_the_manifests(cluster):
    api = cluster.api
    for namespace in ("ate-system", "network-check"):
        applied(api, json.dumps({"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": namespace}}))
    for name in ("registry.yaml", "network-check.yaml"):
        applied(api, (HERE / name).read_text())
    applied(api, (HERE / "storage.yaml").read_text().replace("NAME", cluster.state["name"]))
    got = json.loads(api("get", "storageclass", "throwaway", "-o", "json").stdout)
    assert got["reclaimPolicy"] == "Delete" and got["parameters"] == {"linodebs.csi.linode.com/volumeTags": cluster.state["name"]}


# The tests and the questions, against a stand-in for Substrate

@pytest.fixture
def tests(made):
    (made.dir / "bin").mkdir()
    (made.bin / "kubectl").unlink()
    for path in (made.bin / "kubectl", *(made.dir / "bin" / n for n in ("kubectl-ate", "broker-test", "crane"))):
        path.write_text(f"#!{sys.executable}\n" + (HERE / "fake_substrate.py").read_text())
        path.chmod(0o755)
    made.change(image="localhost:5001/broker-test@sha256:" + "a" * 64)
    made.proxies = lambda: subprocess.run(["pgrep", "-f", f"{made.dir}/bin/kubectl-ate"], capture_output=True, text=True).stdout
    made.ok_kubectl = lambda *args: subprocess.run([made.bin / "kubectl", *args], env={"LOOPSTRATA_CLUSTER_DIR": str(made.dir), "PATH": os.environ["PATH"]}, capture_output=True, text=True, check=True).stdout
    made.results = lambda: "".join(p.read_text() for p in sorted((made.dir / "results").iterdir()))
    return made


def test_the_brokers_tests_pass_and_are_written_down(tests):
    tests.ok("broker-tests.sh")
    results = tests.results()
    assert sorted(line for line in results.splitlines() if line.startswith("RESULT")) == ["RESULT load: PASSED", "RESULT proof: PASSED", "RESULT streams: PASSED"]
    end = time.monotonic() + 5
    while tests.proxies() and time.monotonic() < end:                           # the script tells them to stop, and doesn't wait
        time.sleep(0.1)
    assert not tests.proxies()                                                  # none goes on after the script
    assert "Kubernetes v1.37.1, Substrate 1.1.0 (envoy)" in results and "\ngVisor 20261207.3\n" in results and "stopped (crash): pod/broker-1" in results


def test_the_tests_take_the_worker_of_this_release(tests):
    old = "ghcr.io/agent-substrate/substrate/ateworker-gvisor:v1.0.1@sha256:" + "b" * 64
    tests.change(worker=old)
    tests.ok("broker-tests.sh", "proof")
    worker = tests.state["worker"]
    assert re.fullmatch(r"ghcr\.io/agent-substrate/substrate/ateworker-gvisor:" + re.escape(SOURCE.removeprefix("substrate-")) + r"@sha256:[0-9a-f]{64}", worker)
    applied = (tests.dir / "applied").read_text()
    assert worker in applied and old not in applied


def test_a_replica_can_also_end_in_order(tests):
    assert "stopped (replace): pod/broker-1" in tests.ok("broker-tests.sh", "load", BROKER_STOP="replace")
    tests.stops("broker-tests.sh", "BROKER_STOP is crash or replace", "load", BROKER_STOP="kill")


def test_a_failed_test_fails(tests):
    got = tests.run("broker-tests.sh", "proof", FAKE="refuses")
    assert got.returncode != 0 and "RESULT proof: FAILED" in got.stdout
    tests.stops("broker-tests.sh", "no test called prof", "prof")
    tests.stops("broker-tests.sh", "set BROKER_NAME", "encryption")


def test_one_sandbox_that_passes_is_not_enough(tests):
    for name in ("proof", "load"):
        got = tests.run("broker-tests.sh", name, FAKE="two-is-away")
        assert got.returncode != 0 and f"RESULT {name}: FAILED" in got.stdout and "PASSED: " in got.stdout, got.stdout


def test_a_proof_without_ids_is_no_proof(tests):
    for script, name in (("broker-tests.sh", "proof"), ("broker-tests.sh", "streams"), ("broker-tests.sh", "load"), ("questions.sh", "warm"), ("questions.sh", "policy")):
        got = tests.run(script, name, FAKE="no-seal", RUNS="1")
        assert got.returncode != 0 and "STOP" in got.stderr and "made" in got.stderr, got.stdout + got.stderr
        assert "PASSED" not in got.stdout and "ANSWER" not in got.stdout


def test_half_a_pair_of_keys_is_made_again(tests):
    (tests.dir / "broker.key").write_text("the old one")
    assert "RESULT proof: PASSED" in tests.ok("broker-tests.sh", "proof")
    assert (tests.dir / "broker.key").read_text() == (tests.dir / "broker.pub").read_text() == "made up"


def test_the_number_of_checks_counts(tests):
    got = tests.run("broker-tests.sh", "load", FAKE="fewer-checks")
    assert got.returncode != 0 and "expected checks that pass: 5 5. Saw: 4 4" in got.stdout and "RESULT load: FAILED" in got.stdout


def test_a_replica_that_cant_be_stopped_is_said(tests):
    for how in ("crash", "replace"):
        got = tests.run("broker-tests.sh", "load", FAKE="no-delete", BROKER_STOP=how)
        assert got.returncode != 0 and "FAILED: no replica was stopped" in got.stdout and "RESULT load: FAILED" in got.stdout
        assert "made to fail" in got.stderr


def test_the_encryption(tests):
    for name in ("cert", "key"):
        (tests.dir / name).write_text("made up")
    env = {"BROKER_NAME": "broker.example.net", "BROKER_CERT": str(tests.dir / "cert"), "BROKER_CERT_KEY": str(tests.dir / "key")}
    tests.stops("broker-tests.sh", "has to lead to 10.128.1.2 inside the cluster, and leads to '203.0.113.5'", "encryption", **env)
    assert "RESULT encryption: PASSED" in tests.ok("broker-tests.sh", "encryption", FAKE="named", **env)
    applied = [d for d in yaml.safe_load_all((tests.dir / "applied").read_text()) if d]
    broker = next(d for d in applied if (d["kind"], d["metadata"]["name"]) == ("Deployment", "broker-tls"))["spec"]
    container = broker["template"]["spec"]["containers"][0]
    assert broker["selector"]["matchLabels"] == broker["template"]["metadata"]["labels"] == {"app": "broker-tls"}     # the first broker's Service leaves it out
    policy = json.loads((tests.dir / "fake.json").read_text())["policies"]["one-tls"]["rules"]
    assert policy[0]["https"]["hostnames"] == ["broker.example.net"] and policy[1]["http"]["hostnames"][0] == "upstream.broker-test.svc"
    assert "-tls-cert=/run/tls/tls.crt" in container["args"] and container["readinessProbe"]["httpGet"]["scheme"] == "HTTPS"


def test_a_sandbox_can_look_up_every_name_in_its_policy():
    """Substrate's DNS relay refuses names that the policy doesn't have, and the cluster's DNS knows only the long ones."""
    rules = yaml.safe_load((ROOT / "tests" / "broker" / "deploy" / "egress.yaml").read_text())["rules"]
    for rule in rules:
        hosts = next(iter(rule.values()))["hostnames"]
        assert hosts[0].endswith(".svc") and hosts[1:] == [f"{hosts[0]}.cluster.local"]
    template = yaml.safe_load((ROOT / "tests" / "broker" / "deploy" / "template.yaml").read_text())
    used = {e["value"].removeprefix("http://") for e in template["containers"][0]["env"] if e["value"].startswith("http://")}
    assert used == {next(iter(r.values()))["hostnames"][0] for r in rules}


@pytest.mark.parametrize("question,plays,why", [
    ("warm", "breaks", "the connection to it broke off"),
    ("healthz", "no-reply", "the call got no reply"),
    ("healthz", "never-healthy", "doesn't even reach one that is awake"),
    ("policy", "breaks", "the connection to the sandbox broke off"),
    ("policy", "always-cuts", "don't last without a change either"),
    ("policy", "never-applied", "the policy wasn't seen to work"),
    ("usage", "no-collector", "not even the changes of state arrived"),
    ("usage", "not-written", "the worker wrote none"),
    ("port", "any-port", "or port 80 answers too"),
])
def test_what_proves_nothing_is_no_answer(tests, question, plays, why):
    got = tests.run("questions.sh", question, FAKE=plays, RUNS="1", USAGE_WAIT="0", POLICY_TRIES="3")
    assert got.returncode != 0 and "NO ANSWER" in got.stdout and why in got.stdout, got.stdout + got.stderr
    assert "\nANSWER" not in got.stdout and why in tests.results()
    if question == "policy":
        assert len(json.loads((tests.dir / "fake.json").read_text())["policies"]["one"]["rules"]) == 2


@pytest.mark.parametrize("question,plays,answer", [
    ("cold", "", "ANSWER cold start: half within "),
    ("warm", "", "ANSWER warm start without a network: YES"),
    ("warm", "no-golden", "ANSWER warm start without a network: NO, Substrate made no warm snapshot"),
    ("warm", "refuses", "ANSWER warm start without a network: NO, it starts, but then doesn't work"),
    ("healthz", "", "asleep: YES (HTTP 503)"),
    ("healthz", "wakes", "asleep: NO, it wakes it (HTTP 200)"),
    ("policy", "", "open connections: NO, both"),
    ("policy", "cuts", "open connections: YES, both"),
    ("usage", "", "records arrive: YES"),
    ("usage", "silent", "records arrive: NO"),
    ("port", "", "than 80: YES, and a request there doesn't wake"),
    ("port", "wakes", "than 80: YES, and a request there wakes"),
    ("port", "only-80", "than 80: NO (HTTP 503)"),
])
def test_each_question_gets_its_answer(tests, question, plays, answer):
    out = tests.ok("questions.sh", question, FAKE=plays, RUNS="2", USAGE_WAIT="0")
    assert answer in out and answer in tests.results()
    if question == "usage" and not plays:
        assert "1 usage records written, 2 arrived at the collector, with 1 changes of state" in out
    if question == "policy":
        assert "stopped after 1 tries, within " in out and "word for it: FAIL  the placeholder gets my own name: saw 403" in out
        policy = json.loads((tests.dir / "fake.json").read_text())["policies"]["one"]
        assert len(policy["rules"]) == 2                                       # and it's put back


@pytest.mark.parametrize("question,plays,answer", [
    ("identity", "", "opens a tunnel: YES, if the router's list has its account, and only then"),
    ("identity", "never-lets-in", "opens a tunnel: NO"),
    ("identity", "lets-all-in", "the router lets in accounts that aren't on its list"),
    ("once", "", "dies in the middle: YES"),
    ("once", "repeats", "dies in the middle: NO, 2 times"),
    ("dead", "", "without an answer for up to 0 s"),
    ("dead", "hangs", "without an answer for up to 0.1 s"),
    ("dead", "starts-late", "without an answer for up to 0 s"),
    ("late", "wakes", "that was just suspended: YES"),
    ("late", "", "that was just suspended: not seen in 6 tries"),
    ("late", "answers-anyway", "that was just suspended: not seen in 6 tries"),
    ("replaced", "", "with a longer --drain-timeout: NO"),
    ("replaced", "obeys", "with a longer --drain-timeout: YES"),
    ("silence", "", "after 4 min 50 s of silence: YES. After 6 min: NO"),
    ("longer", "", "after 4 min 50 s of silence: YES. After 6 min: NO"),
    ("longer", "obeys", "after 4 min 50 s of silence: YES. After 6 min: YES"),
])
def test_each_question_of_the_proxy_gets_its_answer(tests, question, plays, answer):
    before = json.loads(tests.ok_kubectl("-n", "ate-system", "get", "deployment", "atenet-router"))["spec"]
    out = tests.ok("proxy-questions.sh", question, FAKE=plays, WAITS="0")
    assert answer in out and answer in tests.results()
    assert json.loads(tests.ok_kubectl("-n", "ate-system", "get", "deployment", "atenet-router"))["spec"] == before      # the router's flags are as they were


def test_a_client_that_says_nothing_stops_the_question(tests):
    tests.stops("proxy-questions.sh", "gave no answer", "dead", FAKE="gives-nothing", WAITS="0")


def test_a_client_that_is_cut_off_is_no_answer(tests):
    got = tests.run("proxy-questions.sh", "longer", FAKE="cut-off", WAITS="0")
    assert got.returncode != 0 and "NO ANSWER  a long silence" in got.stdout and "\nANSWER" not in got.stdout, got.stdout + got.stderr


# Beside a real agent-proxy

def router(tests):
    return json.loads(tests.ok_kubectl("-n", "ate-system", "get", "deployment", "atenet-router"))["spec"]


def lets_in(tests):
    """The router has agent-proxy's account on its list, as on a cluster with a real one."""
    whole = json.loads(tests.ok_kubectl("-n", "ate-system", "get", "deployment", "atenet-router"))
    whole["metadata"].pop("resourceVersion")
    whole["spec"]["template"]["spec"]["containers"][0]["args"][1] += ",spiffe://cluster.local/ns/loopstrata-proxy/sa/agent-proxy"
    (tests.dir / "router").write_text(json.dumps(whole))
    tests.ok_kubectl("replace", "-f", str(tests.dir / "router"))


def sandboxes(tests, **env):
    """What sandboxes.sh needs, with a stand-in for Go."""
    tests.put("go", 'for a; do [ "${last-}" != -o ] || echo made up >"$a"; last=$a; done')
    assets = tests.dir.parent / "envtest"
    assets.mkdir()
    for name in ("kube-apiserver", "etcd"):
        (assets / name).write_text("made up")
        (assets / name).chmod(0o755)
    return tests.run("sandboxes.sh", "Death", ENVTEST=str(assets), **env)


def changed(tests):
    path = tests.dir / "changed"
    return path.read_text().splitlines() if path.exists() else []


def test_the_proxys_own_code_runs_beside_a_real_proxy(tests):
    lets_in(tests)
    before = router(tests)
    got = sandboxes(tests, FAKE="real-proxy")
    assert got.returncode == 0 and "PASS  Death" in got.stdout and "arrived 1 time(s)" in got.stdout, got.stdout + got.stderr
    patched, removed = changed(tests)                                           # neither the namespace nor the account is made again
    assert " patch deployment test-client " in patched and " delete deployment/test-client " in removed
    assert "agent-proxy" not in patched + removed and router(tests) == before
    applied = [d for d in yaml.safe_load_all((tests.dir / "applied").read_text()) if d and "loopstrata-proxy" in (d["metadata"]["name"], d["metadata"].get("namespace"))]
    assert {(d["kind"], d["metadata"]["name"]) for d in applied} == {("ServiceAccount", "stranger"), ("Deployment", "test-client"), ("Deployment", "stranger"), ("NetworkPolicy", "test-client")}
    # The real Service has the label app=agent-proxy. A pod of the test with that label would get users' messages.
    pods = {d["metadata"]["name"]: d["spec"]["template"] for d in applied if d["kind"] == "Deployment"}
    assert {n: p["metadata"]["labels"] for n, p in pods.items()} == {n: {"app": n} for n in ("test-client", "stranger")}
    assert pods["test-client"]["spec"]["serviceAccountName"] == "agent-proxy"


def test_the_proxys_own_code_leaves_a_real_proxys_router_alone(tests):
    before = router(tests)
    got = sandboxes(tests, FAKE="real-proxy")
    assert got.returncode != 0 and "STOP  a real agent-proxy is on this cluster" in got.stderr, got.stdout + got.stderr
    assert router(tests) == before and any(" delete deployment/test-client " in c for c in changed(tests))


def test_without_a_real_proxy_its_own_code_changes_the_router_and_sets_it_back(tests):
    before = router(tests)
    got = sandboxes(tests)
    assert got.returncode == 0, got.stdout + got.stderr
    made = changed(tests)
    assert "create namespace loopstrata-proxy" in made and "-n loopstrata-proxy create serviceaccount agent-proxy" in made
    assert router(tests) == before


@pytest.mark.parametrize("plays,why", [("real-proxy", "STOP  a real agent-proxy is on this cluster"), ("no-api", "made to fail")])
def test_the_proxys_questions_stop_beside_a_real_proxy(tests, plays, why):
    lets_in(tests)
    before = router(tests)
    got = tests.run("proxy-questions.sh", FAKE=plays, WAITS="0")
    assert got.returncode != 0 and why in got.stderr, got.stdout + got.stderr
    assert router(tests) == before and not changed(tests) and not (tests.dir / "applied").exists()          # it stopped before it made anything
