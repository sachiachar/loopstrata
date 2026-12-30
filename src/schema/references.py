"""Do resources fit together? What the controller reports in conditions such as `Granted`: every name refers to something,
each agent has the rights it needs, and the drivers can do what's asked of them. Each thing wrong is a Finding.

Whether one resource is valid by itself is for checks.py: check that first, since these rely on it.
"""
import re
from urllib.parse import urlsplit

import drivers
import model
from checks import check_config
from findings import Finding, about


def audiences(name, p):
    """The audiences of the tokens that a provider accepts: one for each part as a gateway, and its own if it's a code sandbox that's reached directly."""
    d, start = drivers.DRIVERS.get(p["driver"]), p.get("audience", name)
    return [f"{start}-{part}" for part in ("models", "tools") if part in d["parts"]] + [start] * ("direct" in d["features"]) if d else []


def check_provider(say, conditions, what, p):
    """Whether there's a driver for a provider, and whether its settings are complete: a condition for each of the two."""
    d, (exists, right) = drivers.DRIVERS.get(p["driver"]), conditions
    if not d:
        return [say(exists, "DriverNotFound", f"{what}: no driver named {p['driver']}")]
    errors = []
    if d["url"] and "url" not in p:
        errors.append(say(right, "UrlMissing", f"{what}: driver {p['driver']} needs a url"))
    wrong = check_config(d["config"], p.get("config", {}), f"{what}: config")
    errors += [say(right, "ConfigInvalid", w) for w in wrong]
    if not wrong and "credential" not in p and drivers.keys_of(p):
        sets = " or ".join(" + ".join(s) for s in drivers.keys_of(p))
        errors.append(say(right, "CredentialMissing", f"{what}: needs a credential, a Secret with {sets}"))
    return errors


def check_platform(platform):
    """The Platform's `DriversFound` and `ConfigValid`."""
    errors, ps, say = [], platform["spec"], about(platform)
    for n, p in ps["providers"].items():
        errors += check_provider(say, ("DriversFound", "ConfigValid"), f"provider {n}", p)
    first = {}
    for n, p in sorted(ps["providers"].items()):
        for audience in audiences(n, p):
            if first.setdefault(audience, n) != n:
                errors.append(say("ConfigValid", "SameAudience", f"providers {first[audience]} and {n} both get the audience {audience}, so a token for one works at the other: give one another `audience`"))
    return errors + check_use(say, "DriversFound", ps["use"], ps["providers"])


def check_use(say, condition, use, providers):
    errors = []
    for part, n in use.items():
        d = drivers.DRIVERS.get(providers.get(n, {}).get("driver"))
        if n not in providers:
            errors.append(say(condition, "NotFound", f"use.{part}: {n} is not one of the Platform's providers"))
        elif d and part not in d["parts"]:
            errors.append(say(condition, "WrongPart", f"use.{part}: {n}'s driver, {providers[n]['driver']}, can't be used for {part}"))
    return errors


def seconds(d):
    """One that's absurdly long is infinite: int() refuses more than 4300 digits, and the schema doesn't."""
    return sum(float(n) * {"s": 1, "m": 60, "h": 3600}[u] for n, u in re.findall(r"([0-9]+)([smh])", d))


PUBLISHES = {"Knowledge": "knowledge-", "Memory": "memory-"}     # the kinds whose Tool the controller makes, and what its name starts with


def operations(docs):
    """Every operation, by its Org and name: whose identity it acts as, and its effect. A Knowledge and a Memory publish theirs.

    A Tool that has the name of theirs counts for nothing, wherever it stands: otherwise it could make `forget` a read, or any other effect.
    check_tools reports it.
    """
    docs, found = list(docs), {}
    made = {(d["metadata"].get("namespace"), PUBLISHES[d["kind"]] + d["metadata"]["name"]) for d in docs if d["kind"] in PUBLISHES}
    for d in docs:
        ns, n = d["metadata"].get("namespace"), d["metadata"]["name"]
        if d["kind"] == "Tool" and (ns, n) not in made:
            for op, o in d["spec"]["operations"].items():
                found[(ns, f"{n}.{op}")] = (d["spec"].get("actsAs", "user"), o["effect"])
        elif d["kind"] == "Knowledge":
            found[(ns, f"knowledge-{n}.search")] = ("agent", "read")
        elif d["kind"] == "Memory":
            found.update({(ns, f"memory-{n}.{op}"): ("user", effect) for op, effect in model.MEMORY_OPERATIONS.items()})
    return found


