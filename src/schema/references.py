"""Do resources fit together? What the controller reports in conditions such as `Granted`: every name refers to something,
each agent has the rights it needs, and the drivers can do what's asked of them.

Whether one resource is valid by itself is for checks.py: check that first, since these rely on it.
"""
import re
from urllib.parse import urlsplit

import drivers
import model
from checks import check_config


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


PUBLISHES = {"Knowledge": "knowledge-", "Memory": "memory-"}     # the kinds whose Tool the controller makes, and what its name starts with


def operations(docs):
    """Every operation, by its Org and name: whose identity it acts as, and its effect. A Knowledge and a Memory publish theirs."""
    about = {}
    for d in docs:
        ns, n = d["metadata"].get("namespace"), d["metadata"]["name"]
        if d["kind"] == "Tool":
            for op, o in d["spec"]["operations"].items():
                about[(ns, f"{n}.{op}")] = (d["spec"].get("actsAs", "user"), o["effect"])
        elif d["kind"] == "Knowledge":
            about[(ns, f"knowledge-{n}.search")] = ("agent", "read")
        elif d["kind"] == "Memory":
            about.update({(ns, f"memory-{n}.{op}"): ("user", effect) for op, effect in model.MEMORY_OPERATIONS.items()})
    return about


def rights_of(policy, agent, effect_of):
    """An agent's rights in full, from an AccessPolicy's spec: its own, and its sets' except what's irreversible."""
    g = policy.get("agents", {}).get(agent, {})
    full = {**g, **{k: list(g.get(k, [])) for k in ("tools", "models", "egress")}}
    for name in g.get("sets", []):
        for k, names in policy.get("sets", {}).get(name, {}).items():
            full[k] += [x for x in names if x not in full[k] and not (k == "tools" and effect_of(x) == "irreversible")]
    return full


def address_error(url, ns):
    """Why the platform won't read an address that an Org's team wrote; None if it may.

    The platform reads it from inside the cluster, so it could reach what the team can't: another Org's Service, or the platform's own. This looks at the
    name only. What the name resolves to is for the controller: docs/CONTROLLER.md#reading-what-an-org-points-to.
    """
    try:
        u = urlsplit(url)
        host, _ = (u.hostname or "").removesuffix("."), u.port
    except ValueError:
        return "isn't an address"
    if "@" in u.netloc or "\\" in url:
        return "has a user name or a backslash in it"
    if not re.fullmatch(r"[a-z0-9_-]+([.][a-z0-9_-]+)+", host):
        return "needs a full host name"                 # no IPv6, no `localhost`, no name that the cluster completes
    labels = host.split(".")
    if re.fullmatch(r"[0-9]+|0x[0-9a-f]*", labels[-1]):
        return "is an IP address: use a name"           # 10.0.0.1, and also 127.1 and 0x7f.1
    service = host.removesuffix(".cluster.local").split(".")
    if service[-1] == "svc":
        return None if len(service) >= 3 and service[-2] == ns else f"is a Service outside the Org's namespace, {ns}"
    if labels[-1] in ("local", "localhost", "internal"):
        return "is a name inside the cluster or its network"
    if u.scheme != "https":
        return "needs https: http is only for a Service in the Org's namespace"
    return None


def outside(profile, ns):
    """The hosts of an `internal` EgressProfile that an Org's agents may not reach, and why: in the cluster, only its own Services."""
    if not profile["spec"].get("internal"):
        return []                                       # the schema keeps the others out of the cluster
    found = [(scheme, h) for r in profile["spec"]["rules"] for scheme in ("https", "http") for h in r.get(scheme, {}).get("hosts", [])]
    # A wildcard is checked as one name that it matches.
    return [f"{scheme}://{h} {wrong}" for scheme, h in found if (wrong := address_error(f"{scheme}://{h.replace('*', 'any')}", ns))]


