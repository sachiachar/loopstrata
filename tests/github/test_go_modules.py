"""Do the Go modules use the same Kubernetes libraries? `replace` isn't inherited, so each module that uses the controller's has its own lines."""
import pathlib
import re

ROOT = pathlib.Path(__file__).parent.parent.parent
MODULES = ("controller", "proxy", "broker")


def replaced(module):
    text = (ROOT / "src" / module / "go.mod").read_text()
    return {name: version for name, to, version in re.findall(r"^\s*(?:replace )?(k8s\.io/\S+) => (\S+) (\S+)$", text, re.M) if name == to}


def test_the_modules_use_the_same_kubernetes_libraries():
    ours = replaced("controller")
    assert set(ours) == {f"k8s.io/{n}" for n in ("api", "apiextensions-apiserver", "apimachinery", "client-go", "kube-openapi")}
    for module in MODULES:
        assert replaced(module) == ours, f"src/{module}/go.mod: a new version goes in all three"


def test_they_are_one_release_and_no_pre_release():
    versions = {v for n, v in replaced("controller").items() if n != "k8s.io/kube-openapi"}     # that one has no releases
    assert len(versions) == 1 and re.fullmatch(r"v0\.\d+\.\d+", versions.pop())