def rights_of(policy, agent, effect_of):
    """An agent's rights in full, from an AccessPolicy's spec: its own, and its sets' except what's irreversible."""
    g = policy.get("agents", {}).get(agent, {})
    full = {**g, **{k: list(g.get(k, [])) for k in ("tools", "models", "egress")}}
    for name in g.get("sets", []):
        for k, names in policy.get("sets", {}).get(name, {}).items():
            full[k] += [x for x in names if x not in full[k] and not (k == "tools" and effect_of(x) == "irreversible")]
    return full


def withheld(policy, effect_of):
    """What an AccessPolicy's sets name and don't grant: each set, and the operation that's irreversible."""
    return [(name, op) for name, held in policy.get("sets", {}).items() for op in held.get("tools", []) if effect_of(op) == "irreversible"]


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
        return "needs a full host name"                 # no IPv6, and no name of one label, such as `localhost`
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


def shown(url):
    """An address for a message: its scheme, host and port. The rest can hold a token. One that can't be read plainly, or with an @ in it, isn't repeated at all."""
    plain = "@" not in url and re.match(r"([A-Za-z]+://(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?)(?:[/?#]|\Z)", url)
    return plain[1] if plain else "url"


def outside(profile, ns):
    """The hosts of an `internal` EgressProfile that an Org's agents may not reach, and why: in the cluster, only its own Services."""
    if not profile["spec"].get("internal"):
        return []                                       # the schema keeps the others out of the cluster
    found = [(scheme, h) for r in profile["spec"]["rules"] for scheme in ("https", "http") for h in r.get(scheme, {}).get("hosts", [])]
    # A wildcard is checked as one name that it matches.
    return [f"{scheme}://{h} {wrong}" for scheme, h in found if (wrong := address_error(f"{scheme}://{h.replace('*', 'any')}", ns))]


def check_sources(say, condition, ns, sources):
    """The addresses of git repositories and buckets."""
    found = [(k, s[k].get("repo") or s[k].get("url")) for s in sources for k in ("git", "bucket") if k in s]
    return [say(condition, "HostNotAllowed", f"{k} {shown(url)} {wrong}") for k, url in found if (wrong := address_error(url, ns))]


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

    def traces(self, ns):
        """An Org's own trace store; empty if it has none."""
        return self.orgs.get(ns, {}).get("spec", {}).get("traces", {})

    def settings_for(self, part, ns):
        """What the Platform says of the provider that an Org uses for a part. For traces, the Org says it."""
        return self.traces(ns) if part == "traces" else self.platform["providers"].get(self.provider_for(part, ns), {})

    def driver_for(self, part, ns):
        """The description of the driver an Org uses for a part; None if it uses none, or one we don't know."""
        if part == "sandboxes" and not self.provider_for(part, ns):
            return drivers.DRIVERS["substrate"]
        d = drivers.DRIVERS.get(self.settings_for(part, ns).get("driver"))
        return d if d and part in d["parts"] else None   # check_use and check_orgs report one that doesn't fit

    def uses(self, part, ns):
        return part == "sandboxes" or part in self.used(ns)

    def lacks(self, feature, ns):
        """Whether a driver the Org uses can't do it. Where the Org uses none for the part, that's reported instead."""
        found = self.asked(feature, ns)
        return any(d and not can for d, (can, _) in found)

    def missing_setting(self, feature, ns):
        """The setting that a driver lacks for it, where that's all that's missing."""
        return next((setting for d, (_, setting) in self.asked(feature, ns) if d and setting), None)

    def asked(self, feature, ns):
        """The driver that an Org uses for each part of a feature, and what drivers.enforces says of it."""
        parts = [part.strip() for part in drivers.FEATURES[feature][0].split(",")]
        found = [(self.driver_for(p, ns), self.settings_for(p, ns).get("config")) for p in parts]
        return [(d, drivers.enforces(d, feature, config) if d else (False, None)) for d, config in found]

    def issuer(self, ns):
        """Who issues the tokens of an Org's users and agents: a provider, for all that use it or for this Org alone."""
        return self.provider_for("identity", ns), ns if (self.driver_for("identity", ns) or {}).get("issuer_per_org") else None

    def one_issuer_only(self, part, ns):
        """Whether an Org shares a gateway or a code sandbox that accepts only one issuer, and not its own. The Platform's accepts the Platform's, whoever else names it."""
        d, name = self.driver_for(part, ns), self.provider_for(part, ns)
        if not d or "org-issuers" in d["features"]:
            return False
        if name == self.platform["use"].get(part):
            return self.issuer(ns) != (self.platform["use"]["identity"], None)
        return any(self.provider_for(part, x) == name and self.issuer(x) != self.issuer(ns) for x in self.orgs)

    def unattended(self, say, ns, needed, who=""):
        """What a run nobody asked for can't do: act as a user, or do the irreversible without an approver."""
        errors, approvals = [], self.policies.get(ns, {}).get("spec", {}).get("approvals", {})
        for op in needed:
            acts_as, effect = self.about.get((ns, op), ("agent", "read"))
            if acts_as == "user":
                errors.append(say("Granted", "NeedsUser", f"{who}nobody asks in its runs, so it can't use {op}, which acts as the user"))
            elif effect == "irreversible" and op not in approvals:
                errors.append(say("Granted", "NoApprover", f"{who}{op} is irreversible, and the AccessPolicy's approvals don't say who approves it"))
        return errors