def check_sources(who, ns, sources):
    """The addresses of git repositories and buckets."""
    found = [(k, s[k].get("repo") or s[k].get("url")) for s in sources for k in ("git", "bucket") if k in s]
    return [f"{who}: {k} {url} {wrong}" for k, url in found if (wrong := address_error(url, ns))]


class Given:
    """The resources to check, with what several checks ask of them."""

    def __init__(self, docs, platform):
        self.by = {}
        for d in docs:
            self.by.setdefault(d["kind"], {})[(d["metadata"].get("namespace"), d["metadata"]["name"])] = d
        self.platform = platform["spec"]
        self.orgs = {n: d for (_, n), d in self.by.get("Org", {}).items()}
        self.policies = {ns: d for (ns, n), d in self.by.get("AccessPolicy", {}).items()}
        # Operations, per Org: the Tools', and those a Knowledge and a Memory publish; whose identity each acts as, and its effect.
        self.about, self.ops = {k: v for k, v in operations(docs).items() if k[0] in self.orgs}, {}
        for ns, op in self.about:
            self.ops.setdefault(ns, set()).add(op)

    def has(self, kind, n, ns=None):
        return (ns, n) in self.by.get(kind, {})

    def used(self, ns):
        """The provider an Org uses for each part: its own, or the Platform's."""
        return {**self.platform["use"], **self.orgs.get(ns, {}).get("spec", {}).get("use", {})}

    def provider_for(self, part, ns):
        return self.used(ns).get(part)

    def driver_for(self, part, ns):
        """The description of the driver an Org uses for a part; None if it uses none, or one we don't know."""
        name = self.provider_for(part, ns)
        if part == "sandboxes" and not name:
            return drivers.DRIVERS["substrate"]
        d = drivers.DRIVERS.get(self.platform["providers"].get(name, {}).get("driver"))
        return d if d and part in d["parts"] else None   # check_use reports one that doesn't fit

    def uses(self, part, ns):
        return part == "sandboxes" or part in self.used(ns)

    def lacks(self, feature, ns):
        """Whether a driver the Org uses can't do it. Where the Org uses none for the part, that's reported instead."""
        found = [self.driver_for(part.strip(), ns) for part in drivers.FEATURES[feature][0].split(",")]
        return any(d and feature not in d["features"] for d in found)

    def unattended(self, who, ns, needed):
        """What a run nobody asked for can't do: act as a user, or do the irreversible without an approver."""
        errors, approvals = [], self.policies.get(ns, {}).get("spec", {}).get("approvals", {})
        for op in needed:
            acts_as, effect = self.about.get((ns, op), ("agent", "read"))
            if acts_as == "user":
                errors.append(f"{who}: nobody asks in its runs, so it can't use {op}, which acts as the user")
            elif effect == "irreversible" and op not in approvals:
                errors.append(f"{who}: {op} is irreversible, and the AccessPolicy's approvals don't say who approves it")
        return errors


def check_orgs(given):
    """What an Org uses, its egress, and what sharing a provider with another needs."""
    errors = []
    for n, o in given.orgs.items():
        errors += check_use(f"Org/{n}", o["spec"].get("use", {}), given.platform["providers"])
        for e in o["spec"].get("defaultEgress", []):
            if not given.has("EgressProfile", e):
                errors.append(f"Org/{n}: defaultEgress {e} is not an EgressProfile")
        others = [x for x in given.orgs if x != n and given.provider_for("traces", x) == given.provider_for("traces", n)]
        if others and given.provider_for("traces", n) and given.lacks("org-projects", n):
            errors.append(f"Org/{n}: shares {given.provider_for('traces', n)} with {', '.join(others)}, and its driver can't keep their traces apart")
        if "audit" in o["spec"]:
            if not given.uses("audit", n):
                errors.append(f"Org/{n}: not AuditReady: the Platform uses no provider for audit, to keep its record in")
            elif given.provider_for("audit", n) == given.provider_for("history", n):
                errors.append(f"Org/{n}: not AuditReady: {given.provider_for('audit', n)} keeps the history too, and whoever reads that could read the audit record")
        own = o["spec"].get("use", {})
        if own.get("identity", given.platform["use"]["identity"]) != given.platform["use"]["identity"]:
            for part in ("models", "tools"):
                d = given.driver_for(part, n)
                if d and part not in own and "org-issuers" not in d["features"]:
                    errors.append(f"Org/{n}: has its own identity provider, but the shared {part} gateway accepts only the Platform's tokens")
    return errors


