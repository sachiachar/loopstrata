"""What the checks accept and the controller doesn't do: what comes after version 1 (docs/CONTROLLER.md, "What version 1 covers"), and what isn't built yet."""
import re

USE = {"identity", "models", "tools", "knowledge", "sandboxes", "audit"}
DRIVERS = {"keycloak", "agentgateway", "akamai-ai-api-manager", "anthropic", "openai-compatible", "ragflow", "langfuse", "otlp", "substrate", "s3"}

# What the controller has code for today. tests/assistant/ compares both with that code.
HANDLED = {"Platform", "Org", "Model", "EgressProfile", "Tool", "AccessPolicy", "Agent"}
BEGUN = {"keycloak", "agentgateway", "langfuse", "substrate", "anthropic", "openai-compatible"}


def comes_later(doc):
    """What one valid resource has that comes after version 1, in words. Nothing if version 1 accepts it."""
    kind, s = doc["kind"], doc["spec"]
    if kind in ("Memory", "Loop"):
        return [f"the kind {kind}"]
    out = []
    if kind == "Platform":
        out += [f"use.{p}" for p in sorted(set(s["use"]) - USE)] + [f"the driver {d}" for d in sorted({p["driver"] for p in s["providers"].values()} - DRIVERS)]
    if kind == "Org":
        out += [f"use.{p}" for p in sorted(set(s.get("use", {})) - USE)] + [f"limits.{f}" for f in ("costPerMonth", "warnAt") if f in s.get("limits", {})]
        out += [f"the driver {d}" for d in sorted({s["traces"]["driver"]} - DRIVERS)] if "traces" in s else []
    if kind == "Agent" and s.get("archetype", "service") != "service":
        out.append(f"the archetype {s['archetype']}")
    if kind == "Tool":
        out += [f"backend.{b}" for b in sorted(set(s["backend"]) - {"openapi", "mcp"})]
    if kind == "Eval" and "conversations" in s:
        out.append("conversations")
    if kind == "Knowledge":
        out += ["embeddingModel"] if "embeddingModel" in s else []
        out += ["a source that isn't git"] if any("git" not in x for x in s["sources"]) else []
    if kind == "AccessPolicy":
        out += ["approvals"] if "approvals" in s else []
        out += [w for w in ("costPerMonth", "warnAt") if re.search(rf"'{w}':", str(s))]
    if kind == "Hold" and "loop" in s:
        out.append("a Hold on a Loop")
    return out


def not_built(doc):
    """What one valid resource, with its defaults, needs of the controller and version 1 will have, but nobody has built yet."""
    kind, s = doc["kind"], doc["spec"]
    if kind not in HANDLED | {"Memory", "Loop"}:
        return [f"the kind {kind}"]
    if kind == "Platform":
        return [f"the driver {d}" for d in sorted({p["driver"] for p in s["providers"].values()} & DRIVERS - BEGUN)]
    if kind == "Org" and s.get("traces", {}).get("driver") in DRIVERS - BEGUN:
        return [f"the driver {s['traces']['driver']}"]
    if kind == "Agent" and any(e.get("blocks") for e in s.get("evals", [])):
        return ["Evals that block a revision, so it never starts"]
    return []