def same_store(a, b):
    """Whether two Orgs' trace stores are one: they have the same key, or the same address if one of them has none."""
    if "credential" in a and "credential" in b:
        return a["credential"]["name"] == b["credential"]["name"]
    return a.get("url", "").rstrip("/") == b.get("url", "").rstrip("/")


def check_traces(given, say, n):
    """An Org's own trace store. The Platform's status says nothing of it, so all that's wrong is under the Org's `TracesReady`."""
    store = given.traces(n)
    if not store:
        return []
    errors = check_provider(say, ("TracesReady", "TracesReady"), "traces", store)
    d = drivers.DRIVERS.get(store["driver"])
    if d and "traces" not in d["parts"]:
        errors.append(say("TracesReady", "WrongPart", f"traces: its driver, {store['driver']}, can't be used for traces"))
    # The others aren't named: who looks after one Org may not know of them.
    if given.lacks("org-projects", n) and any(x != n and given.traces(x) and same_store(store, given.traces(x)) for x in given.orgs):
        errors.append(say("TracesReady", "SharedProvider", "shares its trace store with another Org, and its driver can't keep their traces apart: give each Org a key of its own"))
    return errors


def check_orgs(given):
    """What an Org uses, its egress, and what sharing a provider with another needs."""
    errors = []
    for n, o in given.orgs.items():
        say = about(o)
        errors += check_use(say, "Ready", o["spec"].get("use", {}), given.platform["providers"])
        for e in o["spec"].get("defaultEgress", []):
            if not given.has("EgressProfile", e):
                errors.append(say("Ready", "NotFound", f"defaultEgress {e} is not an EgressProfile"))
        errors += check_traces(given, say, n)
        if "audit" in o["spec"]:
            if not given.uses("audit", n):
                errors.append(say("AuditReady", "NoProvider", "the Platform uses no provider for audit, to keep its record in"))
            elif given.provider_for("audit", n) == given.provider_for("history", n):
                errors.append(say("AuditReady", "SharedProvider", f"{given.provider_for('audit', n)} keeps the history too, and whoever reads that could read the audit record"))
        for part in ("models", "tools"):
            if given.one_issuer_only(part, n):
                errors.append(say("IdentityReady", "TokensNotAccepted", f"its tokens have an issuer of their own, and the shared {part} gateway accepts only one: give the Org its own in use.{part}"))
    return errors


