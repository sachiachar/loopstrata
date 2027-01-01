"""The images that Loopstrata has published: which are releases, which are daily images for tests, and which daily ones may go.

  python3 src/release/images.py                  list them, as Markdown, from the public registry. It needs no sign-in
  python3 src/release/images.py --old            show what a clean-up would delete now. It needs GitHub's gh, signed in, with read:packages
  python3 src/release/images.py --delete-old     delete that. Only the workflow images.yaml does this, once a day

A release's images stay always. A daily image stays until 30 days after the release that follows it. So a release deletes nothing.

It uses only Python's standard library, and Python 3.9 or newer.
"""
import argparse
import datetime
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor

REPOSITORY = os.environ.get("GITHUB_REPOSITORY", "sachiachar/loopstrata").lower()
PROGRAMS = ["controller", "reader", "agent-proxy", "identity-broker"]
KEEP = datetime.timedelta(days=30)
RELEASE = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+")
DAILY = re.compile(r"[0-9]+\.[0-9]+\.[0-9]+-dev\.[0-9]{8}(\.[0-9]+)?")
ACCEPT = "application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json"
ANNOTATION = "org.opencontainers.image."


class Refused(Exception):
    """What the registry or GitHub didn't answer. Nothing is deleted then."""


def when(text):
    """A time such as 2026-12-31T00:58:59.627Z, to the second."""
    return datetime.datetime.strptime(text[:19] + "+0000", "%Y-%m-%dT%H:%M:%S%z")


class Registry:
    """One package of ghcr.io, read as anyone can."""

    def __init__(self, package):
        self.name, self.token = f"{REPOSITORY}/{package}", None

    def get(self, path, **headers):
        try:
            with urllib.request.urlopen(urllib.request.Request("https://ghcr.io" + path, headers=headers), timeout=30) as answer:
                return json.load(answer), answer.headers
        except urllib.error.HTTPError as e:
            if e.code in (401, 403, 404):
                return None, e.headers
            raise Refused(f"ghcr.io{path}: {e}") from e
        except (OSError, ValueError) as e:
            raise Refused(f"ghcr.io{path}: {e}") from e

    def ask(self, path, **headers):
        if self.token is None:
            answer, _ = self.get(f"/token?scope=repository:{self.name}:pull")
            self.token = (answer or {}).get("token", "")
        return self.get(path, Authorization=f"Bearer {self.token}", **headers)

    def tags(self):
        """Every tag. None if nobody can see the package without a sign-in, or if there's none."""
        path, found = f"/v2/{self.name}/tags/list?n=1000", []
        while path:
            answer, headers = self.ask(path)
            if answer is None:
                return None
            found += answer.get("tags") or []
            following = re.match(r'<([^>]+)>; rel="next"', headers.get("link") or "")
            path = following and following[1]
        return found

    def manifest(self, ref):
        """The manifest of a tag or a digest, and its digest."""
        answer, headers = self.ask(f"/v2/{self.name}/manifests/{ref}", Accept=ACCEPT)
        if answer is None:
            raise Refused(f"{self.name}: the registry has no {ref}")
        return answer, headers["docker-content-digest"]


def attestation(digest):
    """The tag under which the registry keeps the attestation of an image."""
    return digest.replace(":", "-")


def published(package):
    """The images of a package, by digest: their tags, commit and time. None if nobody can see the package."""
    registry = Registry(package)
    tags = registry.tags()
    if tags is None:
        return None
    found = {}
    named = [t for t in tags if not t.startswith("sha256-")]
    with ThreadPoolExecutor(8) as pool:
        for tag, (manifest, digest) in zip(named, pool.map(registry.manifest, named)):
            notes = manifest.get("annotations") or {}
            image = found.setdefault(digest, {"tags": [], "commit": notes.get(ANNOTATION + "revision", ""), "at": notes.get(ANNOTATION + "created")})
            image["tags"].append(tag)
        # Images before this script have no time of their own. The time of their attestation is some seconds later.
        older = [d for d, image in found.items() if not image["at"] and attestation(d) in tags]
        for digest, (manifest, _) in zip(older, pool.map(registry.manifest, map(attestation, older))):
            times = [(m.get("annotations") or {}).get(ANNOTATION + "created") for m in manifest.get("manifests", [])]
            found[digest]["at"] = min(filter(None, times), default=None)
    return found


def rows(images, version):
    """A row for each image of each program, the newest first."""
    out = []
    for order, program in enumerate(PROGRAMS):
        for digest, image in (images[program] or {}).items():
            names = [t for t in image["tags"] if version.fullmatch(t)]
            moving = [t for t in image["tags"] if t in ("latest", "main")]
            out.append({"program": program, "digest": digest, "commit": image["commit"][:12], "at": image["at"] or "", "order": order,
                        "version": " ".join([f"`{n}`" for n in names] or [f"`{t}`" for t in image["tags"] if t.startswith("sha-")]) + "".join(f", now `{m}`" for m in moving)})
    # The images of one run are together: they're of one commit, and the programs are built side by side.
    newest = {}
    for r in out:
        newest[r["commit"]] = max(newest.get(r["commit"], ""), r["at"])
    return sorted(out, key=lambda r: (newest[r["commit"]], r["commit"], -r["order"]), reverse=True)


def until(row, releases):
    """How long a daily image stays: 30 days from the first release after it."""
    after = [when(i["at"]) for i in (releases or {}).values() if i["at"] and any(map(RELEASE.fullmatch, i["tags"])) and i["at"] >= row["at"]]
    return f"{min(after) + KEEP:%Y-%m-%d}" if after and row["at"] else "30 days after the next release"


