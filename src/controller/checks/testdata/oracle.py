"""What the checks in Python say, for the Go tests to compare with: it reads a list of {"ask", "args"} and writes a list of answers.

`args` are JSON texts, so that each language reads the numbers in them by itself. An answer is null where Python raises an error.
"""
import copy
import json
import pathlib
import sys
import traceback

SRC = pathlib.Path(__file__).parents[3]
CASES = SRC.parent / "tests" / "fixtures" / "cases"
sys.path[:0] = [str(SRC / "schema"), str(SRC)]
import checks  # noqa: E402
import drivers  # noqa: E402
import references  # noqa: E402


def rights(policy, agent, irreversible):
    full = references.rights_of(policy, agent, lambda op: "irreversible" if op in irreversible else "read")
    return [full["tools"], full["models"], full["egress"], "budget" in full]


def key(d):
    return d["kind"], d["metadata"].get("namespace"), d["metadata"]["name"]


SHARED = json.loads((CASES / "base.json").read_text(encoding="utf-8"))
BASE = [(key(d), d) for d in SHARED["resources"]]
drivers.DRIVERS.update(SHARED["drivers"])   # the drivers that only tests have


def references_of(case):
    """The findings of a case in the form of tests/fixtures/cases/, and its resources with their defaults. "refused" if the API server wouldn't take them."""
    put, without = case["put"], case.get("withoutFeature")
    if any([checks.check_resource(d, "") for d in put]):        # each, since it also sets the defaults
        return {"refused": True}
    docs = {**dict(BASE), **{key(d): d for d in put}}
    for d in case["remove"]:
        docs.pop((d["kind"], d["namespace"], d["name"]), None)
    had = copy.copy(drivers.DRIVERS)
    try:
        if without:
            d = had[without["driver"]]
            drivers.DRIVERS[without["driver"]] = {**d, "features": [f for f in d["features"] if f != without["feature"]]}
        return {"put": put, "findings": [vars(f) for f in references.check_references(list(docs.values()))]}
    except Exception:
        return {"error": traceback.format_exc()}
    finally:
        drivers.DRIVERS.update(had)


ASK = {
    "references": references_of,
    "hash": checks.revision_hash,
    "text": lambda v: json.dumps(checks.one_form(v), sort_keys=True, separators=(",", ":"), ensure_ascii=False),
    # How many problems: the words come from a library, and differ.
    "config": lambda driver, schema, config: len(checks.check_config(drivers.DRIVERS[driver][schema], config, "config")),
    "rights": rights,
    "address": lambda url, org: [references.address_error(url, org), references.shown(url)],
    "outside": references.outside,
    "operations": lambda docs: sorted([ns, op, *about] for (ns, op), about in references.operations(docs).items()),
}


def answer(q):
    try:
        return ASK[q["ask"]](*map(json.loads, q["args"]))
    except Exception:
        return None


sys.stdin.reconfigure(encoding="utf-8")
json.dump([answer(q) for q in json.load(sys.stdin)], sys.stdout)
