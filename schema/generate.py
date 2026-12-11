"""Generate the CRDs and REFERENCE.md from schema/model.py, and check the examples against them.

  uv run --no-project --with pyyaml,jsonschema,cel-python python schema/generate.py           write, then check
  uv run --no-project --with pyyaml,jsonschema,cel-python python schema/generate.py --check   fail if out of date

The examples are checked as the API server and the controller would check them: defaults applied,
the schema, every CEL rule, and the references between resources (what the controller reports in
conditions such as `Granted`).
"""
import copy
import glob
import os
import re
import sys

import celpy
import jsonschema
import yaml

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "schema"))
import model  # noqa: E402

API_VERSION = f"{model.GROUP}/{model.VERSION}"


# --- CRDs ------------------------------------------------------------------------------------

def crd(k):
    columns = [{"name": n, "type": "string", "jsonPath": p} for n, p in k["columns"]]
    columns.append({"name": "Age", "type": "date", "jsonPath": ".metadata.creationTimestamp"})
    root = {
        "type": "object",
        "description": k["summary"],
        "properties": {
            "apiVersion": {"type": "string"},
            "kind": {"type": "string"},
            "metadata": {"type": "object"},
            "spec": k["spec"],
            "status": k["status"],
        },
        "required": ["spec"],
    }
    if k["root_rules"]:
        root["x-kubernetes-validations"] = [{"rule": r, "message": m} for r, m in k["root_rules"]]
    names = {"kind": k["kind"], "listKind": k["kind"] + "List", "plural": k["plural"], "singular": k["kind"].lower()}
    if k["short"]:
        names["shortNames"] = k["short"]
    return {
        "apiVersion": "apiextensions.k8s.io/v1",
        "kind": "CustomResourceDefinition",
        "metadata": {"name": f"{k['plural']}.{model.GROUP}"},
        "spec": {
            "group": model.GROUP,
            "names": names,
            "scope": k["scope"],
            "versions": [{
                "name": model.VERSION, "served": True, "storage": True,
                "subresources": {"status": {}},
                "additionalPrinterColumns": columns,
                "schema": {"openAPIV3Schema": root},
            }],
        },
    }


def dump(doc):
    return "# Generated from schema/model.py by schema/generate.py: edit there.\n" + yaml.safe_dump(
        doc, sort_keys=False, width=110, allow_unicode=True)


# --- REFERENCE.md ----------------------------------------------------------------------------

def type_of(s):
    if s.get("x-kubernetes-int-or-string"):
        return "quantity"
    if s.get("x-kubernetes-preserve-unknown-fields"):
        return "object (free-form)"
    t = s.get("type")
    if t == "string":
        p = s.get("pattern")
        if s.get("enum"):
            return " \\| ".join(f"`{e}`" for e in s["enum"])
        return {model.DURATION: "duration", model.NAME: "name", model.OPERATION_REF: "operation", model.ROLE: "role",
                model.DIGEST_IMAGE: "image@digest", model.URL: "URL", model.HTTPS_URL: "https URL"}.get(p, "string")
    if t == "array":
        return "list of " + type_of(s["items"])
    if t == "object" and "additionalProperties" in s:
        return "map of " + type_of(s["additionalProperties"])
    return t or ""


def limits(s):
    out = []
    if "minimum" in s or "maximum" in s:
        out.append(f"{s.get('minimum', '')}–{s.get('maximum', '')}")
    if s.get("minItems"):
        out.append(f"at least {s['minItems']}")
    if s.get("minProperties"):
        out.append(f"at least {s['minProperties']}")
    if s.get("maxLength") and s.get("maxLength") != 63:
        out.append(f"≤ {s['maxLength']} characters")
    if s.get("type") == "string" and s.get("pattern") and type_of(s) == "string":
        out.append(f"`{s['pattern']}`")
    return "; ".join(out)


def rows(s, path, required, out):
    desc = s.get("description", "").replace("|", "\\|").replace("\n", " ")
    lim = limits(s)
    default = s.get("default")
    out.append((path, type_of(s), "yes" if required else "", "" if default is None else f"`{default}`" if default != {} else "",
                desc + (f" ({lim})" if lim else "")))
    for child_path, child, child_req in children(s, path):
        rows(child, child_path, child_req, out)


