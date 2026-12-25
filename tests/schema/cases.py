"""The cases that the checks in Python and in Go share: resources, and the findings they must give.

  uv run python tests/schema/cases.py          writes tests/fixtures/cases/

They come from REFERENCES and FEATURES in test_model.py, so a new rule's case is shared too. Don't edit the files.

  base.json     the examples and the fixtures, complete and with their defaults, and the drivers that only tests have
  hashes.json   Agents' specs, and the hash that each gives
  any other     one case: what it changes in base.json, and the findings. Go may say a ConfigInvalid in other words
"""
import copy
import dataclasses
import json
import os
import re
import sys

if __name__ == "__main__":
    sys.path[:0] = [os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", *f) for f in (("src",), ("src", "schema"), ("src", "console"))]

import drivers
import references
from checks import API_VERSION, KINDS, apply_defaults, revision_hash
from generate import ROOT, for_controller
from test_model import EXAMPLES, FEATURES, MAY_NOT_READ, MAY_READ, REFERENCES, STAND_INS, agents_made, example, grant_tool, internal_egress, issuer_per_org, key, limit, own_identity, policy, provider, second_org, spec, stand_ins, tool_named

FOLDER = os.path.join(ROOT, "tests", "fixtures", "cases")


def tools_at(urls):
    """A Tool for each address."""
    def change(docs):
        for i, url in enumerate(urls):
            docs.append({**example("Tool", "orders"), "metadata": {"name": f"at-{i}", "namespace": "acme"}, "spec": {"backend": {"openapi": {"url": url}}, "operations": {"read": {"effect": "read"}}}})
    return change


# What REFERENCES doesn't have: many addresses at once, and what must be accepted.
MORE = [
    ("the examples", lambda ds: None),
    ("addresses that an Org may use", tools_at(MAY_READ)),
    ("addresses that an Org may not use", tools_at([url for url, _ in MAY_NOT_READ])),
    ("as many Agents as the limit", lambda ds: (limit(ds, 6), agents_made(ds))),
    ("a role may use what acts as the agent", lambda ds: (grant_tool(ds, "service-agent", "refunds.list_refunds"), policy(ds)["roles"].update({"refunds.list_refunds": ["support_staff"]}))),
    ("a short run, written with more digits than Python reads", lambda ds: spec(ds, "Tool", "code")["backend"]["codeSandbox"].update(timeout="0" * 5000 + "1s")),
    ("internal egress to the Org's own Service", lambda ds: internal_egress(ds, "*.acme.svc")),
    ("the Tools that the controller makes", lambda ds: (tool_named("memory-preferences", {"memory": {"name": "preferences"}})(ds),
                                                        tool_named("knowledge-policies", {"knowledge": {"name": "policies"}})(ds))),
    ("a Tool named like a Memory's, where there is no such Memory", tool_named("memory-notes")),
    ("an issuer for each Org, and gateways of its own", lambda ds: issuer_per_org(ds, "models", "tools", "code")),
    ("an Org's own identity provider stops no other Org at the shared gateway", lambda ds: (own_identity(ds), second_org(ds))),
    ("a gateway that two Orgs of one issuer share", lambda ds: (spec(ds, "Platform", "default")["providers"].update(second=copy.deepcopy(provider(ds, "mcp-gateway"))),
                                                                spec(ds, "Org", "acme").update(use={"tools": "second"}), second_org(ds, tools="second"))),
    ("a gateway with an audience of its own", lambda ds: provider(ds, "ai-gateway").update(audience="shop")),
    ("no audit record", lambda ds: (spec(ds, "Org", "acme").pop("audit"), spec(ds, "Platform", "default")["use"].pop("audit"))),
]

IMAGE = "registry.example.com/agent@sha256:" + "0" * 64
HASHED = [
    {"image": IMAGE},                                                                   # every default, and no settings
    {"image": IMAGE, "port": 8080, "resources": {}, "settings": {}},                    # empty isn't missing
    {"image": IMAGE, "resources": {"cpu": "500m"}, "port": 9000},                       # half of the defaults
    {"image": IMAGE, "replicas": 3, "needs": {"models": ["claude-haiku-4-5"]}},         # what makes no revision
    {"image": IMAGE, "settings": {"text": "café <b> & more", "b": [1, 2.5, True, None], "a": {"z": 1, "y": ""}}},
    {"image": IMAGE, "settings": {"n": 1}},
    {"image": IMAGE, "settings": {"n": 1.0}},                                           # the same hash as the one before
    {"image": IMAGE, "settings": {"n": [0, -0.0, -1.0, {"deep": [2.0, [3.0]]}]}},
    {"image": IMAGE, "settings": {"n": [0.1, 1.5, -2.75, 1e-4, 1e-5, 1.5e-7, 123456789.125, 0.1 + 0.2]}},
    {"image": IMAGE, "settings": {"n": [2**53, 2**53 + 1, 2**63 - 1, -2**63]}},         # exact, though a double isn't
    {"image": IMAGE, "settings": {"n": [2**63, 12345678901234567890, 1e16, 1e21, 1.5e300]}},      # the API server keeps these as doubles
    {"image": IMAGE, "settings": {"t": "\"\\/\b\f\n\r\t\x01\x1f\x7f", "u": "  ﻿", "e": "\U0001f600", "c": "é"}},
    {"image": IMAGE, "settings": {"é": 1, "z": 2, "Z": 3, "a b": 4, "": 5, "￿": 6, "\U0001f600": 7, "10": 8, "9": 9}},
]


def findings(docs, without=None):
    with stand_ins():
        if not without:
            return references.check_references(docs)
        d = drivers.DRIVERS[without["driver"]]
        drivers.DRIVERS[without["driver"]] = {**d, "features": [f for f in d["features"] if f != without["feature"]]}
        try:
            return references.check_references(docs)
        finally:
            drivers.DRIVERS[without["driver"]] = d


def complete(docs):
    for d in docs:
        d.setdefault("apiVersion", API_VERSION)
        apply_defaults(KINDS[d["kind"]]["spec"], d["spec"])
    return docs


def case(name, change, without=None):
    base, docs = {key(d): d for d in complete(copy.deepcopy(EXAMPLES))}, complete(copy.deepcopy(EXAMPLES))
    change(docs)
    after = {key(d): d for d in complete(docs)}
    out = {"name": name, "put": [d for k, d in after.items() if d != base.get(k)], "remove": [dict(zip(("kind", "namespace", "name"), k)) for k in base if k not in after]}
    if without:
        out["withoutFeature"] = without
    found = [dataclasses.asdict(f) for f in findings(list(after.values()), without)]
    return {**out, "findings": sorted(found, key=lambda f: json.dumps(f, sort_keys=True))}


def cases():
    out = [case(name, change) for name, change in MORE] + [case(name, change) for name, change, _ in REFERENCES]
    out += [case(f"{driver} without {feature}", *(change or [lambda ds: None]), {"driver": driver, "feature": feature}) for driver, feature, _, *change in FEATURES]
    return out


def files():
    """What each file must hold."""
    shared = cases()
    made = {re.sub(r"[^a-z0-9]+", "-", c["name"].lower().replace("'", "")).strip("-"): c for c in shared}
    assert len(made) == len(shared), "two cases have the same file"
    made |= {"base": {"resources": complete(copy.deepcopy(EXAMPLES)), "drivers": {n: for_controller(d) for n, d in STAND_INS.items()}}, "hashes": [{"spec": s, "hash": revision_hash(s)} for s in HASHED]}
    return {f"{n}.json": json.dumps(x, indent=1, ensure_ascii=False) + "\n" for n, x in made.items()}


def on_disk():
    return {f: open(os.path.join(FOLDER, f), encoding="utf-8").read() for f in os.listdir(FOLDER)} if os.path.isdir(FOLDER) else {}


if __name__ == "__main__":
    wanted = files()
    os.makedirs(FOLDER, exist_ok=True)
    for old in set(on_disk()) - set(wanted):
        os.remove(os.path.join(FOLDER, old))
    for name, text in wanted.items():
        open(os.path.join(FOLDER, name), "w", encoding="utf-8").write(text)
    print(f"wrote {len(wanted)} files in tests/fixtures/cases")