def check_limits(given):
    """The Agents over an Org's `limits.agents`: the newest. Only the API server knows which those are, so files in git give one finding, about the Org."""
    errors = []
    for n, o in given.orgs.items():
        most, agents = o["spec"].get("limits", {}).get("agents"), [a for (ns, _), a in given.by.get("Agent", {}).items() if ns == n]
        if most is None or len(agents) <= most:
            continue
        most = int(most)                                # 3.0 is an integer too, and the API server gives it back as 3
        if not all(a["metadata"].get("creationTimestamp") for a in agents):
            errors.append(about(o)(None, "OverLimit", f"has {len(agents)} Agents, and its limits.agents is {most}: the newest won't be Granted"))
            continue
        # Those made in the same second are in the order of their names, so that every run refuses the same ones.
        for a in sorted(agents, key=lambda a: (str(a["metadata"]["creationTimestamp"]), a["metadata"]["name"]))[most:]:
            errors.append(about(a)("Granted", "OverLimit", f"Org {n} has more Agents than its limits.agents, {most}, and this is one of the newest"))
    return errors


def check_models(given):
    """A Model's provider, and whether each Org's gateway can sign in to it."""
    errors = []
    for (_, n), m in given.by.get("Model", {}).items():
        p, say = given.platform["providers"].get(m["spec"]["provider"]), about(m)
        if not p:
            errors.append(say("Available", "NotFound", f"provider {m['spec']['provider']} is not one of the Platform's providers"))
        elif "model-api" not in drivers.DRIVERS.get(p["driver"], {"parts": ["model-api"]})["parts"]:
            errors.append(say("Available", "WrongPart", f"provider {m['spec']['provider']} doesn't serve models"))
        else:
            auth, d = drivers.auth_of(p), drivers.DRIVERS.get(p["driver"], {})
            # Only a name that the driver knows is repeated: anything else there could be a secret.
            way = auth if auth in (d.get("auth"), *d.get("keys_by_auth", ())) else "an unknown way"
            gateways = [given.driver_for("models", o) for o in given.orgs]
            cannot = sum(bool(gw) and auth not in gw["signs"] for gw in gateways) if auth and auth != "none" else 0
            if cannot:                                  # how many, and not which: everyone sees a Model
                errors.append(say("Available", "CannotSignIn", f"the model gateway's driver of {cannot} Org{'s' if cannot > 1 else ''} can't sign in to {m['spec']['provider']} ({way})"))
    return errors


def check_tools(given):
    """A Tool's backend, and what its drivers can do."""
    errors = []
    for (ns, n), t in given.by.get("Tool", {}).items():
        say = about(t)
        if ns not in given.orgs:
            errors.append(say("OperationsFound", "NotAnOrg", f"namespace {ns} is not an Org"))
            continue
        backend = t["spec"]["backend"]
        for kind, start in PUBLISHES.items():
            owner = n.removeprefix(start)
            # The controller's own Tool names its Knowledge or Memory as the backend.
            if n.startswith(start) and given.has(kind, owner, ns) and backend.get(kind.lower(), {}).get("name") != owner:
                errors.append(say("Published", "NameTaken", f"has the name of the Tool that {kind} {owner} publishes: use another name"))
        direct = backend.get("codeSandbox", {}).get("route") == "direct"
        if not direct and not given.uses("tools", ns):
            errors.append(say("Published", "NoProvider", "the Platform uses no provider for tools"))
        for k in ("openapi", "mcp"):
            if k in backend and (wrong := address_error(backend[k]["url"], ns)):
                errors.append(say("OperationsFound", "HostNotAllowed", f"{k} {shown(backend[k]['url'])} {wrong}"))
        if "openapi" in backend and given.lacks("openapi", ns):
            errors.append(say("Published", "NotSupported", "the tool gateway's driver can't serve an openapi backend"))
        if "codeSandbox" in backend:
            c, d = backend["codeSandbox"], given.driver_for("code", ns)
            if not given.uses("code", ns):
                errors.append(say("Published", "NoProvider", "the Platform uses no provider for code"))
            elif d:
                if c["language"] not in d["languages"]:
                    errors.append(say("Published", "NotSupported", f"the code driver doesn't run {c['language']}"))
                if seconds(c["timeout"]) > seconds(d["longest"]):
                    errors.append(say("Published", "NotSupported", f"the code driver stops a run at {d['longest']}"))
                if c["keep"] == "session" and given.lacks("code-sessions", ns):
                    errors.append(say("Published", "NotSupported", "the code driver can't keep data for a session"))
                if direct and given.lacks("direct", ns):
                    errors.append(say("Published", "NotSupported", "the code driver can't check who may use it, so it can't be reached directly: route must be gateway"))
                elif direct and given.one_issuer_only("code", ns):
                    errors.append(say("Published", "TokensNotAccepted", f"the tokens of Org {ns} have an issuer of their own, and the shared code sandbox accepts only one: give the Org its own in use.code"))
    return errors