def children(s, path):
    if s.get("type") == "object" and "properties" in s:
        req = set(s.get("required", []))
        for n, c in s["properties"].items():
            yield f"{path}.{n}", c, n in req
    elif s.get("type") == "object" and isinstance(s.get("additionalProperties"), dict):
        v = s["additionalProperties"]
        if v.get("type") == "object" and "properties" in v:
            req = set(v.get("required", []))
            for n, c in v["properties"].items():
                yield f"{path}.<key>.{n}", c, n in req
    elif s.get("type") == "array" and s["items"].get("type") == "object" and "properties" in s["items"]:
        req = set(s["items"].get("required", []))
        for n, c in s["items"]["properties"].items():
            yield f"{path}[].{n}", c, n in req


def rules_of(s, path, out):
    for r in s.get("x-kubernetes-validations", []):
        out.append((path or "(the object)", r["rule"], r["message"]))
    if s.get("type") == "object" and "properties" in s:
        for n, c in s["properties"].items():
            rules_of(c, f"{path}.{n}" if path else n, out)
    elif s.get("type") == "object" and isinstance(s.get("additionalProperties"), dict):
        rules_of(s["additionalProperties"], f"{path}.<key>", out)
    elif s.get("type") == "array":
        rules_of(s["items"], f"{path}[]", out)


def table(header, data):
    lines = ["| " + " | ".join(header) + " |", "|" + "---|" * len(header)]
    lines += ["| " + " | ".join(str(c) for c in row) + " |" for row in data]
    return "\n".join(lines)


def reference():
    parts = [
        "# Field reference",
        "",
        "Every kind's fields, rules and status, generated from [schema/model.py](schema/model.py) by",
        "`schema/generate.py`: edit there. [DATA-MODEL.md](DATA-MODEL.md) explains how the kinds fit",
        "together; the CRDs are in [crds/](crds/).",
        "",
        "Types: a **name** is a DNS label (`^[a-z]([-a-z0-9]*[a-z0-9])?$`, at most 63 characters); an",
        "**operation** is `<tool>.<operation>`; a **duration** is a Go duration (`30s`, `15m`, `168h`); a",
        "**quantity** is a Kubernetes quantity (`500m`, `2Gi`). Every list holds at most 256 items unless",
        "given, and every map at most 512 keys.",
        "",
    ]
    parts.append(table(["Kind", "Scope", "Is"], [(f"[{k['kind']}](#{k['kind'].lower()})", k["scope"], k["summary"]) for k in model.KINDS]))
    for k in model.KINDS:
        parts += ["", f"## {k['kind']}", "", k["summary"], "",
                  f"`{API_VERSION}`, {k['scope'].lower()}" + (f", short name `{', '.join(k['short'])}`" if k["short"] else "")
                  + f". `kubectl get {k['plural']}` shows: {', '.join(n for n, _ in k['columns'])}, Age.", "",
                  "### Spec", ""]
        out = []
        for child_path, child, req in children(k["spec"], "spec"):
            rows(child, child_path, req, out)
        parts.append(table(["Field", "Type", "Required", "Default", "Description"], out))
        rules = [("metadata", r, m) for r, m in k["root_rules"]]
        rules_of(k["spec"], "spec", rules)
        if rules:
            parts += ["", "### Rules", "", "Checked by the API server when the resource is applied (CEL).", ""]
            parts.append(table(["On", "Rule", "Message"], [(p, f"`{r.replace('|', chr(92) + '|')}`", m) for p, r, m in rules]))
        parts += ["", "### Status", ""]
        out = []
        for child_path, child, req in children(k["status"], "status"):
            if child_path == "status.conditions":
                out.append((child_path, "list of condition", "", "",
                            "In order: " + ", ".join(f"`{c}`" for c in model.CONDITIONS[k["kind"]]) + "."))
                continue
            rows(child, child_path, False, out)
        parts.append(table(["Field", "Type", "", "", "Description"], [(a, b, "", "", e) for a, b, _, _, e in out]))
    return "\n".join(parts) + "\n"


# --- checking resources ----------------------------------------------------------------------

def apply_defaults(s, v):
    if not isinstance(v, dict) and not isinstance(v, list):
        return
    if s.get("type") == "object" and "properties" in s and isinstance(v, dict):
        for n, c in s["properties"].items():
            if n not in v and "default" in c:
                v[n] = copy.deepcopy(c["default"])
            if n in v:
                apply_defaults(c, v[n])
    elif s.get("type") == "object" and isinstance(s.get("additionalProperties"), dict) and isinstance(v, dict):
        for x in v.values():
            apply_defaults(s["additionalProperties"], x)
    elif s.get("type") == "array" and isinstance(v, list):
        for x in v:
            apply_defaults(s["items"], x)


CEL = celpy.Environment()