def check_models(given):
    """A Model's provider, and whether each Org's gateway can sign in to it."""
    errors = []
    for (_, n), m in given.by.get("Model", {}).items():
        p = given.platform["providers"].get(m["spec"]["provider"])
        if not p:
            errors.append(f"Model/{n}: provider {m['spec']['provider']} is not one of the Platform's providers")
        elif "model-api" not in drivers.DRIVERS.get(p["driver"], {"parts": ["model-api"]})["parts"]:
            errors.append(f"Model/{n}: provider {m['spec']['provider']} doesn't serve models")
        else:
            auth = drivers.auth_of(p)
            for o in given.orgs:
                gw = given.driver_for("models", o)
                if gw and auth and auth != "none" and auth not in gw["signs"]:
                    errors.append(f"Model/{n}: the model gateway's driver of Org {o} can't sign in to {m['spec']['provider']} ({auth})")
    return errors


def check_tools(given):
    """A Tool's backend, and what its drivers can do."""
    errors = []
    for (ns, n), t in given.by.get("Tool", {}).items():
        if ns not in given.orgs:
            errors.append(f"Tool/{n}: namespace {ns} is not an Org")
            continue
        backend = t["spec"]["backend"]
        direct = backend.get("codeSandbox", {}).get("route") == "direct"
        if not direct and not given.uses("tools", ns):
            errors.append(f"Tool/{n}: the Platform uses no provider for tools")
        for k in ("openapi", "mcp"):
            if k in backend and (wrong := address_error(backend[k]["url"], ns)):
                errors.append(f"Tool/{n}: {k} {backend[k]['url']} {wrong}")
        if "openapi" in backend and given.lacks("openapi", ns):
            errors.append(f"Tool/{n}: the tool gateway's driver can't serve an openapi backend")
        if "codeSandbox" in backend:
            c, d = backend["codeSandbox"], given.driver_for("code", ns)
            if not given.uses("code", ns):
                errors.append(f"Tool/{n}: the Platform uses no provider for code")
            elif d:
                if c["language"] not in d["languages"]:
                    errors.append(f"Tool/{n}: the code driver doesn't run {c['language']}")
                if seconds(c["timeout"]) > seconds(d["longest"]):
                    errors.append(f"Tool/{n}: the code driver stops a run at {d['longest']}")
                if c["keep"] == "session" and given.lacks("code-sessions", ns):
                    errors.append(f"Tool/{n}: the code driver can't keep data for a session")
                if direct and given.lacks("direct", ns):
                    errors.append(f"Tool/{n}: the code driver can't check who may use it, so it can't be reached directly: route must be gateway")
                elif direct and given.provider_for("identity", ns) != given.platform["use"]["identity"] and "code" not in given.orgs[ns]["spec"].get("use", {}) and "org-issuers" not in d["features"]:
                    errors.append(f"Tool/{n}: Org {ns} has its own identity provider, but the shared code sandbox accepts only the Platform's tokens")
    return errors