def check_knowledge(given):
    """A Knowledge's providers, settings and embedding model."""
    errors = []
    for (ns, n), kd in given.by.get("Knowledge", {}).items():
        say = about(kd)
        if ns not in given.orgs:
            errors.append(say("DatasetReady", "NotAnOrg", f"namespace {ns} is not an Org"))
            continue
        for part, condition in (("knowledge", "DatasetReady"), ("tools", "ToolPublished")):
            if not given.uses(part, ns):
                errors.append(say(condition, "NoProvider", f"the Platform uses no provider for {part}"))
        d = given.driver_for("knowledge", ns)
        if d:
            errors += [say("DatasetReady", "ConfigInvalid", w) for w in check_config(d["resource_config"], kd["spec"].get("config", {}), "config")]
        errors += check_sources(say, "Ingested", ns, kd["spec"]["sources"])
        mo = kd["spec"].get("embeddingModel")
        service = given.by.get("AccessPolicy", {}).get((ns, "default"), {}).get("spec", {}).get("services", {}).get("knowledge-base", {})
        if mo and not (given.has("Model", mo) and given.by["Model"][(None, mo)]["spec"].get("api", "").endswith("-embeddings")):
            errors.append(say("DatasetReady", "WrongModel", f"embeddingModel {mo} is not an embedding Model"))
        elif mo and mo not in service.get("models", []):
            errors.append(say("DatasetReady", "NotGranted", f"the service knowledge-base isn't granted model {mo}"))
    return errors


def check_memories(given):
    """A Memory's providers, and how much its driver keeps."""
    errors = []
    for (ns, n), m in given.by.get("Memory", {}).items():
        say = about(m)
        if ns not in given.orgs:
            errors.append(say("StoreReady", "NotAnOrg", f"namespace {ns} is not an Org"))
            continue
        for part, condition in (("memory", "StoreReady"), ("tools", "ToolPublished")):
            if not given.uses(part, ns):
                errors.append(say(condition, "NoProvider", f"the Platform uses no provider for {part}"))
        d = given.driver_for("memory", ns)
        if d and m["spec"]["entries"] > d["most"]:
            errors.append(say("StoreReady", "NotSupported", f"the memory driver keeps at most {d['most']} entries for a user"))
    return errors


