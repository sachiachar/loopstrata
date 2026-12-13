"""Generate the CRDs and REFERENCE.md from schema/model.py, and check the examples against them.

  uv run --no-project --with pyyaml,jsonschema,cel-python python schema/generate.py           write, then check
  uv run --no-project --with pyyaml,jsonschema,cel-python python schema/generate.py --check   fail if out of date

The examples are checked as the API server and the controller would check them: defaults applied,
the schema, every CEL rule, the Platform's drivers and their settings, and the references between
resources (what the controller reports in conditions such as `Granted`).
"""
import copy
import glob
import hashlib
import json
import os
import re
import sys

import celpy
import jsonschema
import yaml

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "schema"))
import drivers  # noqa: E402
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


def check_unknown(s, v, path, errors):
    """Fields the schema doesn't have: the API server would drop or refuse them."""
    if s.get("type") == "object" and "properties" in s and isinstance(v, dict):
        for n, x in v.items():
            if n in s["properties"]:
                check_unknown(s["properties"][n], x, f"{path}.{n}", errors)
            else:
                errors.append(f"{path}.{n}: unknown field")
    elif s.get("type") == "object" and isinstance(s.get("additionalProperties"), dict) and isinstance(v, dict):
        for key, x in v.items():
            check_unknown(s["additionalProperties"], x, f"{path}.{key}", errors)
    elif s.get("type") == "array" and isinstance(v, list):
        for i, x in enumerate(v):
            check_unknown(s["items"], x, f"{path}[{i}]", errors)


def check_status(doc):
    """What a controller writes in a resource's status: every field is in the schema, and the conditions are its kind's."""
    k, st, errors = KINDS[doc["kind"]], doc.get("status", {}), []
    label = f"{doc['kind']}/{doc['metadata']['name']}: status"
    check_unknown(k["status"], st, label, errors)
    errors += [f"{label}.{'.'.join(str(p) for p in e.absolute_path)}: {e.message}" for e in jsonschema.Draft7Validator(k["status"]).iter_errors(st)]
    errors += [f"{label}: {c['type']} isn't a condition of {doc['kind']}" for c in st.get("conditions", []) if c["type"] not in model.CONDITIONS[doc["kind"]]]
    return errors


CEL = celpy.Environment()


def cel(rule, value):
    prog = CEL.program(CEL.compile(rule))
    result = prog.evaluate({"self": celpy.json_to_cel(value)})
    if isinstance(result, Exception):
        raise result
    return bool(result)


def check_rules(s, v, path, errors):
    for r in s.get("x-kubernetes-validations", []):
        if "oldSelf" in r["rule"]:
            continue   # compares with the version before: only the API server has that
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
    check_unknown(k["spec"], doc.get("spec", {}), f"{label}: spec", errors)
    errors += [f"{label}: {n}: unknown field" for n in doc if n not in ("apiVersion", "kind", "metadata", "spec", "status")]
    if errors:
        return errors
    if k["scope"] == "Cluster" and "namespace" in doc["metadata"]:
        errors.append(f"{label}: a cluster-wide kind has no namespace")
    for r, m in k["root_rules"]:
        if not cel(r, doc):
            errors.append(f"{label}: {m}")
    check_rules(k["spec"], doc["spec"], f"{label} spec", errors)
    return errors


def check_config(schema, config, where):
    """A driver's settings against the schema it publishes."""
    config = copy.deepcopy(config)
    apply_defaults(schema, config)
    errors = [f"{where}: {'.'.join(str(p) for p in e.absolute_path) or 'config'}: {e.message}"
              for e in jsonschema.Draft7Validator(schema).iter_errors(config)]
    check_unknown(schema, config, where, errors)
    if not errors:
        check_rules(schema, config, where, errors)
    return errors


def check_platform(platform):
    """The Platform's `DriversFound` and `ConfigValid`."""
    errors, ps = [], platform["spec"]
    for n, p in ps["providers"].items():
        d = drivers.DRIVERS.get(p["driver"])
        if not d:
            errors.append(f"Platform: provider {n}: no driver named {p['driver']}")
            continue
        if d["url"] and "url" not in p:
            errors.append(f"Platform: provider {n}: driver {p['driver']} needs a url")
        wrong = check_config(d["config"], p.get("config", {}), f"Platform: provider {n}: config")
        errors += wrong
        if not wrong and "credential" not in p and drivers.keys_of(p):
            sets = " or ".join(" + ".join(s) for s in drivers.keys_of(p))
            errors.append(f"Platform: provider {n}: needs a credential, a Secret with {sets}")
    return errors + check_use("Platform", ps["use"], ps["providers"])