def check_knowledge(given):
    """A Knowledge's providers, settings and embedding model."""
    errors = []
    for (ns, n), kd in given.by.get("Knowledge", {}).items():
        if ns not in given.orgs:
            errors.append(f"Knowledge/{n}: namespace {ns} is not an Org")
            continue
        for part in ("knowledge", "tools"):
            if not given.uses(part, ns):
                errors.append(f"Knowledge/{n}: the Platform uses no provider for {part}")
        d = given.driver_for("knowledge", ns)
        if d:
            errors += check_config(d["resource_config"], kd["spec"].get("config", {}), f"Knowledge/{n}: config")
        errors += check_sources(f"Knowledge/{n}", ns, kd["spec"]["sources"])
        mo = kd["spec"].get("embeddingModel")
        service = given.by.get("AccessPolicy", {}).get((ns, "default"), {}).get("spec", {}).get("services", {}).get("knowledge-base", {})
        if mo and not (given.has("Model", mo) and given.by["Model"][(None, mo)]["spec"].get("api", "").endswith("-embeddings")):
            errors.append(f"Knowledge/{n}: embeddingModel {mo} is not an embedding Model")
        elif mo and mo not in service.get("models", []):
            errors.append(f"Knowledge/{n}: the service knowledge-base isn't granted model {mo}")
    return errors


def check_memories(given):
    """A Memory's providers, and how much its driver keeps."""
    errors = []
    for (ns, n), m in given.by.get("Memory", {}).items():
        if ns not in given.orgs:
            errors.append(f"Memory/{n}: namespace {ns} is not an Org")
            continue
        for part in ("memory", "tools"):
            if not given.uses(part, ns):
                errors.append(f"Memory/{n}: the Platform uses no provider for {part}")
        d = given.driver_for("memory", ns)
        if d and m["spec"]["entries"] > d["most"]:
            errors.append(f"Memory/{n}: the memory driver keeps at most {d['most']} entries for a user")
    return errors