def check_policies(given):
    """That an AccessPolicy names what exists, and that the gateways can enforce it."""
    errors = []
    for ns, pol in given.policies.items():
        # What the gateways can't enforce is refused, not dropped: `Enforceable`.
        say, sp, limits_ = about(pol), pol["spec"], given.orgs.get(ns, {}).get("spec", {}).get("limits", {})
        grants = list(sp.get("agents", {}).values()) + list(sp.get("services", {}).values())
        needed = {"rate-limits": "perUser" in limits_ or any("perUser" in g or "rate" in g for g in grants),
                  "budgets": "modelTokensPerDay" in limits_ or any("modelTokensPerDay" in g.get("budget", {}) for g in grants),
                  "budget-switch": any("then" in g.get("budget", {}) for g in grants),
                  "cost-budgets": "costPerMonth" in limits_ or any("costPerMonth" in g.get("budget", {}) for g in grants),
                  "usage": "warnAt" in limits_ or any("warnAt" in g.get("budget", {}) for g in grants),
                  "approvals": bool(sp.get("approvals"))}
        for feature, wanted in needed.items():
            if wanted and given.lacks(feature, ns):
                setting = given.missing_setting(feature, ns)
                without = f" without its setting `{setting}`" if setting else ""
                errors.append(say("Enforceable", "NotSupported", f"{drivers.FEATURES[feature][1]}, which the gateway's driver can't enforce{without}"))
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
                errors.append(say("Enforceable", "NoPrice", f"{who} has a budget in money, and there's no price for {', '.join(free)}"))
        if sp.get("approvals") and not given.uses("state", ns):
            errors.append(say("Enforceable", "NoProvider", "approvals, with no provider for state to record them"))
        roles = set(given.orgs.get(ns, {}).get("spec", {}).get("roles", []))
        for op, rs in pol["spec"].get("roles", {}).items():
            if op not in given.ops.get(ns, set()):
                errors.append(say(None, "NotFound", f"roles names {op}, which no Tool, Knowledge or Memory publishes"))
            for r in rs:
                if r not in roles:
                    errors.append(say(None, "NotFound", f"{op} names role {r}, which Org {ns} doesn't have"))
        for name, op in withheld(sp, effect_of):
            errors.append(say(None, "Withheld", f"sets.{name} withholds {op}: it's irreversible, so list it under each agent that needs it"))
        for section in ("agents", "services", "sets"):
            for who, g in pol["spec"].get(section, {}).items():
                if section == "agents" and not given.has("Agent", who, ns):
                    errors.append(say(None, "NotFound", f"agents.{who} is not an Agent"))
                for op in g.get("tools", []):
                    if op not in given.ops.get(ns, set()):
                        errors.append(say(None, "NotFound", f"{section}.{who} is granted {op}, which nothing publishes"))
                for mo in g.get("models", []):
                    if not given.has("Model", mo):
                        errors.append(say(None, "NotFound", f"{section}.{who} is granted model {mo}, which isn't a Model"))
                for e in g.get("egress", []):
                    if not given.has("EgressProfile", e):
                        errors.append(say(None, "NotFound", f"{section}.{who} is granted egress {e}, which isn't an EgressProfile"))
                for r in g.get("roles", []):
                    if r not in roles:
                        errors.append(say(None, "NotFound", f"{section}.{who} names role {r}, which Org {ns} doesn't have"))
        for op, a in pol["spec"].get("approvals", {}).items():
            if op not in given.ops.get(ns, set()):
                errors.append(say(None, "NotFound", f"approvals names {op}, which nothing publishes"))
            for r in a["by"]:
                if r not in roles:
                    errors.append(say(None, "NotFound", f"approvals of {op} name role {r}, which Org {ns} doesn't have"))
        for lo, a in pol["spec"].get("loops", {}).items():
            if not given.has("Loop", lo, ns):
                errors.append(say(None, "NotFound", f"loops.{lo} is not a Loop"))
            for r in a["startedBy"]:
                if r not in roles:
                    errors.append(say(None, "NotFound", f"loops.{lo} names role {r}, which Org {ns} doesn't have"))
    return errors


