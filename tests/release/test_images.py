"""src/release/images.py: which daily images may go, and the list of what's published. The registry and GitHub are stand-ins."""
import datetime
import json

import pytest

from release import images

NOW = datetime.datetime(2027, 2, 10, 3, 17, tzinfo=datetime.timezone.utc)


def ago(days):
    return NOW - datetime.timedelta(days=days)


def image(name, days, *tags, platforms=None):
    """An image as GitHub has it: the list, its platforms, and its attestation with a part of its own. And each one's manifest."""
    platforms = platforms or [f"sha256:{name}-amd64", f"sha256:{name}-arm64"]
    versions = [{"digest": f"sha256:{name}", "at": ago(days), "tags": [f"sha-{name}", *tags]},
                {"digest": f"sha256:{name}-signed", "at": ago(days), "tags": [f"sha256-{name}"]},
                *({"digest": d, "at": ago(days), "tags": []} for d in [*platforms, f"sha256:{name}-bundle"] if name in d)]
    manifests = {f"sha256:{name}": {"manifests": [{"digest": d} for d in platforms]},
                 f"sha256:{name}-signed": {"manifests": [{"digest": f"sha256:{name}-bundle"}]}}
    return versions, manifests


def goes(releases, *made, broken=()):
    """The digests that may go. `releases` is how many days ago each release came."""
    manifests = {k: v for _, m in made for k, v in m.items()}

    def read(digest):
        if digest in broken:
            raise images.Refused(digest)
        return manifests[digest]
    past = [{"digest": f"sha256:v{i}", "at": ago(d), "tags": [f"v0.{i}.0", "latest"]} for i, d in enumerate(releases)]
    return [v["digest"].removeprefix("sha256:") for v in images.expired([v for versions, _ in made for v in versions], past, NOW, read)]


WHOLE = {"old", "old-signed", "old-bundle", "old-amd64", "old-arm64"}


@pytest.mark.parametrize("releases, old, expected", [
    ([], 400, set()),                 # no release yet
    ([0], 400, set()),                # a release deletes nothing
    ([29.9], 400, set()),             # it's less than 30 days old
    ([30], 31, WHOLE),
    ([31], 30.5, set()),              # the image is older than 30 days, and no release came after it
    ([5, 50], 40, set()),             # the release after it is 5 days old
    ([5, 50], 60, WHOLE),
])
def test_a_daily_image_stays_until_30_days_after_the_next_release(releases, old, expected):
    assert set(goes(releases, image("old", old, "0.3.0-dev.20261231"), image("new", 0, "main"))) == expected


def test_only_a_release_counts():
    versions, manifests = image("old", 400)
    for tag in ("latest", "v0.3.0-rc.1", "sha-abc"):
        assert images.expired(versions, [{"digest": "sha256:r", "at": ago(90), "tags": [tag]}], NOW, manifests.get) == []


def test_the_image_main_never_goes():
    assert goes([40], image("old", 400, "main")) == []
    assert set(goes([40], image("old", 400), image("newest", 300, "main"))) == WHOLE


def test_what_a_newer_image_uses_stays():
    new = image("new", 0, "main", platforms=["sha256:old-amd64", "sha256:new-arm64"])
    assert set(goes([40], image("old", 90), new)) == WHOLE - {"old-amd64"}


def test_an_older_attestation_of_an_image_that_stays_does_too():
    versions, manifests = image("kept", 1, "main")
    for v in versions[1:]:
        v["at"] = ago(90)
    assert goes([40], (versions, manifests)) == []


def test_the_sbom_of_each_platform_goes_and_stays_with_its_image():
    """An SBOM is an attestation of one platform's image. It has a tag, and a part of its own."""
    def with_sbom(name, days, *tags):
        versions, manifests = image(name, days, *tags)
        versions += [{"digest": f"sha256:{name}-sbom", "at": ago(days), "tags": [f"sha256-{name}-amd64"]}, {"digest": f"sha256:{name}-list", "at": ago(days), "tags": []}]
        return versions, manifests | {f"sha256:{name}-sbom": {"manifests": [{"digest": f"sha256:{name}-list"}]}}
    gone = goes([40], with_sbom("old", 90), with_sbom("kept", 80, "main"))
    assert set(gone) == WHOLE | {"old-sbom", "old-list"}