def check_policies(given):
    """That an AccessPolicy names what exists, and that the gateways can enforce it."""
    errors = []
    for ns, pol in given.policies.items():
        # What the gateways can't enforce is refused, not dropped: `Enforceable`.
        sp, limits_ = pol["spec"], given.orgs.get(ns, {}).get("spec", {}).get("limits", {})
        grants = list(sp.get("agents", {}).values()) + list(sp.get("services", {}).values())
        needed = {"rate-limits": "perUser" in limits_ or any("perUser" in g or "rate" in g for g in grants),
                  "budgets": "modelTokensPerDay" in limits_ or any("modelTokensPerDay" in g.get("budget", {}) for g in grants),
                  "cost-budgets": "costPerMonth" in limits_ or any("costPerMonth" in g.get("budget", {}) for g in grants),
                  "usage": "warnAt" in limits_ or any("warnAt" in g.get("budget", {}) for g in grants),
                  "approvals": bool(sp.get("approvals"))}
        for feature, wanted in needed.items():
            if wanted and given.lacks(feature, ns):
                errors.append(f"AccessPolicy/{ns}: not Enforceable: {drivers.FEATURES[feature][1]}, which the gateway's driver can't enforce")
        # A call to a Model without a price would count as free, and the budget would never be spent.
        effect_of = lambda op: given.about.get((ns, op), ("", ""))[1]      # noqa: E731
        models = {f"agents.{a}": rights_of(sp, a, effect_of)["models"] for a in sp.get("agents", {})}
        models.update({f"services.{s}": g.get("models", []) for s, g in sp.get("services", {}).items()})
        in_money = {who: ms for who, ms in models.items() if "costPerMonth" in sp[who.split(".")[0]][who.split(".", 1)[1]].get("budget", {})}
        if "costPerMonth" in limits_:
            in_money["the Org"] = sorted({m for ms in models.values() for m in ms})
        for who, ms in in_money.items():
            free = [m for m in ms if given.has("Model", m) and "price" not in given.by["Model"][(None, m)]["spec"]]
            if free:
                errors.append(f"AccessPolicy/{ns}: not Enforceable: {who} has a budget in money, and there's no price for {', '.join(free)}")
        if sp.get("approvals") and not given.uses("state", ns):
            errors.append(f"AccessPolicy/{ns}: not Enforceable: approvals, with no provider for state to record them")
        roles = set(given.orgs.get(ns, {}).get("spec", {}).get("roles", []))
        for op, rs in pol["spec"].get("roles", {}).items():
            if op not in given.ops.get(ns, set()):
                errors.append(f"AccessPolicy/{ns}: roles names {op}, which no Tool, Knowledge or Memory publishes")
            for r in rs:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: {op} names role {r}, which Org {ns} doesn't have")
        for name, held in sp.get("sets", {}).items():
            for op in held.get("tools", []):
                if given.about.get((ns, op), ("", ""))[1] == "irreversible":
                    errors.append(f"AccessPolicy/{ns}: sets.{name} withholds {op}: it's irreversible, so list it under each agent that needs it")
        for section in ("agents", "services", "sets"):
            for who, g in pol["spec"].get(section, {}).items():
                if section == "agents" and not given.has("Agent", who, ns):
                    errors.append(f"AccessPolicy/{ns}: agents.{who} is not an Agent")
                for op in g.get("tools", []):
                    if op not in given.ops.get(ns, set()):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted {op}, which nothing publishes")
                for mo in g.get("models", []):
                    if not given.has("Model", mo):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted model {mo}, which isn't a Model")
                for e in g.get("egress", []):
                    if not given.has("EgressProfile", e):
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} is granted egress {e}, which isn't an EgressProfile")
                for r in g.get("roles", []):
                    if r not in roles:
                        errors.append(f"AccessPolicy/{ns}: {section}.{who} names role {r}, which Org {ns} doesn't have")
        for op, a in pol["spec"].get("approvals", {}).items():
            if op not in given.ops.get(ns, set()):
                errors.append(f"AccessPolicy/{ns}: approvals names {op}, which nothing publishes")
            for r in a["by"]:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: approvals of {op} name role {r}, which Org {ns} doesn't have")
        for lo, a in pol["spec"].get("loops", {}).items():
            if not given.has("Loop", lo, ns):
                errors.append(f"AccessPolicy/{ns}: loops.{lo} is not a Loop")
            for r in a["startedBy"]:
                if r not in roles:
                    errors.append(f"AccessPolicy/{ns}: loops.{lo} names role {r}, which Org {ns} doesn't have")
    return errors