def cel(rule, value):
    prog = CEL.program(CEL.compile(rule))
    result = prog.evaluate({"self": celpy.json_to_cel(value)})
    if isinstance(result, Exception):
        raise result
    return bool(result)


def check_rules(s, v, path, errors):
    for r in s.get("x-kubernetes-validations", []):
        try:
            if not cel(r["rule"], v):
                errors.append(f"{path}: {r['message']}")
        except Exception as e:  # a rule that fails to evaluate is a bug in the model
            errors.append(f"{path}: rule {r['rule']!r} failed: {e}")
    if s.get("type") == "object" and "properties" in s and isinstance(v, dict):
        for n, c in s["properties"].items():
            if n in v:
                check_rules(c, v[n], f"{path}.{n}", errors)
    elif s.get("type") == "object" and isinstance(s.get("additionalProperties"), dict) and isinstance(v, dict):
        for key, x in v.items():
            check_rules(s["additionalProperties"], x, f"{path}.{key}", errors)
    elif s.get("type") == "array" and isinstance(v, list):
        for i, x in enumerate(v):
            check_rules(s["items"], x, f"{path}[{i}]", errors)


KINDS = {k["kind"]: k for k in model.KINDS}


def check_resource(doc, where):
    errors = []
    k = KINDS.get(doc.get("kind"))
    if doc.get("apiVersion") != API_VERSION or not k:
        return [f"{where}: not an {API_VERSION} kind"]
    meta = {"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}, "namespace": {"type": "string"}}}
    if k["scope"] == "Namespaced":
        meta["required"] = ["name", "namespace"]
    whole = {"type": "object", "required": ["apiVersion", "kind", "metadata", "spec"],
             "properties": {"metadata": meta, "spec": k["spec"]}}
    apply_defaults(k["spec"], doc.get("spec", {}))
    label = f"{where} {k['kind']}/{doc.get('metadata', {}).get('name')}"
    for e in jsonschema.Draft7Validator(whole).iter_errors(doc):
        errors.append(f"{label}: {'.'.join(str(p) for p in e.absolute_path)}: {e.message}")
    if errors:
        return errors
    if k["scope"] == "Cluster" and "namespace" in doc["metadata"]:
        errors.append(f"{label}: a cluster-wide kind has no namespace")
    for r, m in k["root_rules"]:
        if not cel(r, doc):
            errors.append(f"{label}: {m}")
    check_rules(k["spec"], doc["spec"], f"{label} spec", errors)
    return errors


def check_references(docs):
    """What the controller reports in conditions: every name refers to something."""
    by = {}
    for d in docs:
        by.setdefault(d["kind"], {})[(d["metadata"].get("namespace"), d["metadata"]["name"])] = d
    errors = []

    def has(kind_name, n, ns=None):
        return (ns, n) in by.get(kind_name, {})

    platform = by.get("Platform", {}).get((None, "default"))
    if not platform:
        return ["no Platform named default"]
    ps = platform["spec"]
    for g, kn in (("ai", "AIGateway"), ("mcp", "MCPGateway")):
        if not has(kn, ps["gateways"][g]):
            errors.append(f"Platform: gateways.{g} {ps['gateways'][g]} is not an {kn}")
    front_ends = {f["name"] for f in ps.get("frontEnds", [])}
    orgs = {n: d for (_, n), d in by.get("Org", {}).items()}
    for n, o in orgs.items():
        for g, kn in (("ai", "AIGateway"), ("mcp", "MCPGateway")):
            v = o["spec"].get("gateways", {}).get(g)
            if v and not has(kn, v):
                errors.append(f"Org/{n}: gateways.{g} {v} is not an {kn}")
        for e in o["spec"].get("defaultEgress", []):
            if not has("EgressProfile", e):
                errors.append(f"Org/{n}: defaultEgress {e} is not an EgressProfile")
    for (_, n), m in by.get("Model", {}).items():
        gw = by.get("AIGateway", {}).get((None, m["spec"].get("gateway", ps["gateways"]["ai"])))
        if not gw:
            errors.append(f"Model/{n}: no AIGateway")
        elif m["spec"]["provider"] not in {p["name"] for p in gw["spec"]["providers"]}:
            errors.append(f"Model/{n}: provider {m['spec']['provider']} is not one of the AIGateway's")
        if "fallback" in m["spec"] and not has("Model", m["spec"]["fallback"]):
            errors.append(f"Model/{n}: fallback {m['spec']['fallback']} is not a Model")
    # Operations, per Org: the Tools' and the Knowledge's search tools.
    ops = {}
    for (ns, n), t in by.get("Tool", {}).items():
        if ns not in orgs:
            errors.append(f"Tool/{n}: namespace {ns} is not an Org")
        for op in t["spec"]["operations"]:
            ops.setdefault(ns, set()).add(f"{n}.{op}")
    for (ns, n), kd in by.get("Knowledge", {}).items():
        if ns not in orgs:
            errors.append(f"Knowledge/{n}: namespace {ns} is not an Org")
        ops.setdefault(ns, set()).add(f"knowledge-{n}.search")
    policies = {ns: d for (ns, n), d in by.get("AccessPolicy", {}).items()}
    for ns, pol in policies.items():
        roles = set(orgs.get(ns, {}).get("spec", {}).get("roles", []))
        for op, rs in pol["spec"].get("roles", {}).items():
            if op not in ops.get(ns, set()):
                errors.append(f"AccessPolicy/{ns}: roles names {op}, which no Tool or Knowledge publishes")
            for r in rs:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: {op} names role {r}, which Org {ns} doesn't have")
        for section in ("agents", "services"):
            for who, g in pol["spec"].get(section, {}).items():
                if section == "agents" and not has("Agent", who, ns):
                    errors.append(f"AccessPolicy/{ns}: agents.{who} is not an Agent")
                for op in g.get("tools", []):
                    if op not in ops.get(ns, set()):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted {op}, which nothing publishes")
                for mo in g.get("models", []):
                    if not has("Model", mo):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted model {mo}, which isn't a Model")
    for (ns, n), a in by.get("Agent", {}).items():
        s = a["spec"]
        if ns not in orgs:
            errors.append(f"Agent/{n}: namespace {ns} is not an Org")
            continue
        for e in s.get("egress") or orgs[ns]["spec"].get("defaultEgress", []):
            if not has("EgressProfile", e):
                errors.append(f"Agent/{n}: egress {e} is not an EgressProfile")
        grant = policies.get(ns, {}).get("spec", {}).get("agents", {}).get(n, {})
        missing = [t for t in s.get("needs", {}).get("tools", []) if t not in grant.get("tools", [])]
        missing += [m for m in s.get("needs", {}).get("models", []) if m not in grant.get("models", [])]
        if missing:
            errors.append(f"Agent/{n}: not Granted: {', '.join(missing)}")
        for f in s.get("expose", {}).get("frontEnds", []):
            if f not in front_ends:
                errors.append(f"Agent/{n}: front end {f} isn't one of the Platform's")
    return errors


def resources_in_docs():
    """Complete resources (apiVersion and kind) in the docs' YAML blocks, which must be valid too."""
    found = []
    for f in sorted(glob.glob(os.path.join(ROOT, "*.md"))):
        if f.endswith("REFERENCE.md"):
            continue
        for block in re.findall(r"```yaml\n(.*?)```", open(f).read(), re.S):
            # The docs abbreviate digests as sha256:...; check them as a real digest.
            block = block.replace("@sha256:...", "@sha256:" + "0" * 64)
            for d in yaml.safe_load_all(block):
                if isinstance(d, dict) and d.get("apiVersion") == API_VERSION and isinstance(d.get("spec"), dict):
                    found.append((os.path.basename(f), d))
    return found


def main():
    check_only = "--check" in sys.argv
    outputs = {os.path.join(ROOT, "crds", f"{k['plural']}.{model.GROUP}.yaml"): dump(crd(k)) for k in model.KINDS}
    outputs[os.path.join(ROOT, "REFERENCE.md")] = reference()
    stale = [p for p, c in outputs.items() if not os.path.exists(p) or open(p).read() != c]
    if check_only and stale:
        print("out of date (run schema/generate.py):", *[os.path.relpath(p, ROOT) for p in stale], sep="\n  ")
        return 1
    for p in stale:
        os.makedirs(os.path.dirname(p), exist_ok=True)
        open(p, "w").write(outputs[p])
        print("wrote", os.path.relpath(p, ROOT))

    errors, examples = [], []
    for f in sorted(glob.glob(os.path.join(ROOT, "examples", "**", "*.yaml"), recursive=True)):
        for d in yaml.safe_load_all(open(f)):
            if d:
                errors += check_resource(d, os.path.relpath(f, ROOT))
                examples.append(d)
    errors += check_references(examples)
    in_docs = resources_in_docs()
    for where, d in in_docs:
        errors += check_resource(d, where)
    if errors:
        print(f"{len(errors)} problem(s):", *errors, sep="\n  ")
        return 1
    print(f"ok: {len(examples)} example resources and {len(in_docs)} in the docs are valid, and their references resolve")
    return 0


if __name__ == "__main__":
    sys.exit(main())