def check_agents(given):
    """An Agent's rights, fallback, recovery, schedule and Evals."""
    errors = []
    for (ns, n), a in given.by.get("Agent", {}).items():
        s, say = a["spec"], about(a)
        if ns not in given.orgs:
            errors.append(say("IdentityReady", "NotAnOrg", f"namespace {ns} is not an Org"))
            continue
        for e in s.get("egress") or given.orgs[ns]["spec"].get("defaultEgress", []):
            if not given.has("EgressProfile", e):
                errors.append(say("RevisionReady", "NotFound", f"egress {e} is not an EgressProfile"))
        grant = rights_of(given.policies.get(ns, {}).get("spec", {}), n, lambda op: given.about.get((ns, op), ("", ""))[1])
        if "then" in grant.get("budget", {}) and grant["budget"]["then"] not in grant["models"]:
            errors.append(about(given.policies[ns])(None, "NotGranted", f"agents.{n}: its budget's fallback model {grant['budget']['then']} isn't granted"))
        missing = [t for t in s.get("needs", {}).get("tools", []) if t not in grant.get("tools", [])]
        missing += [m for m in s.get("needs", {}).get("models", []) if m not in grant.get("models", [])]
        default = given.orgs[ns]["spec"].get("defaultEgress", [])
        missing += [f"egress {e}" for e in s.get("egress", []) if e not in default + grant.get("egress", [])]
        if missing:
            errors.append(say("Granted", "NotGranted", ", ".join(missing)))
        for e in s.get("egress") or default:
            for wrong in outside(given.by["EgressProfile"][(None, e)], ns) if given.has("EgressProfile", e) else []:
                errors.append(say("Granted", "HostNotAllowed", f"egress {e}: {wrong}"))
        # With a user, a role must allow the operation. Without one, the agent could call it only with its own token, where no role is checked.
        if s["archetype"] in ("service", "session"):
            allowed = given.policies.get(ns, {}).get("spec", {}).get("roles", {})
            for op in grant.get("tools", []):
                if given.about.get((ns, op), ("", ""))[0] == "agent" and not allowed.get(op):
                    errors.append(say("Granted", "NoRole", f"{op} acts as the agent, and no role may use it, so no user can ask for it"))
        if s.get("fallback") and given.lacks("fallback", ns):
            errors.append(say("GatewaysReady", "NotSupported", "the model gateway's driver can't fall back to another Model"))
        for pair in s.get("fallback", {}).items():
            apis = [given.by["Model"][(None, m)]["spec"].get("api", "openai-chat") for m in pair if given.has("Model", m)]
            if len(set(apis)) > 1:
                errors.append(say("GatewaysReady", "WrongModel", f"{pair[0]} can't fall back to {pair[1]}: they're called in different formats, {' and '.join(apis)}"))
            elif any(x.endswith("-embeddings") for x in apis):
                errors.append(say("GatewaysReady", "WrongModel", f"{pair[0]} is an embedding model, which has no fallback: two models' vectors can't be compared"))
        if s["archetype"] == "session" and given.lacks("suspend", ns):
            errors.append(say("RevisionReady", "NotSupported", "the sandboxes' driver can't suspend, which session agents need"))
        # `Recoverable`: what a crash would lose is recorded, and nothing is repeated that mustn't be.
        if s["archetype"] != "service" and not given.uses("history", ns):
            errors.append(say("Recoverable", "NoProvider", f"the Platform uses no provider for history, to record its {s['archetype']}s"))
        if s.get("task", {}).get("attempts", 1) > 1:
            writes = [t for t in s.get("needs", {}).get("tools", []) if given.about.get((ns, t), ("", "read"))[1] != "read"]
            reaches = s.get("egress") or default
            if writes:
                errors.append(say("Recoverable", "NotRepeatable", f"attempts could repeat {', '.join(writes)}, which only a read operation allows"))
            if reaches:
                errors.append(say("Recoverable", "NotRepeatable", f"attempts could repeat what it does through egress {', '.join(reaches)}, which nothing here can see"))
        if "schedule" in s:
            errors += given.unattended(say, ns, s.get("needs", {}).get("tools", []))
        for ev in s.get("evals", []):
            # One that only reports holds nothing back: its result is `Errored`.
            e, gate = given.by.get("Eval", {}).get((ns, ev["name"])), "GatePassed" if ev.get("blocks") else None
            if not e:
                errors.append(say(gate, "NotFound", f"eval {ev['name']} is not an Eval of Org {ns}"))
                continue
            judge = e["spec"].get("conversations", {}).get("models", {}).get("judge")
            if judge and judge in s.get("needs", {}).get("models", []):
                errors.append(say(gate, "SameModel", f"eval {ev['name']} is judged by {judge}, which the agent itself uses"))
            for u in e["spec"]["users"]:
                if "roles" in grant and u["role"] not in grant["roles"]:
                    errors.append(say(gate, "UserNotAllowed", f"eval {ev['name']}: {u['name']}'s role {u['role']} may not use the agent"))
    return errors


