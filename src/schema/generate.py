"""Generate the CRDs, docs/REFERENCE.md and what the controller needs, from src/schema/model.py and src/drivers/, and check the examples against them.

  uv run python src/schema/generate.py           write, then check
  uv run python src/schema/generate.py --check   fail if out of date

The examples are checked as the API server and the controller would check them: defaults applied,
the schema, every CEL rule, the Platform's drivers and their settings, and the references between
resources (what the controller reports in conditions such as `Granted`).
"""
import glob
import html
import json
import os
import re
import sys

import yaml

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path[:0] = [os.path.join(ROOT, "src", "schema"), os.path.join(ROOT, "src")]        # for model, and drivers
import drivers  # noqa: E402
import model  # noqa: E402
from checks import API_VERSION, check_resource  # noqa: E402
from gotypes import go_types  # noqa: E402
from references import check_platform, check_references  # noqa: E402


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
    return "# Generated from src/schema/model.py by src/schema/generate.py: edit there.\n" + yaml.safe_dump(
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
                model.DIGEST_IMAGE: "image@digest", model.DRIVER: "driver", model.URL: "URL", model.HTTPS_URL: "https URL"}.get(p, "string")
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
        out.append("`" + s["pattern"].replace("|", "\\|") + "`")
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


def keys_text(d):
    """The keys a driver's Secret holds, for people."""
    if "keys_by_auth" in d:
        return ". ".join(f"With `auth: {a}`, {keys_text({'keys': sets})}" for a, sets in d["keys_by_auth"].items())
    sets = "; or ".join(" and ".join(f"`{k}`" for k in s) for s in d["keys"])
    return ", ".join(x for x in (sets, d.get("keys_note")) if x) or "none"


def driver_catalogue():
    """Every driver described in src/drivers/, by module and provider."""
    link = lambda m, n: f"[{n}](../src/drivers/{m}/{n.replace('-', '_')}.py)"     # noqa: E731
    parts = ["", "## Drivers", "", "By module, then by provider, from [src/drivers/](../src/drivers/). Only parts of some are built. [DRIVERS.md](DRIVERS.md) says what each",
             "module asks of a driver and how to add one.", "",
             table(["Module", "`use`", "Driver", "Provider", "Features", "Its Secret holds"],
                   [(m, ", ".join(f"`{p}`" for p in d["parts"] if p in model.PARTS) or ("an Org's `traces`" if m == "traces" else "—"), link(m, n), f"{d['title']}. {d['about']}", ", ".join(f"`{f}`" for f in d["features"]) or "—", keys_text(d))
                    for m, found in drivers.CATALOGUE.items() for n, d in found.items()])]
    for m, found in drivers.CATALOGUE.items():
        for n, d in found.items():
            for schema, path, what in ((d["config"], "config", "its provider's `config`"), (d.get("resource_config"), "spec.config", "a Knowledge's `config`")):
                out = []
                for child_path, child, req in children(schema or {}, path):
                    rows(child, child_path, req, out)
                if out:
                    parts += ["", f"### {m}: {n}", "", f"Settings, in {what}:", "", table(["Field", "Type", "Required", "Default", "Description"], out)]
                    rules = []
                    rules_of(schema, path, rules)
                    parts += [line for _, _, message in rules for line in ("", f"- {message}")]
    return parts