def catalogue(releases, daily):
    """The list of all images, as Markdown."""
    address = f"ghcr.io/{REPOSITORY}/"
    lines = ["# Published images", "", "Pull an image by its digest: `<image>@<digest>`. The times are in UTC."]
    for title, images, suffix, version, text in (
            ("Releases", releases, "", RELEASE, "For use. They stay always."),
            ("Daily images", daily, "-daily", DAILY, "The top of `main` on that day, for tests only. A release doesn't delete them.")):
        lines += ["", f"## {title}", "", text, ""]
        found = rows(images, version)
        if found:
            last = " Stays until |" if suffix else ""
            lines += ["| Version | Published | Commit | Image | Digest |" + last, "|---|---|---|---|---|" + ("---|" if suffix else "")]
            for r in found:
                end = f" {until(r, releases[r['program']])} |" if suffix else ""
                lines.append(f"| {r['version']} | {r['at'][:16].replace('T', ' ')} | `{r['commit']}` | `{address}{r['program']}{suffix}` | `{r['digest']}` |" + end)
        for program in PROGRAMS:
            if not images[program]:
                lines += ["", f"`{address}{program}{suffix}` has no image that everyone can pull."]
    return "\n".join(lines) + "\n"


def expired(daily, releases, now, manifest):
    """The versions of a daily package that may go. Both lists are GitHub's: each version has a digest, a time and tags.

    A version may go once a release that is newer than it is 30 days old. `main` never goes: the next day's run compares with it, and a package
    without any image would be made anew, and perhaps be private. An image is several versions: a list, an image for each platform, and the
    attestations of the list and of each platform. A newer image can have one of an older image's parts. So what's kept is read first, and nothing that it names goes.
    """
    past = [v["at"] for v in releases if any(map(RELEASE.fullmatch, v["tags"])) and v["at"] <= now - KEEP]
    if not past:
        return []
    there = {v["digest"]: v for v in daily}
    by_tag = {t: v["digest"] for v in daily for t in v["tags"]}
    keep = {d for d, v in there.items() if v["at"] >= max(past) or "main" in v["tags"]}
    if len(keep) == len(there):
        return []
    todo, parts = sorted(keep, key=lambda d: not there[d]["tags"]), set()      # the lists have tags, and their parts have none
    for digest in todo:
        found = set()
        if digest not in parts:
            named = manifest(digest)
            found = ({m["digest"] for m in named.get("manifests", [])} | {(named.get("subject") or {}).get("digest")}) & set(there)
        parts |= found
        keep |= parts
        for signed in filter(None, (by_tag.get(attestation(d)) for d in [digest, *sorted(found)])):
            if signed not in keep:
                todo.append(signed)
                keep.add(signed)
    # What has a tag goes first. If the clean-up stops half-way, no tag leads to an image with parts missing, and the next one goes on.
    return sorted((v for d, v in there.items() if d not in keep), key=lambda v: not v["tags"])


def gh(*arguments):
    return subprocess.run(["gh", "api", *arguments], capture_output=True, text=True, timeout=300)


def versions(owner, package):
    """What GitHub has of a package, or nothing if there's none."""
    path = f"{owner}/packages/container/{urllib.parse.quote(REPOSITORY.split('/')[1] + '/' + package, safe='')}/versions"
    done = gh("--paginate", f"{path}?per_page=100", "--jq", ".[] | {id, digest: .name, at: .created_at, tags: .metadata.container.tags}")
    if done.returncode:
        if "HTTP 404" in done.stderr:
            return path, []
        raise Refused(f"{package} can't be read: {done.stderr.strip()}")
    found = [json.loads(line) for line in done.stdout.splitlines() if line.strip()]
    return path, [v | {"at": when(v["at"])} for v in found]


def clean(delete, now):
    owner = ("orgs/" if os.environ.get("OWNER_TYPE") == "Organization" else "users/") + REPOSITORY.split("/")[0]
    for program in PROGRAMS:
        path, daily = versions(owner, f"{program}-daily")
        _, releases = versions(owner, program)
        registry = Registry(f"{program}-daily")
        old = expired(daily, releases, now, lambda digest: registry.manifest(digest)[0])
        for v in old:
            if delete:
                done = gh("--method", "DELETE", f"{path}/{v['id']}")
                if done.returncode:
                    raise Refused(f"{program}-daily: {v['digest']} wasn't deleted: {done.stderr.strip()}")
            print(f"{program}-daily: {'deleted' if delete else 'would delete'} {v['digest']} of {v['at']:%Y-%m-%d} {' '.join(v['tags'])}".rstrip())
        print(f"{program}-daily: {len(old)} of {len(daily)} parts are old, and {len(daily) - len(old)} stay")


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    choice = parser.add_mutually_exclusive_group()
    choice.add_argument("--old", action="store_true", help="show what a clean-up would delete now")
    choice.add_argument("--delete-old", action="store_true", help="delete it")
    given = parser.parse_args()
    try:
        if given.old or given.delete_old:
            clean(given.delete_old, datetime.datetime.now(datetime.timezone.utc))
        else:
            print(catalogue({p: published(p) for p in PROGRAMS}, {p: published(f"{p}-daily") for p in PROGRAMS}), end="")
    except Refused as e:
        sys.exit(f"error: {e}")


if __name__ == "__main__":
    main()
