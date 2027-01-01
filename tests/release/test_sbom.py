"""src/release/sbom.py: which SBOM is good enough to sign."""
import hashlib
import json
import re
from pathlib import Path

import pytest

from release import sbom

ROOT = Path(__file__).parents[2]
NAME = "ghcr.io/o/r/controller@sha256:" + "a" * 64
GO = re.search(r"golang:([\d.]+)@", (ROOT / "src/controller/Dockerfile").read_text())[1]
RUNTIME = next(version for name, version in sbom.vulnerabilities.go_mod((ROOT / "src/controller/go.mod").read_text()) if name == "sigs.k8s.io/controller-runtime")

NET = next(version for name, version in sbom.vulnerabilities.go_mod((ROOT / "src/controller/go.mod").read_text()) if name == "golang.org/x/net")


def document(name=NAME, without=(), version="SPDX-2.3", **more):
    packages = {"tzdata": ("deb/debian", "2026f"), "loopstrata.org/controller": ("golang", None), "stdlib": ("golang", f"v{GO}"),
                "sigs.k8s.io/controller-runtime": ("golang", f"v{RUNTIME}")} | more
    return {"spdxVersion": version, "SPDXID": "SPDXRef-DOCUMENT", "name": name, "packages": [
        {"name": n, **({"versionInfo": v} if v else {}), "externalRefs": [{"referenceLocator": f"pkg:{kind}/{n}"}]}
        for n, (kind, v) in packages.items() if n not in without]}


def test_a_good_one():
    sbom.check("controller", NAME, document())
    sbom.check("reader", NAME, document(without=["sigs.k8s.io/controller-runtime"], **{"golang.org/x/net": ("golang", f"v{NET}")}))


@pytest.mark.parametrize("program, bad", [
    ("controller", document(name=NAME.replace("a" * 64, "b" * 64))),                # of another image
    ("controller", document(version="SPDX-3.0")),
    ("controller", {}),
    *(("controller", document(without=[n])) for n in ("tzdata", "loopstrata.org/controller", "stdlib", "sigs.k8s.io/controller-runtime")),
    ("controller", document(stdlib=("golang", "v1.0.0"))),
    ("controller", document(**{"sigs.k8s.io/controller-runtime": ("golang", "v0.1.0")})),
    ("controller", document(**{"example.net/other": ("golang", "v1.0.0")})),        # go.mod doesn't have it
    ("reader", document(without=["sigs.k8s.io/controller-runtime"])),               # no module at all
    ("controller", document(without=["sigs.k8s.io/controller-runtime"], **{"golang.org/x/net": ("golang", f"v{NET}")})),
    ("agent-proxy", document()),                                                    # of another program
])
def test_a_bad_one_is_refused(program, bad):
    with pytest.raises(sbom.Refused):
        sbom.check(program, NAME, bad)


def index(*architectures):
    data = json.dumps({"manifests": [{"digest": "sha256:" + a[0] * 64, "platform": {"os": "linux", "architecture": a}} for a in architectures]}).encode()
    return "ghcr.io/o/r/controller@sha256:" + hashlib.sha256(data).hexdigest(), data


def test_the_platforms():
    image, data = index("amd64", "arm64")
    assert set(sbom.platforms(image, data)) == {"amd64", "arm64"}


@pytest.mark.parametrize("image, data", [index("amd64"), index(), index("amd64", "arm64", "s390x"), (NAME, index("amd64", "arm64")[1]), ("no-digest", index("amd64", "arm64")[1])])
def test_another_index_is_refused(image, data):
    with pytest.raises(sbom.Refused):
        sbom.platforms(image, data)


@pytest.mark.parametrize("there", [True, False])
def test_the_program_prints_the_digests_only_if_each_is_good(tmp_path, monkeypatch, capsys, there):
    image, data = index("amd64", "arm64")
    (tmp_path / "index.json").write_bytes(data)
    for platform in ("amd64", "arm64")[:2 if there else 1]:
        (tmp_path / f"{platform}.spdx.json").write_text(json.dumps(document(name=f"ghcr.io/o/r/controller@sha256:{'a' * 64}")))
    monkeypatch.setattr(sbom.sys, "argv", ["sbom.py", "check", "controller", image, str(tmp_path / "index.json"), str(tmp_path)])
    if there:
        sbom.main()
        assert capsys.readouterr().out == f"amd64=sha256:{'a' * 64}\narm64=sha256:{'a' * 64}\n"
    else:
        with pytest.raises(SystemExit, match="No SBOM"):
            sbom.main()
        assert capsys.readouterr().out == ""


def test_no_sbom_if_trivy_fails(tmp_path, monkeypatch):
    image, data = index("amd64", "arm64")
    (tmp_path / "index.json").write_bytes(data)
    monkeypatch.setattr(sbom.vulnerabilities, "TRIVY", "false")
    monkeypatch.setattr(sbom.sys, "argv", ["sbom.py", "make", "controller", image, str(tmp_path / "index.json"), str(tmp_path / "out")])
    with pytest.raises(SystemExit, match="No SBOM"):
        sbom.main()