def check_evals(given):
    """An Eval's users, framework, traces and models."""
    errors = []
    for (ns, n), e in given.by.get("Eval", {}).items():
        say = about(e)
        if ns not in given.orgs:
            errors.append(say("SourceReady", "NotAnOrg", f"namespace {ns} is not an Org"))
            continue
        for u in e["spec"]["users"]:
            if u["role"] not in given.orgs[ns]["spec"]["roles"]:
                errors.append(say("Granted", "NotFound", f"user {u['name']} has role {u['role']}, which Org {ns} doesn't have"))
        granted = given.policies.get(ns, {}).get("spec", {}).get("services", {}).get("eval-runner", {}).get("models", [])
        talk = e["spec"].get("conversations", {})
        errors += check_sources(say, "SourceReady", ns, [talk["specification"]] if talk else [])
        framework = drivers.DRIVERS.get(talk.get("driver", "metis"), {"parts": []})
        speaks = framework.get("model_api")             # None if there's no such driver, which is reported
        if talk and "evals" not in framework["parts"]:
            errors.append(say("Ready", "DriverNotFound", f"no eval driver named {talk['driver']}"))
        if talk and not given.traces(ns):
            errors.append(say("Ready", "NoProvider", "the Org has no `traces`, which conversations are graded from"))
        store = given.driver_for("traces", ns)
        if talk and store and framework.get("reads") and store["read_api"] not in framework["reads"]:
            errors.append(say("Ready", "NotSupported", f"its driver, {talk['driver']}, can't read traces from {given.traces(ns)['driver']}: it reads {', '.join(framework['reads'])}"))
        for part, mo in talk.get("models", {}).items():
            if not given.has("Model", mo):
                errors.append(say("Granted", "NotFound", f"{part} model {mo} isn't a Model"))
            elif speaks and given.by["Model"][(None, mo)]["spec"].get("api", "openai-chat") != speaks:
                errors.append(say("Granted", "WrongModel", f"{part} model {mo} isn't called as {speaks}, the only format its driver speaks"))
            elif mo not in granted:
                errors.append(say("Granted", "NotGranted", f"the service eval-runner isn't granted model {mo}"))
    return errors


def check_loops(given):
    """A Loop's stages, targets, escalation, and who starts it."""
    errors = []
    for (ns, n), lo in given.by.get("Loop", {}).items():
        s, say = lo["spec"], about(lo)
        if ns not in given.orgs:
            errors.append(say("StateReady", "NotAnOrg", f"namespace {ns} is not an Org"))
            continue
        if not given.uses("state", ns):
            errors.append(say("StateReady", "NoProvider", "the Platform uses no provider for state, to record its runs in"))
        policy = given.policies.get(ns, {}).get("spec", {})
        for st in s["stages"]:
            a = given.by.get("Agent", {}).get((ns, st["agent"]))
            if not a or a["spec"]["archetype"] != "task" or "schedule" in a["spec"]:
                errors.append(say("AgentsReady", "WrongAgent", f"stage {st['name']}: {st['agent']} is not a task Agent of Org {ns} without a schedule"))
                continue
            errors += given.unattended(say, ns, a["spec"].get("needs", {}).get("tools", []), f"stage {st['name']}: ")
            for i, d in a["spec"].get("task", {}).get("input", {}).items():
                if s.get("input", {}).get(i, {}).get("type") != d.get("type"):
                    errors.append(say("AgentsReady", "InputMissing", f"stage {st['name']}: {st['agent']} takes input {i}, which the Loop doesn't give it"))
        runner = policy.get("services", {}).get("loop-runner", {}).get("tools", [])
        for t in s.get("targets", []):
            if given.about.get((ns, t["operation"])) != ("agent", "read"):
                errors.append(say("Granted", "WrongOperation", f"target {t['name']}: {t['operation']} isn't a read operation that acts as the agent"))
            elif t["operation"] not in runner:
                errors.append(say("Granted", "NotGranted", f"target {t['name']}: the service loop-runner isn't granted {t['operation']}"))
        for r in s["escalate"]["to"]:
            if r not in given.orgs[ns]["spec"]["roles"]:
                errors.append(say("Granted", "NotFound", f"escalates to role {r}, which Org {ns} doesn't have"))
        if s["trigger"].get("person") and n not in policy.get("loops", {}):
            errors.append(say("Granted", "NoStarter", "people start it, and the AccessPolicy's loops don't say who may"))
    return errors


CHECKS = (check_orgs, check_limits, check_models, check_tools, check_knowledge, check_memories, check_policies, check_agents, check_evals, check_loops)


def check_references(docs):
    """Everything wrong between these resources: a list of Findings."""
    platform = next((d for d in reversed(docs) if d["kind"] == "Platform" and d["metadata"]["name"] == "default" and d["metadata"].get("namespace") is None), None)
    if not platform:
        return [Finding("Platform", None, "default", None, "NoPlatform", "no Platform named default")]
    given = Given(docs, platform)
    return check_platform(platform) + [e for check in CHECKS for e in check(given)]