def check_use(who, use, providers):
    errors = []
    for part, n in use.items():
        d = drivers.DRIVERS.get(providers.get(n, {}).get("driver"))
        if n not in providers:
            errors.append(f"{who}: use.{part}: {n} is not one of the Platform's providers")
        elif d and part not in d["parts"]:
            errors.append(f"{who}: use.{part}: {n}'s driver, {providers[n]['driver']}, can't be used for {part}")
    return errors


def seconds(d):
    return sum(int(n) * {"s": 1, "m": 60, "h": 3600}[u] for n, u in re.findall(r"([0-9]+)([smh])", d))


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
    errors += check_platform(platform)
    orgs = {n: d for (_, n), d in by.get("Org", {}).items()}

    def driver_for(part, ns):
        """The description of the driver an Org uses for a part; None if it uses none, or one we don't know."""
        use = {"sandboxes": None, **ps["use"], **orgs.get(ns, {}).get("spec", {}).get("use", {})}
        if part == "sandboxes" and not use["sandboxes"]:
            return drivers.DRIVERS["substrate"]
        d = drivers.DRIVERS.get(ps["providers"].get(use.get(part), {}).get("driver"))
        return d if d and part in d["parts"] else None   # check_use reports one that doesn't fit

    def provider_for(part, ns):
        return {**ps["use"], **orgs.get(ns, {}).get("spec", {}).get("use", {})}.get(part)

    def uses(part, ns):
        return part == "sandboxes" or part in ps["use"] or part in orgs.get(ns, {}).get("spec", {}).get("use", {})

    def lacks(feature, ns):
        """Whether a driver the Org uses can't do it. Where the Org uses none for the part, that's reported instead."""
        found = [driver_for(part.strip(), ns) for part in drivers.FEATURES[feature][0].split(",")]
        return any(d and feature not in d["features"] for d in found)

    for n, o in orgs.items():
        errors += check_use(f"Org/{n}", o["spec"].get("use", {}), ps["providers"])
        for e in o["spec"].get("defaultEgress", []):
            if not has("EgressProfile", e):
                errors.append(f"Org/{n}: defaultEgress {e} is not an EgressProfile")
        others = [x for x in orgs if x != n and provider_for("traces", x) == provider_for("traces", n)]
        if others and provider_for("traces", n) and lacks("org-projects", n):
            errors.append(f"Org/{n}: shares {provider_for('traces', n)} with {', '.join(others)}, and its driver can't keep their traces apart")
        own = o["spec"].get("use", {})
        if own.get("identity", ps["use"]["identity"]) != ps["use"]["identity"]:
            for part in ("models", "tools"):
                d = driver_for(part, n)
                if d and part not in own and "org-issuers" not in d["features"]:
                    errors.append(f"Org/{n}: has its own identity provider, but the shared {part} gateway accepts only the Platform's tokens")
    for (_, n), m in by.get("Model", {}).items():
        p = ps["providers"].get(m["spec"]["provider"])
        if not p:
            errors.append(f"Model/{n}: provider {m['spec']['provider']} is not one of the Platform's providers")
        elif "model-api" not in drivers.DRIVERS.get(p["driver"], {"parts": ["model-api"]})["parts"]:
            errors.append(f"Model/{n}: provider {m['spec']['provider']} doesn't serve models")
        else:
            auth = drivers.auth_of(p)
            for o in orgs:
                gw = driver_for("models", o)
                if gw and auth and auth != "none" and auth not in gw["signs"]:
                    errors.append(f"Model/{n}: the model gateway's driver of Org {o} can't sign in to {m['spec']['provider']} ({auth})")
    # Operations, per Org: the Tools' and the Knowledge's search tools; whose identity each acts as, and its effect.
    ops, about = {}, {}
    for (ns, n), t in by.get("Tool", {}).items():
        if ns not in orgs:
            errors.append(f"Tool/{n}: namespace {ns} is not an Org")
            continue
        backend = t["spec"]["backend"]
        if not uses("tools", ns):
            errors.append(f"Tool/{n}: the Platform uses no provider for tools")
        if "openapi" in backend and lacks("openapi", ns):
            errors.append(f"Tool/{n}: the tool gateway's driver can't serve an openapi backend")
        if "codeSandbox" in backend:
            c, d = backend["codeSandbox"], driver_for("code", ns)
            if not uses("code", ns):
                errors.append(f"Tool/{n}: the Platform uses no provider for code")
            elif d:
                if c["language"] not in d["languages"]:
                    errors.append(f"Tool/{n}: the code driver doesn't run {c['language']}")
                if seconds(c["timeout"]) > seconds(d["longest"]):
                    errors.append(f"Tool/{n}: the code driver stops a run at {d['longest']}")
                if c["keep"] == "session" and lacks("code-sessions", ns):
                    errors.append(f"Tool/{n}: the code driver can't keep data for a session")
        for op in t["spec"]["operations"]:
            ops.setdefault(ns, set()).add(f"{n}.{op}")
            about[(ns, f"{n}.{op}")] = (t["spec"].get("actsAs", "user"), t["spec"]["operations"][op]["effect"])
    for (ns, n), kd in by.get("Knowledge", {}).items():
        if ns not in orgs:
            errors.append(f"Knowledge/{n}: namespace {ns} is not an Org")
            continue
        for part in ("knowledge", "tools"):
            if not uses(part, ns):
                errors.append(f"Knowledge/{n}: the Platform uses no provider for {part}")
        d = driver_for("knowledge", ns)
        if d:
            errors += check_config(d["resource_config"], kd["spec"].get("config", {}), f"Knowledge/{n}: config")
        mo = kd["spec"].get("embeddingModel")
        service = by.get("AccessPolicy", {}).get((ns, "default"), {}).get("spec", {}).get("services", {}).get("knowledge-base", {})
        if mo and not (has("Model", mo) and by["Model"][(None, mo)]["spec"].get("api", "").endswith("-embeddings")):
            errors.append(f"Knowledge/{n}: embeddingModel {mo} is not an embedding Model")
        elif mo and mo not in service.get("models", []):
            errors.append(f"Knowledge/{n}: the service knowledge-base isn't granted model {mo}")
        ops.setdefault(ns, set()).add(f"knowledge-{n}.search")
        about[(ns, f"knowledge-{n}.search")] = ("agent", "read")
    policies = {ns: d for (ns, n), d in by.get("AccessPolicy", {}).items()}
    for ns, pol in policies.items():
        # What the gateways can't enforce is refused, not dropped: `Enforceable`.
        sp, limits_ = pol["spec"], orgs.get(ns, {}).get("spec", {}).get("limits", {})
        grants = list(sp.get("agents", {}).values()) + list(sp.get("services", {}).values())
        needed = {"rate-limits": "perUser" in limits_ or any("perUser" in g or "rate" in g for g in grants),
                  "budgets": "modelTokensPerDay" in limits_ or any("budget" in g for g in grants),
                  "approvals": bool(sp.get("approvals"))}
        for feature, wanted in needed.items():
            if wanted and lacks(feature, ns):
                errors.append(f"AccessPolicy/{ns}: not Enforceable: {drivers.FEATURES[feature][1]}, which the gateway's driver can't enforce")
        if sp.get("approvals") and not uses("state", ns):
            errors.append(f"AccessPolicy/{ns}: not Enforceable: approvals, with no provider for state to record them")
        roles = set(orgs.get(ns, {}).get("spec", {}).get("roles", []))
        for op, rs in pol["spec"].get("roles", {}).items():
            if op not in ops.get(ns, set()):
                errors.append(f"AccessPolicy/{ns}: roles names {op}, which no Tool or Knowledge publishes")
            for r in rs:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: {op} names role {r}, which Org {ns} doesn't have")
        for name, held in sp.get("sets", {}).items():
            for op in held.get("tools", []):
                if about.get((ns, op), ("", ""))[1] == "irreversible":
                    errors.append(f"AccessPolicy/{ns}: sets.{name} withholds {op}: it's irreversible, so list it under each agent that needs it")
        for section in ("agents", "services", "sets"):
            for who, g in pol["spec"].get(section, {}).items():
                if section == "agents" and not has("Agent", who, ns):
                    errors.append(f"AccessPolicy/{ns}: agents.{who} is not an Agent")
                for op in g.get("tools", []):
                    if op not in ops.get(ns, set()):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted {op}, which nothing publishes")
                for mo in g.get("models", []):
                    if not has("Model", mo):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted model {mo}, which isn't a Model")
                for e in g.get("egress", []):
                    if not has("EgressProfile", e):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted egress {e}, which isn't an EgressProfile")
                for r in g.get("roles", []):
                    if r not in roles:
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} names role {r}, which Org {ns} doesn't have")
        for op, a in pol["spec"].get("approvals", {}).items():
            if op not in ops.get(ns, set()):
                errors.append(f"AccessPolicy/{ns}: approvals names {op}, which nothing publishes")
            for r in a["by"]:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: approvals of {op} name role {r}, which Org {ns} doesn't have")
        for lo, a in pol["spec"].get("loops", {}).items():
            if not has("Loop", lo, ns):
                errors.append(f"AccessPolicy/{ns}: loops.{lo} is not a Loop")
            for r in a["startedBy"]:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: loops.{lo} names role {r}, which Org {ns} doesn't have")

    def granted(ns, agent):
        """An agent's rights in full: its own, and its sets' except what's irreversible."""
        sp = policies.get(ns, {}).get("spec", {})
        g = sp.get("agents", {}).get(agent, {})
        full = {**g, **{k: list(g.get(k, [])) for k in ("tools", "models", "egress")}}
        for name in g.get("sets", []):
            for k, names in sp.get("sets", {}).get(name, {}).items():
                full[k] += [x for x in names if x not in full[k] and not (k == "tools" and about.get((ns, x), ("", ""))[1] == "irreversible")]
        return full

    def unattended(who, ns, needed):
        """What a run nobody asked for can't do: act as a user, or do the irreversible without an approver."""
        approvals = policies.get(ns, {}).get("spec", {}).get("approvals", {})
        for op in needed:
            acts_as, effect = about.get((ns, op), ("agent", "read"))
            if acts_as == "user":
                errors.append(f"{who}: nobody asks in its runs, so it can't use {op}, which acts as the user")
            elif effect == "irreversible" and op not in approvals:
                errors.append(f"{who}: {op} is irreversible, and the AccessPolicy's approvals don't say who approves it")

    for (ns, n), a in by.get("Agent", {}).items():
        s = a["spec"]
        if ns not in orgs:
            errors.append(f"Agent/{n}: namespace {ns} is not an Org")
            continue
        for e in s.get("egress") or orgs[ns]["spec"].get("defaultEgress", []):
            if not has("EgressProfile", e):
                errors.append(f"Agent/{n}: egress {e} is not an EgressProfile")
        grant = granted(ns, n)
        if "budget" in grant and grant["budget"]["then"] not in grant["models"]:
            errors.append(f"AccessPolicy/{ns}: agents.{n}: its budget's fallback model {grant['budget']['then']} isn't granted")
        missing = [t for t in s.get("needs", {}).get("tools", []) if t not in grant.get("tools", [])]
        missing += [m for m in s.get("needs", {}).get("models", []) if m not in grant.get("models", [])]
        default = orgs[ns]["spec"].get("defaultEgress", [])
        missing += [f"egress {e}" for e in s.get("egress", []) if e not in default + grant.get("egress", [])]
        if missing:
            errors.append(f"Agent/{n}: not Granted: {', '.join(missing)}")
        if s.get("fallback") and lacks("fallback", ns):
            errors.append(f"Agent/{n}: the model gateway's driver can't fall back to another Model")
        for pair in s.get("fallback", {}).items():
            apis = [by["Model"][(None, m)]["spec"].get("api", "openai-chat") for m in pair if has("Model", m)]
            if len(set(apis)) > 1:
                errors.append(f"Agent/{n}: {pair[0]} can't fall back to {pair[1]}: they're called in different formats, {' and '.join(apis)}")
            elif any(x.endswith("-embeddings") for x in apis):
                errors.append(f"Agent/{n}: {pair[0]} is an embedding model, which has no fallback: two models' vectors can't be compared")
        if s["archetype"] == "session" and lacks("suspend", ns):
            errors.append(f"Agent/{n}: the sandboxes' driver can't suspend, which session agents need")
        if "schedule" in s:
            unattended(f"Agent/{n}", ns, s.get("needs", {}).get("tools", []))
        for ev in s.get("evals", []):
            e = by.get("Eval", {}).get((ns, ev["name"]))
            if not e:
                errors.append(f"Agent/{n}: eval {ev['name']} is not an Eval of Org {ns}")
                continue
            judge = e["spec"].get("conversations", {}).get("models", {}).get("judge")
            if judge and judge in s.get("needs", {}).get("models", []):
                errors.append(f"Agent/{n}: eval {ev['name']} is judged by {judge}, which the agent itself uses")
            for u in e["spec"]["users"]:
                if "roles" in grant and u["role"] not in grant["roles"]:
                    errors.append(f"Agent/{n}: eval {ev['name']}: {u['name']}'s role {u['role']} may not use the agent")
    for (ns, n), e in by.get("Eval", {}).items():
        if ns not in orgs:
            errors.append(f"Eval/{n}: namespace {ns} is not an Org")
            continue
        for u in e["spec"]["users"]:
            if u["role"] not in orgs[ns]["spec"]["roles"]:
                errors.append(f"Eval/{n}: user {u['name']} has role {u['role']}, which Org {ns} doesn't have")
        granted = policies.get(ns, {}).get("spec", {}).get("services", {}).get("eval-runner", {}).get("models", [])
        talk = e["spec"].get("conversations", {})
        framework = drivers.DRIVERS.get(talk.get("driver", "metis"), {"parts": []})
        if talk and "evals" not in framework["parts"]:
            errors.append(f"Eval/{n}: no eval driver named {talk['driver']}")
        if talk and not uses("traces", ns):
            errors.append(f"Eval/{n}: the Platform uses no provider for traces, which conversations are graded from")
        store = driver_for("traces", ns)
        if talk and store and framework.get("reads") and store["read_api"] not in framework["reads"]:
            errors.append(f"Eval/{n}: its driver, {talk['driver']}, can't read traces from {provider_for('traces', ns)}: it reads {', '.join(framework['reads'])}")
        for part, mo in talk.get("models", {}).items():
            if not has("Model", mo):
                errors.append(f"Eval/{n}: {part} model {mo} isn't a Model")
            elif by["Model"][(None, mo)]["spec"].get("api", "openai-chat") != framework.get("model_api", "openai-chat"):
                errors.append(f"Eval/{n}: {part} model {mo} isn't called as {framework['model_api']}, the only format its driver speaks")
            elif mo not in granted:
                errors.append(f"Eval/{n}: the service eval-runner isn't granted model {mo}")
    for (ns, n), lo in by.get("Loop", {}).items():
        s, who = lo["spec"], f"Loop/{n}"
        if ns not in orgs:
            errors.append(f"{who}: namespace {ns} is not an Org")
            continue
        if not uses("state", ns):
            errors.append(f"{who}: the Platform uses no provider for state, to record its runs in")
        policy = policies.get(ns, {}).get("spec", {})
        for st in s["stages"]:
            a = by.get("Agent", {}).get((ns, st["agent"]))
            if not a or a["spec"]["archetype"] != "task" or "schedule" in a["spec"]:
                errors.append(f"{who}: stage {st['name']}: {st['agent']} is not a task Agent of Org {ns} without a schedule")
                continue
            unattended(f"{who}: stage {st['name']}", ns, a["spec"].get("needs", {}).get("tools", []))
            for i, d in a["spec"].get("task", {}).get("input", {}).items():
                if s.get("input", {}).get(i, {}).get("type") != d.get("type"):
                    errors.append(f"{who}: stage {st['name']}: {st['agent']} takes input {i}, which the Loop doesn't give it")
        runner = policy.get("services", {}).get("loop-runner", {}).get("tools", [])
        for t in s.get("targets", []):
            if about.get((ns, t["operation"])) != ("agent", "read"):
                errors.append(f"{who}: target {t['name']}: {t['operation']} isn't a read operation that acts as the agent")
            elif t["operation"] not in runner:
                errors.append(f"{who}: target {t['name']}: the service loop-runner isn't granted {t['operation']}")
        for r in s["escalate"]["to"]:
            if r not in orgs[ns]["spec"]["roles"]:
                errors.append(f"{who}: escalates to role {r}, which Org {ns} doesn't have")
        if s["trigger"].get("person") and n not in policy.get("loops", {}):
            errors.append(f"{who}: people start it, and the AccessPolicy's loops don't say who may")
    return errors