def check_agents(given):
    """An Agent's rights, fallback, recovery, schedule and Evals."""
    errors = []
    for (ns, n), a in given.by.get("Agent", {}).items():
        s = a["spec"]
        if ns not in given.orgs:
            errors.append(f"Agent/{n}: namespace {ns} is not an Org")
            continue
        for e in s.get("egress") or given.orgs[ns]["spec"].get("defaultEgress", []):
            if not given.has("EgressProfile", e):
                errors.append(f"Agent/{n}: egress {e} is not an EgressProfile")
        grant = rights_of(given.policies.get(ns, {}).get("spec", {}), n, lambda op: given.about.get((ns, op), ("", ""))[1])
        if "then" in grant.get("budget", {}) and grant["budget"]["then"] not in grant["models"]:
            errors.append(f"AccessPolicy/{ns}: agents.{n}: its budget's fallback model {grant['budget']['then']} isn't granted")
        missing = [t for t in s.get("needs", {}).get("tools", []) if t not in grant.get("tools", [])]
        missing += [m for m in s.get("needs", {}).get("models", []) if m not in grant.get("models", [])]
        default = given.orgs[ns]["spec"].get("defaultEgress", [])
        missing += [f"egress {e}" for e in s.get("egress", []) if e not in default + grant.get("egress", [])]
        if missing:
            errors.append(f"Agent/{n}: not Granted: {', '.join(missing)}")
        for e in s.get("egress") or default:
            for wrong in outside(given.by["EgressProfile"][(None, e)], ns) if given.has("EgressProfile", e) else []:
                errors.append(f"Agent/{n}: not Granted: egress {e}: {wrong}")
        # With a user, a role must allow the operation. Without one, the agent could call it only with its own token, where no role is checked.
        if s["archetype"] in ("service", "session"):
            allowed = given.policies.get(ns, {}).get("spec", {}).get("roles", {})
            for op in grant.get("tools", []):
                if given.about.get((ns, op), ("", ""))[0] == "agent" and not allowed.get(op):
                    errors.append(f"Agent/{n}: not Granted: {op} acts as the agent, and no role may use it, so no user can ask for it")
        if s.get("fallback") and given.lacks("fallback", ns):
            errors.append(f"Agent/{n}: the model gateway's driver can't fall back to another Model")
        for pair in s.get("fallback", {}).items():
            apis = [given.by["Model"][(None, m)]["spec"].get("api", "openai-chat") for m in pair if given.has("Model", m)]
            if len(set(apis)) > 1:
                errors.append(f"Agent/{n}: {pair[0]} can't fall back to {pair[1]}: they're called in different formats, {' and '.join(apis)}")
            elif any(x.endswith("-embeddings") for x in apis):
                errors.append(f"Agent/{n}: {pair[0]} is an embedding model, which has no fallback: two models' vectors can't be compared")
        if s["archetype"] == "session" and given.lacks("suspend", ns):
            errors.append(f"Agent/{n}: the sandboxes' driver can't suspend, which session agents need")
        # `Recoverable`: what a crash would lose is recorded, and nothing is repeated that mustn't be.
        if s["archetype"] != "service" and not given.uses("history", ns):
            errors.append(f"Agent/{n}: not Recoverable: the Platform uses no provider for history, to record its {s['archetype']}s")
        if s.get("task", {}).get("attempts", 1) > 1:
            writes = [t for t in s.get("needs", {}).get("tools", []) if given.about.get((ns, t), ("", "read"))[1] != "read"]
            reaches = s.get("egress") or default
            if writes:
                errors.append(f"Agent/{n}: not Recoverable: attempts could repeat {', '.join(writes)}, which only a read operation allows")
            if reaches:
                errors.append(f"Agent/{n}: not Recoverable: attempts could repeat what it does through egress {', '.join(reaches)}, which nothing here can see")
        if "schedule" in s:
            errors += given.unattended(f"Agent/{n}", ns, s.get("needs", {}).get("tools", []))
        for ev in s.get("evals", []):
            e = given.by.get("Eval", {}).get((ns, ev["name"]))
            if not e:
                errors.append(f"Agent/{n}: eval {ev['name']} is not an Eval of Org {ns}")
                continue
            judge = e["spec"].get("conversations", {}).get("models", {}).get("judge")
            if judge and judge in s.get("needs", {}).get("models", []):
                errors.append(f"Agent/{n}: eval {ev['name']} is judged by {judge}, which the agent itself uses")
            for u in e["spec"]["users"]:
                if "roles" in grant and u["role"] not in grant["roles"]:
                    errors.append(f"Agent/{n}: eval {ev['name']}: {u['name']}'s role {u['role']} may not use the agent")
    return errors