def test_what_has_a_tag_goes_first():
    found = goes([40], image("old", 90), image("new", 0, "main"))
    assert set(found[:2]) == {"old", "old-signed"}


def test_nothing_goes_if_an_image_that_stays_cant_be_read():
    with pytest.raises(images.Refused):
        goes([40], image("old", 90), image("new", 0, "main"), broken=["sha256:new"])


class Done:
    def __init__(self, out="", error=""):
        self.stdout, self.stderr, self.returncode = out, error, int(bool(error))


@pytest.fixture
def github(monkeypatch):
    """GitHub with an old and a new daily image of each program but one, and a release of 40 days ago. Gives what's asked to be deleted."""
    old, new = image("old", 90), image("new", 0, "main")
    daily = [v | {"id": i} for i, v in enumerate(old[0] + new[0])]
    release = [{"id": 99, "digest": "sha256:r", "at": ago(40), "tags": ["v0.3.0"]}]
    deleted, faults = [], {}

    def gh(*arguments):
        path = next(a for a in arguments if "/packages/" in a)
        if "DELETE" in arguments:
            deleted.append(path)
            return Done(error=faults.get("delete", ""))
        if "identity-broker" in path:
            return Done(error=faults.get("read", "gh: Package not found. (HTTP 404)"))
        lines = daily if "-daily/" in path else release
        return Done("\n".join(json.dumps(v | {"at": f"{v['at']:%Y-%m-%dT%H:%M:%SZ}"}) for v in lines))
    monkeypatch.setattr(images, "gh", gh)
    monkeypatch.setattr(images.Registry, "manifest", lambda self, digest: ((old[1] | new[1])[digest], digest))
    return deleted, faults


def test_the_clean_up_deletes_only_old_daily_images(github, capsys):
    deleted, _ = github
    images.clean(False, NOW)
    assert deleted == [] and "would delete sha256:old " in capsys.readouterr().out
    images.clean(True, NOW)
    assert len(deleted) == 3 * len(WHOLE)
    assert all(p.startswith("users/sachiachar/packages/container/loopstrata%2F") and "-daily/versions/" in p and int(p.rsplit("/", 1)[1]) < 5 for p in deleted)


@pytest.mark.parametrize("fault", ["read", "delete"])
def test_the_clean_up_stops_at_a_fault(github, fault):
    deleted, faults = github
    faults[fault] = "gh: Forbidden (HTTP 403)"
    with pytest.raises(images.Refused, match="403"):
        images.clean(True, NOW)
    assert len(deleted) == (1 if fault == "delete" else 3 * len(WHOLE))


def test_the_catalogue_keeps_releases_and_daily_images_apart():
    def one(digest, at, *tags):
        return {f"sha256:{digest}": {"tags": list(tags), "commit": digest * 20, "at": at}}
    releases = {p: None for p in images.PROGRAMS} | {"controller": one("aa", "2027-01-05T10:00:00Z", "v0.3.0", "latest", "sha-aa")}
    daily = {p: {} for p in images.PROGRAMS} | {
        "controller": one("bb", "2027-01-04T03:20:00Z", "0.3.0-dev.20270104", "sha-bb") | one("cc", "2027-01-06T03:20:00.5Z", "main", "0.4.0-dev.20270106.2", "sha-cc")
        | one("dd", "2027-01-03T03:20:00Z", "sha-dd")}
    first, second = images.catalogue(releases, daily).split("## Daily images")
    at = "ghcr.io/sachiachar/loopstrata/"
    assert f"| `v0.3.0`, now `latest` | 2027-01-05 10:00 | `{'aa' * 6}` | `{at}controller` | `sha256:aa` |\n" in first and "-daily" not in first
    lines = [line for line in second.splitlines() if "sha256:" in line]
    assert [line.split(" | ")[0] for line in lines] == ["| `0.4.0-dev.20270106.2`, now `main`", "| `0.3.0-dev.20270104`", "| `sha-dd`"]
    assert [line.split(" | ")[-1] for line in lines] == ["30 days after the next release |", "2027-02-04 |", "2027-02-04 |"]
    assert f"`{at}reader` has no image that everyone can pull." in first and f"`{at}reader-daily` has no image" in second