def revision_hash(spec):
    """What makes an Agent's revision: a change to anything else applies in place."""
    spec = copy.deepcopy(spec)
    apply_defaults(KINDS["Agent"]["spec"], spec)
    made_of = {f: spec.get(f) for f in ("image", "settings", "resources", "port")}
    return hashlib.sha256(json.dumps(made_of, sort_keys=True, default=str).encode()).hexdigest()[:16]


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
    extra = [p for p in glob.glob(os.path.join(ROOT, "crds", "*.yaml")) if p not in outputs]
    stale = extra + [p for p, c in outputs.items() if not os.path.exists(p) or open(p).read() != c]
    if check_only and stale:
        print("out of date (run schema/generate.py):", *[os.path.relpath(p, ROOT) for p in stale], sep="\n  ")
        return 1
    for p in extra:
        os.remove(p)
        print("removed", os.path.relpath(p, ROOT))
    for p in stale[len(extra):]:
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
        if d["kind"] == "Platform":
            errors += [f"{where} {e}" for e in check_platform(d)]
    if errors:
        print(f"{len(errors)} problem(s):", *errors, sep="\n  ")
        return 1
    print(f"ok: {len(examples)} example resources and {len(in_docs)} in the docs are valid, and their references resolve")
    return 0


if __name__ == "__main__":
    sys.exit(main())
