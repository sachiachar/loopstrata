"""Setting up from nothing: what can be connected, and which step comes next, for whom."""
import re

import drivers
import model
import references

CONTROLLER_NAMESPACE = "loopstrata-system"
LABELS = {n: d["title"] for n, d in drivers.DRIVERS.items()}


def fields(schema, path=()):
    """A driver's settings, flat, for a form. One whose description starts with `oauth`: only counts with that `auth`."""
    out = []
    for n, c in schema.get("properties", {}).items():
        if c["type"] == "object":
            if "properties" in c:
                out += fields(c, (*path, n))
            continue      # free-form maps are for YAML
        when = re.match(r"`(\w+)`: ", c["description"])
        text = c["description"][when.end():] if when else c["description"]
        out.append({"path": [*path, n], "type": c["type"], "enum": c.get("enum"), "default": c.get("default"), "when": when and when[1],
                    "required": n in schema.get("required", []) or n == "tokenUrl", "description": (text[0].upper() + text[1:]).replace("`", "")})
    return out


def options(platform):
    """The drivers, what each is for, and what the platform uses already."""
    spec = platform["doc"]["spec"]
    ds = [{"name": n, "label": LABELS.get(n, n), "parts": d["parts"], "url": d["url"], "hosts": d.get("hosts", []), "fields": fields(d["config"]), "keys": d["keys"], "keysByAuth": d.get("keys_by_auth")}
          for n, d in drivers.DRIVERS.items()]
    return {"drivers": ds, "parts": {p: d.replace("`", "") for p, d in model.PARTS.items()}, "namespace": CONTROLLER_NAMESPACE,
            "providers": {n: p["driver"] for n, p in spec["providers"].items()}, "use": spec["use"]}


def steps(console, me, org):
    """From nothing to a first agent: each step, who takes it, and whether it's done. Worked out from what's there, so it can't go stale."""
    objects, platform = console.objects(me), console.cluster.platform()["doc"]["spec"]
    orgs = [k[2] for k in objects if k[0] == "Org"]
    org = org if org in orgs else next(iter(orgs), None)
    models = [k for k, o in objects.items() if k[0] == "Model" and not o["doc"]["spec"]["api"].endswith("-embeddings")]
    agents = {k[2]: o for k, o in objects.items() if k[0] == "Agent" and k[1] == org}
    opened = {}
    for c in console.changes(me):
        for t in c["touches"]:
            if t["org"] in (None, org) or t["kind"] == "Org":
                opened.setdefault(t["kind"], c["id"])
    ready = {"platform": bool(platform["providers"]) and bool(models), "org": bool(org), "agent": bool(agents)}
    policy = objects.get(("AccessPolicy", org, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
    about = references.operations(console.cluster.docs())

    def usable(agent):
        """It's granted what it needs, and somebody may use each tool that acts as the user."""
        return not agent["status"].get("missingGrants") and all(policy.get("roles", {}).get(t) for t in agent["doc"]["spec"].get("needs", {}).get("tools", []) if about.get((org, t), ("agent",))[0] == "user")
    granted = next((n for n, o in agents.items() if usable(o)), None)
    no_gateway = ready["platform"] and "tools" not in platform["use"]

    def step(id, title, text, role, done, can, kind, **more):
        return {"id": id, "title": title, "text": text, "role": role, "owner": console.role_name(role), "may": me.has(role, org if role not in ("platform-admin",) else "*"),
                "people": console.who_has(role, org), "done": done, "ready": can and not done, "change": opened.get(kind) if can and not done else None, **more}
    out = [
        step("platform", "Connect the platform", "Say which sign-in, gateways and model services agents go through. Nothing is installed: they're products you already run.",
             "platform-admin", ready["platform"], True, "Platform"),
        step("org", "Add an Org", "A customer or department. Its agents, tools and rights are kept apart from every other Org's.", "platform-admin", ready["org"], ready["platform"], "Org"),
        step("tool", "Connect a tool", "A business API or MCP server that agents may call. An agent can also do without." if not no_gateway else
             "It needs a tool gateway first, and the platform has none. Connect one on the Platform page, or go on without tools.",
             "api-owner", any(k[0] in ("Tool", *references.PUBLISHES) and k[1] == org for k in objects), ready["org"] and not no_gateway, "Tool", optional=True),
        step("agent", "Define the first agent", "Pick its image, the models and tools it needs, and who uses it.", "agent-team", ready["agent"], ready["org"], "Agent"),
        step("rights", "Approve the rights", "What agents may use, and which roles may use each tool. Someone else decides this than who asks, and until then the agent waits.", "security-owner",
             bool(granted), ready["agent"], "AccessPolicy", agent=granted or next(iter(agents), None)),
    ]
    following = next((s["id"] for s in out if not s["done"] and s["ready"] and not s.get("optional")), None)
    return {"org": org, "orgs": orgs, "steps": out, "next": following, "done": all(s["done"] or s.get("optional") for s in out)}