def reference():
    parts = [
        '<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>',
        "",
        "# Field reference",
        "",
        "Every kind's fields, rules and status, and [every driver](#drivers), generated from [src/schema/model.py](../src/schema/model.py)",
        "and [src/drivers/](../src/drivers/) by `src/schema/generate.py`: edit there. [DATA-MODEL.md](DATA-MODEL.md) explains how the kinds fit",
        "together; the CRDs are in [crds/](../crds/).",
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
    return "\n".join(parts + driver_catalogue()) + "\n"


# --- src/controller/catalogue/ ---------------------------------------------------------------

def bare(s, only=None):
    """A schema without its descriptions, or with `only` these keywords. A property may be named as a keyword is, so this goes by the schema."""
    out = {}
    for k, v in s.items():
        if k == "properties":
            v = {n: bare(c, only) for n, c in v.items()}
        elif k in ("items", "additionalProperties") and isinstance(v, dict):
            v = bare(v, only)
        if k != "description" and (only is None or k in only):
            out[k] = v
    return out


def for_controller(d):
    """A driver's description as the controller reads it: without what's for people."""
    return {k: bare(v) if k in ("config", "resource_config") and v else v for k, v in d.items() if k not in ("title", "about", "keys_note")}


def controller_files():
    """What the controller's checks and status need, in Go: the drivers, and what it takes from the model."""
    found = {n: for_controller(d) for n, d in drivers.DRIVERS.items()}
    features = {f: {"parts": [p.strip() for p in parts.split(",")], "asks": asks} for f, (parts, asks) in drivers.FEATURES.items()}
    # The revision's hash covers these four fields with their defaults: revision_hash in checks.py.
    agent = next(k["spec"] for k in model.KINDS if k["kind"] == "Agent")
    revision = bare({"type": "object", "properties": {f: agent["properties"][f] for f in ("image", "settings", "resources", "port")}},
                    only=("type", "properties", "additionalProperties", "items", "default"))
    files = {"drivers.json": {"drivers": found, "features": features},
             "model.json": {"conditions": model.CONDITIONS, "memoryOperations": model.MEMORY_OPERATIONS, "revision": revision}}
    return {os.path.join(ROOT, "src", "controller", "catalogue", n): json.dumps(c, indent=2, sort_keys=True, ensure_ascii=False) + "\n" for n, c in files.items()}


# --- checking the examples and the docs ------------------------------------------------------

# The examples, each a whole platform: its folders, where a later one's resource replaces an earlier one's.
EXAMPLES = [("acme",), ("acme", "demo")]


def resources_in(folder):
    for f in sorted(glob.glob(os.path.join(ROOT, "examples", folder, "**", "*.yaml"), recursive=True)):
        for d in yaml.safe_load_all(open(f)):
            if d:
                yield os.path.relpath(f, ROOT), d


def resources_in_docs():
    """Complete resources (apiVersion and kind) in the docs' YAML blocks and the website's, which must be valid too."""
    found, blocks = [], []
    for f in sorted(glob.glob(os.path.join(ROOT, "*.md")) + glob.glob(os.path.join(ROOT, "docs", "*.md"))):
        if f.endswith("REFERENCE.md"):
            continue
        blocks += [(f, block) for block in re.findall(r"```yaml\n(.*?)```", open(f).read(), re.S)]
    for f in sorted(glob.glob(os.path.join(ROOT, "site", "*.html"))):
        # Every <pre> there is YAML, with tags in it for the colours.
        blocks += [(f, html.unescape(re.sub(r"<[^>]+>", "", block))) for block in re.findall(r"<pre\b[^>]*>(.*?)</pre>", open(f).read(), re.S)]
    for f, block in blocks:
        # The docs abbreviate digests as sha256:...; check them as a real digest.
        for d in yaml.safe_load_all(block.replace("@sha256:...", "@sha256:" + "0" * 64)):
            if isinstance(d, dict) and d.get("apiVersion") == API_VERSION and isinstance(d.get("spec"), dict):
                found.append((os.path.relpath(f, ROOT), d))
    return found


def main():
    check_only = "--check" in sys.argv
    outputs = {os.path.join(ROOT, "crds", f"{k['plural']}.{model.GROUP}.yaml"): dump(crd(k)) for k in model.KINDS}
    outputs[os.path.join(ROOT, "docs", "REFERENCE.md")] = reference()
    outputs.update(controller_files())
    outputs[os.path.join(ROOT, "src", "controller", "api", model.VERSION, "types.go")] = go_types()
    extra = [p for p in glob.glob(os.path.join(ROOT, "crds", "*.yaml")) if p not in outputs]
    stale = extra + [p for p, c in outputs.items() if not os.path.exists(p) or open(p).read() != c]
    if check_only and stale:
        print("out of date (run src/schema/generate.py):", *[os.path.relpath(p, ROOT) for p in stale], sep="\n  ")
        return 1
    for p in extra:
        os.remove(p)
        print("removed", os.path.relpath(p, ROOT))
    for p in stale[len(extra):]:
        os.makedirs(os.path.dirname(p), exist_ok=True)
        open(p, "w").write(outputs[p])
        print("wrote", os.path.relpath(p, ROOT))

    errors, count = [], 0
    for new in set(os.listdir(os.path.join(ROOT, "examples"))) - {f for folders in EXAMPLES for f in folders}:
        errors.append(f"examples/{new}: say in EXAMPLES, in generate.py, what it's checked with")
    for folders in EXAMPLES:
        together = {}
        for folder in folders:
            for where, d in resources_in(folder):
                wrong = check_resource(d, where)         # also gives it its defaults
                if folder == folders[-1]:                # the others had their turn
                    errors, count = errors + wrong, count + 1
                together[(d["kind"], d["metadata"].get("namespace"), d["metadata"]["name"])] = d
        errors += [f"examples/{folders[-1]}: {e}" for e in check_references(list(together.values()))]
    in_docs = resources_in_docs()
    for where, d in in_docs:
        errors += check_resource(d, where)
        if d["kind"] == "Platform":
            errors += [f"{where} {e}" for e in check_platform(d)]
    if errors:
        print(f"{len(errors)} problem(s):", *errors, sep="\n  ")
        return 1
    print(f"ok: {count} example resources and {len(in_docs)} in the docs and the website are valid, and their references resolve")
    return 0


if __name__ == "__main__":
    sys.exit(main())