def check_evals(given):
    """An Eval's users, framework, traces and models."""
    errors = []
    for (ns, n), e in given.by.get("Eval", {}).items():
        if ns not in given.orgs:
            errors.append(f"Eval/{n}: namespace {ns} is not an Org")
            continue
        for u in e["spec"]["users"]:
            if u["role"] not in given.orgs[ns]["spec"]["roles"]:
                errors.append(f"Eval/{n}: user {u['name']} has role {u['role']}, which Org {ns} doesn't have")
        granted = given.policies.get(ns, {}).get("spec", {}).get("services", {}).get("eval-runner", {}).get("models", [])
        talk = e["spec"].get("conversations", {})
        errors += check_sources(f"Eval/{n}", ns, [talk["specification"]] if talk else [])
        framework = drivers.DRIVERS.get(talk.get("driver", "metis"), {"parts": []})
        if talk and "evals" not in framework["parts"]:
            errors.append(f"Eval/{n}: no eval driver named {talk['driver']}")
        if talk and not given.uses("traces", ns):
            errors.append(f"Eval/{n}: the Platform uses no provider for traces, which conversations are graded from")
        store = given.driver_for("traces", ns)
        if talk and store and framework.get("reads") and store["read_api"] not in framework["reads"]:
            errors.append(f"Eval/{n}: its driver, {talk['driver']}, can't read traces from {given.provider_for('traces', ns)}: it reads {', '.join(framework['reads'])}")
        for part, mo in talk.get("models", {}).items():
            if not given.has("Model", mo):
                errors.append(f"Eval/{n}: {part} model {mo} isn't a Model")
            elif given.by["Model"][(None, mo)]["spec"].get("api", "openai-chat") != framework.get("model_api", "openai-chat"):
                errors.append(f"Eval/{n}: {part} model {mo} isn't called as {framework['model_api']}, the only format its driver speaks")
            elif mo not in granted:
                errors.append(f"Eval/{n}: the service eval-runner isn't granted model {mo}")
    return errors


def check_loops(given):
    """A Loop's stages, targets, escalation, and who starts it."""
    errors = []
    for (ns, n), lo in given.by.get("Loop", {}).items():
        s, who = lo["spec"], f"Loop/{n}"
        if ns not in given.orgs:
            errors.append(f"{who}: namespace {ns} is not an Org")
            continue
        if not given.uses("state", ns):
            errors.append(f"{who}: the Platform uses no provider for state, to record its runs in")
        policy = given.policies.get(ns, {}).get("spec", {})
        for st in s["stages"]:
            a = given.by.get("Agent", {}).get((ns, st["agent"]))
            if not a or a["spec"]["archetype"] != "task" or "schedule" in a["spec"]:
                errors.append(f"{who}: stage {st['name']}: {st['agent']} is not a task Agent of Org {ns} without a schedule")
                continue
            errors += given.unattended(f"{who}: stage {st['name']}", ns, a["spec"].get("needs", {}).get("tools", []))
            for i, d in a["spec"].get("task", {}).get("input", {}).items():
                if s.get("input", {}).get(i, {}).get("type") != d.get("type"):
                    errors.append(f"{who}: stage {st['name']}: {st['agent']} takes input {i}, which the Loop doesn't give it")
        runner = policy.get("services", {}).get("loop-runner", {}).get("tools", [])
        for t in s.get("targets", []):
            if given.about.get((ns, t["operation"])) != ("agent", "read"):
                errors.append(f"{who}: target {t['name']}: {t['operation']} isn't a read operation that acts as the agent")
            elif t["operation"] not in runner:
                errors.append(f"{who}: target {t['name']}: the service loop-runner isn't granted {t['operation']}")
        for r in s["escalate"]["to"]:
            if r not in given.orgs[ns]["spec"]["roles"]:
                errors.append(f"{who}: escalates to role {r}, which Org {ns} doesn't have")
        if s["trigger"].get("person") and n not in policy.get("loops", {}):
            errors.append(f"{who}: people start it, and the AccessPolicy's loops don't say who may")
    return errors


CHECKS = (check_orgs, check_models, check_tools, check_knowledge, check_memories, check_policies, check_agents, check_evals, check_loops)


def check_references(docs):
    """Everything wrong between these resources, in words."""
    platform = next((d for d in reversed(docs) if d["kind"] == "Platform" and d["metadata"]["name"] == "default" and d["metadata"].get("namespace") is None), None)
    if not platform:
        return ["no Platform named default"]
    given = Given(docs, platform)
    return check_platform(platform) + [e for check in CHECKS for e in check(given)]
