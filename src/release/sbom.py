"""The SBOM of a published image: the list of the software parts in it, in the format SPDX. An image has one for each platform.

  python3 src/release/sbom.py make  <program> <image>@<digest> <index> <folder>    make them with Trivy, and check them
  python3 src/release/sbom.py check <program> <image>@<digest> <index> <folder>    only check them, and print each platform's digest

<index> is a file with the image's manifest, byte for byte: docker buildx imagetools inspect --raw <image>@<digest>

images.yaml runs `make` in a job without rights, and `check` in the job that signs. So that job trusts neither Trivy nor the files.
It uses only Python's standard library, and Python 3.11 or newer.
"""
import argparse
import hashlib
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "src"))          # `python3 -I` doesn't add it
from release import vulnerabilities            # noqa: E402

Refused = vulnerabilities.Refused
MODULES = {"controller": "controller", "reader": "controller", "agent-proxy": "proxy", "identity-broker": "broker"}     # the folder in src/ of each program
PLATFORMS = {"amd64", "arm64"}                 # images.yaml has a step for each, which signs


def platforms(image, index):
    """The digest of each platform's own image. `index` is the bytes that the registry has for the whole image."""
    if image.partition("@")[2] != "sha256:" + hashlib.sha256(index).hexdigest():
        raise Refused(f"the index isn't the one of {image}")
    found = {m["platform"]["architecture"]: m["digest"] for m in json.loads(index).get("manifests", []) if m.get("platform", {}).get("os") == "linux"}
    if set(found) != PLATFORMS or not all(re.fullmatch(r"sha256:[0-9a-f]{64}", d) for d in found.values()):
        raise Refused(f"{image} is for {sorted(found)}, and not for {sorted(PLATFORMS)}")
    return found


def check(program, name, sbom, root=ROOT):
    """Is this the SBOM of this image, and does it have what we know is in it?"""
    if sbom.get("spdxVersion") != "SPDX-2.3" or not sbom.get("SPDXID"):
        raise Refused(f"{name}: not SPDX 2.3")
    if sbom.get("name") != name:
        raise Refused(f"{name}: the SBOM is of {sbom.get('name')}")
    parts = {"deb": set(), "golang": set()}
    for package in sbom.get("packages", []):
        for reference in package.get("externalRefs", []):
            kind = re.match(r"pkg:(deb|golang)/", reference.get("referenceLocator", ""))
            if kind:
                parts[kind[1]].add((package["name"], package.get("versionInfo", "").removeprefix("v")))
    if not parts["deb"]:
        raise Refused(f"{name}: no system packages")
    folder = root / "src" / MODULES[program]
    ours = {n for n, version in parts["golang"] if n.split("/")[0] == "loopstrata.org"}
    if f"loopstrata.org/{MODULES[program]}" not in ours:
        raise Refused(f"{name}: not the program {program}")
    go = re.search(r"^FROM .*\bgolang:(\d+\.\d+\.\d+)", (folder / "Dockerfile").read_text(), re.M)[1]
    wanted = vulnerabilities.go_mod((folder / "go.mod").read_text())
    found = {p for p in parts["golang"] if p[0] not in ours}
    if missing := {("stdlib", go)} - found:
        raise Refused(f"{name}: it lacks Go {missing.pop()[1]}")
    # go.mod also names what only another program or a test uses. So not all of it must be there, but something must.
    if not wanted & found:
        raise Refused(f"{name}: it has no module of go.mod")
    if program == "controller" and not any(n == "sigs.k8s.io/controller-runtime" for n, _ in wanted & found):
        raise Refused(f"{name}: it lacks controller-runtime in the version of go.mod")
    if other := found - wanted - {("stdlib", go)}:
        raise Refused(f"{name}: go.mod doesn't have {sorted(other)}")


def main():
    options = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    options.add_argument("do", choices=["make", "check"])
    options.add_argument("program", choices=sorted(MODULES))
    options.add_argument("image")
    options.add_argument("index", type=Path)
    options.add_argument("folder", type=Path)
    given = options.parse_args()
    try:
        found = platforms(given.image, given.index.read_bytes())
        for platform, digest in sorted(found.items()):
            name, path = f"{given.image.partition('@')[0]}@{digest}", given.folder / f"{platform}.spdx.json"
            if given.do == "make":
                given.folder.mkdir(parents=True, exist_ok=True)
                vulnerabilities.trivy("image", "--quiet", "--cache-backend=memory", "--skip-version-check", f"--platform=linux/{platform}",
                                      "--format=spdx-json", f"--output={path}", name)
            check(given.program, name, json.loads(path.read_text()))
    except (Refused, OSError, ValueError) as error:
        sys.exit(f"No SBOM: {error}")
    for platform, digest in sorted(found.items()):
        print(f"{platform}={digest}")


if __name__ == "__main__":
    main()
