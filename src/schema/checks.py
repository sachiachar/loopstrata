"""Is one resource valid? Checked as the API server does: defaults applied, the schema, and every CEL rule.

Also a driver's settings against the schema it publishes, a resource's status, and what makes an Agent's revision.
Whether resources fit together is for references.py.
"""
import copy
import functools
import hashlib
import json
import re

import celpy
import jsonschema

import model

API_VERSION = f"{model.GROUP}/{model.VERSION}"
KINDS = {k["kind"]: k for k in model.KINDS}


def _pattern(validator, pattern, value, schema):
    if validator.is_type(value, "string") and not re.search(model.for_python(pattern), value):
        yield jsonschema.ValidationError(f"{value!r} does not match {pattern!r}")


Validator = jsonschema.validators.extend(jsonschema.Draft7Validator, {"pattern": _pattern})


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
    errors += [f"{label}.{'.'.join(str(p) for p in e.absolute_path)}: {e.message}" for e in Validator(k["status"]).iter_errors(st)]
    errors += [f"{label}: {c['type']} isn't a condition of {doc['kind']}" for c in st.get("conditions", []) if c["type"] not in model.CONDITIONS[doc["kind"]]]
    return errors


CEL = celpy.Environment()


@functools.lru_cache(maxsize=None)
def compiled(rule):
    return CEL.program(CEL.compile(rule))


def for_cel(v):
    """An integer of more than 64 bits is a double, as on the API server: CEL has no larger one."""
    if isinstance(v, dict):
        return {k: for_cel(x) for k, x in v.items()}
    if isinstance(v, list):
        return [for_cel(x) for x in v]
    return float(v) if isinstance(v, int) and not -2**63 <= v < 2**63 else v


def cel(rule, value):
    result = compiled(rule).evaluate({"self": celpy.json_to_cel(for_cel(value))})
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
        except Exception as e:  # a rule that fails to evaluate is a bug in the model. Its text could hold the value, which could be a secret
            errors.append(f"{path}: rule {r['rule']!r} failed: {type(e).__name__}")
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


def check_resource(doc, where):
    errors = []
    if not isinstance(doc.get("kind"), str) or not isinstance(doc.get("metadata"), dict):
        return [f"{where}: kind is text, and metadata is a map"]
    k = KINDS.get(doc.get("kind"))
    if doc.get("apiVersion") != API_VERSION or not k:
        return [f"{where}: not an {API_VERSION} kind"]
    meta = {"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}, "namespace": {"type": "string", "pattern": model.NAME, "maxLength": 63}}}
    if k["scope"] == "Namespaced":
        meta["required"] = ["name", "namespace"]
    whole = {"type": "object", "required": ["apiVersion", "kind", "metadata", "spec"],
             "properties": {"metadata": meta, "spec": k["spec"]}}
    apply_defaults(k["spec"], doc.get("spec", {}))
    label = f"{where} {k['kind']}/{doc.get('metadata', {}).get('name')}"
    for e in Validator(whole).iter_errors(doc):
        errors.append(f"{label}: {'.'.join(str(p) for p in e.absolute_path)}: {e.message}")
    check_unknown(k["spec"], doc.get("spec", {}), f"{label}: spec", errors)
    errors += [f"{label}: {n}: unknown field" for n in doc if n not in ("apiVersion", "kind", "metadata", "spec", "status")]
    if errors:
        return errors
    if k["scope"] == "Cluster" and "namespace" in doc["metadata"]:
        errors.append(f"{label}: a cluster-wide kind has no namespace")
    for r, m in k["root_rules"]:
        try:
            if not cel(r, doc):
                errors.append(f"{label}: {m}")
        except Exception as e:
            errors.append(f"{label}: rule {r!r} failed: {type(e).__name__}")
    check_rules(k["spec"], doc["spec"], f"{label} spec", errors)
    return errors


WRONG = {"type": "needs the type {}", "pattern": "doesn't match {}", "minimum": "is less than {}", "maximum": "is more than {}",
         "minLength": "needs at least {} characters", "maxLength": "has more than {} characters", "minItems": "needs at least {} items", "maxItems": "has more than {} items",
         "minProperties": "needs at least {} fields", "maxProperties": "has more than {} fields"}


def wrong_setting(e):
    """What's wrong with a setting, without its value: somebody could have put a credential there by mistake, and the library's message repeats it."""
    if e.validator == "required":
        return e.message        # only the name of the field
    if e.validator == "enum":
        return f"needs one of {', '.join(map(str, e.validator_value))}"
    return WRONG.get(e.validator, f"doesn't fit the schema's {e.validator}").format(e.validator_value)


def check_config(schema, config, where):
    """A driver's settings against the schema it publishes. Never repeats a value."""
    config = copy.deepcopy(config)
    apply_defaults(schema, config)
    errors = [f"{where}: {'.'.join(str(p) for p in e.absolute_path) or 'config'}: {wrong_setting(e)}"
              for e in Validator(schema).iter_errors(config)]
    check_unknown(schema, config, where, errors)
    if not errors:
        check_rules(schema, config, where, errors)
    return errors


def one_form(v):
    """A value as the API server gives it back: 1.0 in YAML is 1 in JSON, and an integer of more than 64 bits is the nearest double."""
    if isinstance(v, dict):
        return {k: one_form(x) for k, x in v.items()}
    if isinstance(v, list):
        return [one_form(x) for x in v]
    if isinstance(v, int) and not -2**63 <= v < 2**63:
        v = float(v)
    return int(v) if isinstance(v, float) and v.is_integer() else v


def revision_hash(spec):
    """What makes an Agent's revision: a change to anything else applies in place.

    The hash is in the status of Agents that run. If it came out otherwise for the same Agent, each of them would be released again. So a change to how
    it's made, or to a default of these four fields, is a new form with its own number: docs/CONTROLLER.md#the-revisions-hash.
    """
    spec = copy.deepcopy(spec)
    apply_defaults(KINDS["Agent"]["spec"], spec)
    made_of = {f: spec.get(f) for f in ("image", "settings", "resources", "port")}
    text = json.dumps(one_form(made_of), sort_keys=True, separators=(",", ":"), ensure_ascii=False, default=str)
    return f"1-{hashlib.sha256(text.encode()).hexdigest()[:16]}"
