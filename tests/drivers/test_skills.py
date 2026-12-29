"""Each driver has a skill, and the skills and AGENTS.md point to things that exist. Run as test_model.py says."""
import pathlib
import re

import pytest
import yaml

import drivers

ROOT = pathlib.Path(__file__).resolve().parent.parent.parent
SKILLS = {f.parent.name: f for f in sorted((ROOT / ".claude/skills").glob("*/SKILL.md"))}
OF_DRIVERS = [n for n in SKILLS if n.startswith("driver-")]
FENCE = re.compile(r"^```.*?^```", re.M | re.S)


def anchors(f):
    """The anchors GitHub gives a document's headings (but not the -1 of one that's repeated)."""
    found = re.findall(r"^#+ (.+)$", FENCE.sub("", f.read_text()), re.M)
    return {re.sub(r"[^\w\- ]", "", h.lower()).replace(" ", "-") for h in found}


def broken(f):
    """Its links to files, or to headings, that don't exist."""
    out = []
    for link in re.findall(r"\]\(([^)\s]+)\)", FENCE.sub("", f.read_text())):
        if link.startswith(("https://", "http://", "mailto:")):
            continue
        path, _, anchor = link.partition("#")
        to = (f.parent / path).resolve() if path else f
        if not to.exists() or anchor and anchor not in anchors(to):
            out.append(link)
    return out


def test_every_driver_has_a_skill_and_every_driver_skill_a_driver():
    assert set(OF_DRIVERS) == {f"driver-{n}" for n in drivers.DRIVERS}


@pytest.mark.parametrize("name", SKILLS)
def test_a_skill_says_when_to_use_it(name):
    _, head, body = SKILLS[name].read_text().split("---\n", 2)
    head = yaml.safe_load(head)
    assert set(head) == {"name", "description"} and head["name"] == name
    assert "Use when" in head["description"] and len(head["description"]) <= 1024
    assert body.strip()


@pytest.mark.parametrize("name", OF_DRIVERS)
def test_a_drivers_skill_links_to_its_files_and_says_what_is_not_known(name):
    text, n = SKILLS[name].read_text(), name.removeprefix("driver-")
    for module, found in drivers.CATALOGUE.items():
        if n in found:
            assert f"src/drivers/{module}/{n.replace('-', '_')}.py)" in text
    for heading in ("How it does its part", "Watch out for", "Not built or checked"):
        assert f"\n## {heading}\n" in text


@pytest.mark.parametrize("f", [*SKILLS.values(), ROOT / "AGENTS.md"], ids=lambda f: str(f.relative_to(ROOT)))
def test_links_lead_somewhere(f):
    assert broken(f) == []


def test_a_broken_link_is_found(tmp_path):
    f = tmp_path / "a.md"
    f.write_text("# One thing\n[a](#one-thing) [b](#another) [c](missing.md) [d](a.md#one-thing)\n")
    assert broken(f) == ["#another", "missing.md"]


def test_the_gateways_install_file_cuts_no_call_and_scales():
    """agentgateway's settings in its skill. Its numbers follow from the longest request, 5 minutes."""
    f = ROOT / "src/controller/drivers/gateways/agentgateway/gateway.yaml"
    found = {d["kind"]: d for d in yaml.safe_load_all(f.read_text())}
    assert all(d["metadata"]["namespace"] == "loopstrata-gateways" for d in found.values())
    spec = found["AgentgatewayParameters"]["spec"]
    stop, deployment = spec["shutdown"], spec["deployment"]["spec"]
    # A request can begin until `min`, and takes 300 s at most. agentgateway cuts 5 s before `max`.
    assert stop["min"] + 300 < stop["max"] - 5
    pod = deployment["template"]["spec"]
    assert "terminationGracePeriodSeconds" not in pod, "it comes from shutdown.max"
    assert "replicas" not in deployment, "the autoscaler sets it"
    assert spec["horizontalPodAutoscaler"]["spec"]["minReplicas"] >= 2
    assert spec["podDisruptionBudget"]["spec"] == {"maxUnavailable": 1}
    assert [c["topologyKey"] for c in pod["topologySpreadConstraints"]] == ["kubernetes.io/hostname"]
    # The nodes keep the image that the copies run, and the small gateways of the tests have it too.
    image, pulled = spec["image"], found["DaemonSet"]["spec"]["template"]["spec"]["initContainers"][0]["image"]
    assert pulled == f"cr.agentgateway.dev/agentgateway:{image['tag']}@{image['digest']}"
    tests = (ROOT / "tests/agentgateway/gateway.sh").read_text()
    assert f"AGENTGATEWAY={image['tag']}\n" in tests and image["digest"] in tests
    used = found["Gateway"]["spec"]["infrastructure"]["parametersRef"]["name"]
    assert used == found["AgentgatewayParameters"]["metadata"]["name"]
    assert found["AgentgatewayPolicy"]["spec"]["traffic"]["authorization"]["policy"]["matchExpressions"] == ["false"]


def test_the_counters_install_file_refuses_rather_than_forgets():
    """`ratelimit` and Valkey. A limit must hold: no count is dropped, and nobody else reaches the counts."""
    folder = ROOT / "src/controller/drivers/gateways/agentgateway"
    text = (folder / "counter.yaml").read_text()
    found = {(d["kind"], d["metadata"]["name"]): d for d in yaml.safe_load_all(text)}
    assert {d["metadata"].get("namespace") for k, d in found.items() if k[0] != "Namespace"} == {"loopstrata-counter"}
    assert not [k for k in found if k[0] == "Secret"], "the operator makes the password"
    # The driver's own domain, name and port.
    config = yaml.safe_load(found["ConfigMap", "ratelimit"]["data"]["config.yaml"])
    assert config == {"domain": "loopstrata", "descriptors": []}
    assert f'counterDomain = "{config["domain"]}"' in (folder / "counter.go").read_text()
    given = drivers.CATALOGUE["gateways"]["agentgateway"]["config"]["properties"]["counter"]["properties"]
    assert found["Service", "ratelimit"]["spec"]["ports"][0]["port"] == given["port"]["default"]
    assert given["service"]["default"] == "ratelimit"
    # Valkey forgets nothing: not when it's full, and not when it restarts.
    settings = found["StatefulSet", "valkey"]["spec"]["template"]["spec"]["containers"][0]["args"][0]
    assert "maxmemory-policy noeviction" in settings and "appendonly yes" in settings and "requirepass " in settings
    assert found["StatefulSet", "valkey"]["spec"]["volumeClaimTemplates"]
    # Two copies answer, and each pod is closed but for those who need it.
    assert found["Deployment", "ratelimit"]["spec"]["replicas"] >= 2
    assert found["NetworkPolicy", "closed"]["spec"] == {"podSelector": {}, "policyTypes": ["Ingress", "Egress"]}
    who = [f["podSelector"]["matchLabels"] for r in found["NetworkPolicy", "ratelimit"]["spec"]["ingress"] for f in r["from"]]
    assert who == [{"gateway.networking.k8s.io/gateway-name": "gateway"}, {"app": "controller"}]
    assert "egress" not in found["NetworkPolicy", "valkey"]["spec"]
    for kind, name in (("Deployment", "ratelimit"), ("StatefulSet", "valkey")):
        pod = found[kind, name]["spec"]["template"]["spec"]
        assert pod["automountServiceAccountToken"] is False
        assert "@sha256:" in pod["containers"][0]["image"]
