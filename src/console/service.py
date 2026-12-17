"""What the console knows and does, for one signed-in person at a time. The HTTP API is a thin layer over it."""
import copy
import threading
import time

import yaml

import checks
import drivers
import model
import references
import setup
from langfuse import Unreadable
from repo import Conflict, Tree, key
from traces import seconds, seen

# Who owns each kind: the "Written by" column of API.md. A change is merged by someone with that role.
# An Org admin owns none: they look after their Org's users, at the identity provider.
OWNERS = {"Platform": "platform-admin", "Org": "platform-admin", "Model": "platform-admin", "EgressProfile": "security-owner", "AccessPolicy": "security-owner",
          "Tool": "api-owner", "Knowledge": "api-owner", "Memory": "api-owner", "Agent": "agent-team", "Eval": "agent-team", "Loop": "process-owner"}
ROLE_NAMES = {"platform-admin": "Platform admin", "org-admin": "Org admin", "security-owner": "security owner", "api-owner": "API and content owners", "agent-team": "agent's team",
              "process-owner": "process owner"}
STEPS = [("IdentityReady", "Identity"), ("Granted", "Rights"), ("GatewaysReady", "Gateways"), ("RevisionReady", "Revision"), ("GatePassed", "Evals"), ("Ready", "Live")]
MAX_TEXT = 256 * 1024
STOPPERS = ("agent-team", "security-owner", "platform-admin")      # with a real platform: RBAC on `holds`
READERS = ("agent-team", "security-owner")                         # of what people and tools said in a trace; the steps are for everyone in the Org
REVISION_FIELDS = ("image", "settings", "resources", "port")       # what checks.revision_hash is made of


class Refused(Exception):
    """Something the person asked for can't be done. Says why."""

    def __init__(self, message, status=400, errors=()):
        super().__init__(message)
        self.status, self.errors = status, list(errors)


def said(names, word="and"):
    names = list(names)
    return names[0] if len(names) == 1 else f"{', '.join(names[:-1])} {word} {names[-1]}"


def publisher(objects, ns, tool):
    """The Knowledge or Memory that publishes a Tool of that name, which counts first, as in the checks. Or the Tool."""
    return next((objects[(k, ns, tool.removeprefix(p))] for k, p in references.PUBLISHES.items() if (k, ns, tool.removeprefix(p)) in objects and tool.startswith(p)), None) or objects[("Tool", ns, tool)]


def goes_direct(objects, ns, tool):
    """Whether calls to it go past the tool gateway, straight to the code sandbox."""
    o = objects.get(("Tool", ns, tool))
    return bool(o) and o["doc"]["spec"]["backend"].get("codeSandbox", {}).get("route") == "direct"


def defaults(doc):
    doc = copy.deepcopy(doc)
    checks.apply_defaults(checks.KINDS[doc["kind"]]["spec"], doc.get("spec", {}))
    return doc


class Person:
    def __init__(self, data):
        self.id, self.name, self.email, self.roles = data["id"], data["name"], data["email"], data["roles"]
        self.title, self.does = data.get("title", ""), data.get("does", "")

    def has(self, role, org=None):
        """An Org's role holds in that Org; cluster-wide kinds need one held for every Org."""
        return any(r["role"] == role and ("*" in r["orgs"] or org in r["orgs"]) for r in self.roles)

    def sees(self, org):
        return org is None or any("*" in r["orgs"] or org in r["orgs"] for r in self.roles)

    def git(self):
        return {"name": self.name, "email": self.email}


class Console:
    def __init__(self, repo, cluster, people, images=()):
        self.images, self.lock, self._touched = list(images), threading.RLock(), {}
        self.use(repo, cluster, people)

    stores = {}                # an Org's real trace store, if it has one: serve.py --langfuse

    def use(self, repo, cluster, people):
        self.repo, self.cluster, self.people = repo, cluster, {p["id"]: Person(p) for p in people}
        self._touched.clear()
        self._seen = (None, {})

    @staticmethod
    def role_name(role):
        return ROLE_NAMES[role]

    def who_has(self, role, org):
        return [{"id": p.id, "name": p.name} for p in self.people.values() if p.has(role, org if role != "platform-admin" else "*")]

    # --- reading ---

    def objects(self, me, kind=None):
        return {k: o for k, o in self.cluster.objects.items() if (kind is None or k[0] == kind) and me.sees(self.org_of(k))}

    @staticmethod
    def org_of(k):
        return k[2] if k[0] == "Org" else k[1]

    def get(self, me, kind, ns, name):
        o = self.objects(me).get((kind, ns, name))
        if not o:
            raise Refused(f"There's no {kind} named {name}{f' in {ns}' if ns else ''}.", 404)
        return o

    def orgs(self, me):
        return [{"name": k[2], "displayName": o["doc"]["spec"].get("displayName", k[2]), "roles": o["doc"]["spec"]["roles"]} for k, o in self.objects(me, "Org").items()]

    def down(self):
        ps = self.cluster.platform()["status"].get("providers", {})
        return {n: p["message"] for n, p in ps.items() if not p["ready"]}

    def providers_of(self, ns, spec):
        """The providers an agent depends on: what for, and the Model if it's a model's."""
        out = [(self.cluster.provider(ns, "identity"), "sign-in", None), (self.cluster.provider(ns, "models"), "every model call", None)]
        called = spec.get("needs", {}).get("tools", [])
        beside = [t for t in called if goes_direct(self.cluster.objects, ns, t.split(".")[0])]
        if len(called) > len(beside):
            out.append((self.cluster.provider(ns, "tools"), "every tool call" + (f", except {said(beside)}" if beside else ""), None))
        if any(t.startswith("knowledge-") for t in spec.get("needs", {}).get("tools", [])):
            out.append((self.cluster.provider(ns, "knowledge"), "knowledge searches", None))
        if any(t.startswith("memory-") for t in spec.get("needs", {}).get("tools", [])):
            out.append((self.cluster.provider(ns, "memory"), "what it remembers about people", None))
        sandboxed = [t for t in spec.get("needs", {}).get("tools", []) if "codeSandbox" in self.cluster.objects.get(("Tool", ns, t.split(".")[0]), {"doc": {"spec": {"backend": {}}}})["doc"]["spec"]["backend"]]
        out += [(self.cluster.provider(ns, "code"), t, None) for t in sandboxed]
        for m in spec.get("needs", {}).get("models", []):
            o = self.cluster.objects.get(("Model", None, m))
            if o:
                out.append((o["doc"]["spec"]["provider"], m, m))
        return out

    def repaired_in(self, ns, spec, condition):
        """The resource that repairs what a check refused, if it isn't the agent itself: the owner of that resource can act, and the agent's team can't."""
        if condition["reason"] == "OverLimit":
            return {"kind": "Org", "org": None, "name": ns}
        if condition["reason"] == "NoRole":
            return {"kind": "AccessPolicy", "org": ns, "name": "default"}
        if condition["reason"] == "HostNotAllowed":
            o = self.cluster.objects
            used = spec.get("egress") or o[("Org", None, ns)]["doc"]["spec"].get("defaultEgress", [])
            return next({"kind": "EgressProfile", "org": None, "name": e} for e in used if ("EgressProfile", None, e) in o and references.outside(o[("EgressProfile", None, e)]["doc"], ns))
        return None

    def explain(self, ns, name):
        """An agent's state in words: what's happening, who can do something about it, and what."""
        o = self.cluster.objects[("Agent", ns, name)]
        spec, st = o["doc"]["spec"], o["status"]
        conds = {c["type"]: c for c in st["conditions"]}
        cur, cand = st["revisions"].get("current"), st["revisions"].get("candidate")
        bad = [(p, what, m) for p, what, m in self.providers_of(ns, spec) if p in self.down()]
        fallback, failed_models = spec.get("fallback", {}), [b[2] for b in bad]
        saved = [m for m in failed_models if m and fallback.get(m, m) not in failed_models]
        lost = sorted({what for _, what, m in bad if m not in saved})
        down = sorted({p for p, _, _ in bad})
        verb = "isn't" if len(down) == 1 else "aren't"
        outage = f"{said(down)} {verb} answering" if down else ""
        serving = "Nothing is serving yet." if not cur else f"v{cur['number']} is still serving, but {outage}." if lost else f"v{cur['number']} is still serving, so users aren't affected."

        def is_(state, title, detail="", who=None, action=None):
            return {"state": state, "title": title, "detail": detail, "who": who and ROLE_NAMES.get(who, who), "action": action}
        if st.get("heldBy"):
            h = self.cluster.objects[("Hold", ns, st["heldBy"][0])]["doc"]
            return is_("stopped", f"Stopped by {h['spec']['by']}", h["spec"]["reason"], "person who stopped it, or the security owner", {"text": "Let it run again", "resume": True})
        if st.get("missingGrants"):
            asked = [c["id"] for c in self.repo.changes() if self.grants_in(c["id"], ns, name, st["missingGrants"])]
            detail = f"Not granted: {said(st['missingGrants'])}. " + ("" if not cur else "Those calls are refused." if not cand else serving)
            return is_("waiting" if not cur else "failing", "Waiting for rights", detail, "security-owner",
                       {"text": "See the request", "change": asked[0]} if asked else {"text": "Request these rights", "request": True})
        # An Eval that failed isn't a finding: it's below.
        wrong = next((c for c in st["conditions"][:-1] if c["status"] == "False" and (c["type"], c["reason"]) != ("GatePassed", "Failed")), None)
        if wrong:
            at = self.repaired_in(ns, spec, wrong)
            if at:
                return is_("failing", "The platform doesn't allow it", wrong["message"], OWNERS[at["kind"]], {"text": f"Open the {at['kind']}", "resource": at})
            return is_("failing", "Its settings don't fit the platform", wrong["message"], "agent-team", {"text": "Edit the agent", "edit": True})
        if cand and cand["gate"] in ("Failed", "Errored"):
            return is_("failing", f"v{cand['number']} didn't pass its Evals", serving, "agent-team", {"text": "See what failed", "tab": "evals"})
        if cand:
            step = next((label for t, label in STEPS if conds[t]["status"] != "True"), "Live")
            msg = next((conds[t]["message"] for t, _ in STEPS if conds[t]["status"] != "True"), "")
            return is_("releasing", f"Releasing v{cand['number']}: {step.lower()}", msg + (f" v{cur['number']} is serving meanwhile." if cur else ""))
        if bad:
            detail = (f"Affects {said(lost)}. " if lost else "") + " ".join(f"{m} falls back to {fallback[m]}." for m in saved)
            return is_("failing" if lost else "degraded", outage, detail, "platform-admin", {"text": "See the platform", "page": "platform"})
        if conds["GatewaysReady"]["status"] != "True":
            return is_("releasing", "New rights on their way", conds["GatewaysReady"]["message"])
        return is_("live", "Live" if spec["archetype"] != "task" else "Ready to run")

    def summary(self, k):
        o = self.cluster.objects[k]
        spec, st = o["doc"]["spec"], o["status"]
        cur = st["revisions"].get("current")
        return {"org": k[1], "name": k[2], "archetype": spec["archetype"], "description": spec.get("card", {}).get("description") or spec.get("schedule", {}).get("goal", ""),
                "schedule": spec.get("schedule", {}).get("cron"), "revision": cur and cur["number"], "since": cur and cur["since"], "models": spec.get("needs", {}).get("models", []),
                "tools": spec.get("needs", {}).get("tools", []), "explain": self.explain(k[1], k[2])}

    def agents(self, me, org=None):
        return [self.summary(k) for k in sorted(self.objects(me, "Agent")) if org in (None, k[1])]

    def agent(self, me, ns, name):
        o = self.get(me, "Agent", ns, name)
        k, st, spec = ("Agent", ns, name), o["status"], o["doc"]["spec"]
        conds = {c["type"]: c for c in st["conditions"]}
        cand = st["revisions"].get("candidate")
        if conds["Granted"]["status"] == "True":
            conds["Granted"] = conds["Recoverable"]        # one step for both: what the checks say before anything is deployed
        steps = [{"label": label, "status": conds[t]["status"], "message": conds[t]["message"], "since": conds[t]["lastTransitionTime"]} for t, label in STEPS]
        commits = self.repo.history(k)
        numbers = {r["hash"]: r["number"] for r in [st["revisions"].get("current"), cand, *st["revisions"].get("history", [])] if r}
        for c in commits:
            doc = c.pop("doc")
            c["revision"] = numbers.get(checks.revision_hash(doc["spec"])) if doc else None
        rights = self.cluster.rights(ns, name)
        about = references.operations(self.cluster.docs())
        policy = self.cluster.objects.get(("AccessPolicy", ns, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
        grant = policy.get("agents", {}).get(name, {})
        rows = []
        for field in ("tools", "models", "egress"):
            for x in rights[field]:
                rows.append({"name": x, "what": field, "effect": about.get((ns, x), (None, None))[1], "needed": x in spec.get("needs", {}).get(field, []) + spec.get("egress", []),
                             "from": "its own" if x in grant.get(field, []) else said([f"set {s}" for s in grant.get("sets", []) if x in policy["sets"].get(s, {}).get(field, [])])})
        loops = [n for (_, lns, n), lo in self.objects(me, "Loop").items() if lns == ns and name in [s["agent"] for s in lo["doc"]["spec"]["stages"]]]
        return {**self.summary(k), "spec": spec, "status": st, "steps": steps, "commits": commits, "rights": rows, "loops": loops,
                "usedBy": grant.get("roles"), "granted": name in policy.get("agents", {}), "orgRoles": self.org_roles(ns), "limits": {f: grant[f] for f in ("perUser", "budget") if f in grant}, "currency": self.currency(),
                "may": {"edit": me.has("agent-team", ns), "stop": self.may_stop(me, ns) and not st.get("heldBy"), "resume": bool(st.get("heldBy")) and self.may_resume(me, ns, st["heldBy"][0])},
                "open": [c["id"] for c in self.repo.changes() if k in self.touched(c["id"])], "image": self.image(spec["image"]), "servingImage": self.image(st["revisions"]["current"]["image"]) if st["revisions"].get("current") else None}

    def image(self, image):
        return next((f"{i['repository']}:{i['tag']}" for i in self.images if image == f"{i['repository']}@{i['digest']}"), image.split("@")[0] + " " + image.split("@sha256:")[1][:12])

    def currency(self):
        return self.cluster.platform()["doc"]["spec"].get("currency", "USD")

    def org_roles(self, ns):
        return self.cluster.objects.get(("Org", None, ns), {"doc": {"spec": {"roles": []}}})["doc"]["spec"]["roles"]

    def catalogue(self, me, ns):
        """What an agent of the Org could use."""
        self.get(me, "Org", None, ns)
        o = self.cluster.objects
        policy = o.get(("AccessPolicy", ns, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
        tools = []
        for (op_ns, op), (acts_as, effect) in sorted(references.operations(self.cluster.docs()).items()):
            if op_ns == ns:
                t = publisher(o, ns, op.split(".")[0])
                tools.append({"name": op, "tool": op.split(".")[0], "description": t["doc"]["spec"]["description"], "effect": effect, "actsAs": acts_as,
                              "roles": policy.get("roles", {}).get(op, [])})
        return {"tools": tools, "roles": self.org_roles(ns), "images": self.images,
                "models": [{"name": k[2], "provider": v["doc"]["spec"]["provider"], "api": v["doc"]["spec"]["api"]} for k, v in sorted(self.objects(me, "Model").items())
                           if not v["doc"]["spec"]["api"].endswith("-embeddings")],
                "evals": [{"name": k[2], "description": v["doc"]["spec"]["description"], "type": "cases" if "cases" in v["doc"]["spec"] else "conversations"}
                          for k, v in sorted(self.objects(me, "Eval").items()) if k[1] == ns],
                "egress": [{"name": k[2], "hosts": [h for r in v["doc"]["spec"]["rules"] for h in r.get("https", r.get("http"))["hosts"]]} for k, v in sorted(self.objects(me, "EgressProfile").items())]}

    def platform_view(self, me):
        p = self.cluster.platform()
        down, uses = self.down(), {}
        for part, n in p["doc"]["spec"]["use"].items():
            uses.setdefault(n, []).append(part)
        agents = [(k, o["doc"]["spec"]) for k, o in sorted(self.objects(me, "Agent").items())]
        models = [{"name": k[2], "provider": o["doc"]["spec"]["provider"], "available": o["status"]["conditions"][0]["status"] == "True", "api": o["doc"]["spec"]["api"],
                   "usedBy": [{"org": ak[1], "name": ak[2], "fallback": s.get("fallback", {}).get(k[2])} for ak, s in agents if k[2] in s.get("needs", {}).get("models", [])]}
                  for k, o in sorted(self.objects(me, "Model").items())]
        providers = [{"name": n, "driver": x["driver"], "url": x.get("url"), "ready": n not in down, "message": down.get(n, ""), "for": uses.get(n, []),
                      "models": [m["name"] for m in models if m["provider"] == n],
                      "agents": [{"org": k[1], "name": k[2]} for k, s in agents if n in [q for q, _, _ in self.providers_of(k[1], s)]]}
                     for n, x in p["doc"]["spec"]["providers"].items()]
        return {"providers": providers, "models": models}

    def resources(self, me):
        out = []
        for k, o in sorted(self.objects(me).items(), key=lambda x: ([m["kind"] for m in model.KINDS].index(x[0][0]), x[0][1] or "", x[0][2])):
            ready = o["status"]["conditions"][-1]
            out.append({"kind": k[0], "org": k[1], "name": k[2], "ready": ready["status"], "message": ready["message"], "owner": ROLE_NAMES.get(OWNERS.get(k[0]), "whoever may stop things")})
        return out

    def resource(self, me, kind, ns, name):
        o = self.get(me, kind, ns, name)
        text = self.repo.tree().text((kind, ns, name))
        notes = [f"{f}: {x}" for f in ("unknown", "withheld", "unenforceable", "missing") for x in o["status"].get(f, [])]
        fields = []

        def walk(s, path, required):
            for n, c in s.get("properties", {}).items():
                t = " or ".join(c["enum"]) if "enum" in c else c.get("type", "quantity")
                fields.append({"path": f"{path}{n}", "type": t, "required": n in s.get("required", []), "description": c.get("description", "").replace("`", "")})
                inner = c.get("items") or c.get("additionalProperties") or c
                if isinstance(inner, dict):
                    walk(inner, f"{path}{n}{'[]' if 'items' in c else '.<name>' if inner is c.get('additionalProperties') else ''}.", required)
        walk(checks.KINDS[kind]["spec"], "", False)
        return {"kind": kind, "org": ns, "name": name, "yaml": text or yaml.safe_dump(o["doc"], sort_keys=False), "inGit": text is not None, "spec": next((d["spec"] for d in self.repo.tree().docs() if key(d) == (kind, ns, name)), None),
                "conditions": o["status"]["conditions"], "notes": notes, "fields": fields, "owner": ROLE_NAMES.get(OWNERS.get(kind), "whoever may stop things"),
                "summary": checks.KINDS[kind]["summary"].replace("`", ""), "mine": bool(OWNERS.get(kind)) and me.has(OWNERS[kind], self.org_of((kind, ns, name)))}

    def orgs_view(self, me):
        agents = self.agents(me)
        out = []
        for k, o in sorted(self.objects(me, "Org").items()):
            spec, mine = o["doc"]["spec"], [a for a in agents if a["org"] == k[2]]
            ready = o["status"]["conditions"][-1]
            out.append({"name": k[2], "displayName": spec.get("displayName", k[2]), "roles": spec["roles"], "limits": spec.get("limits", {}), "currency": self.currency(), "agents": len(mine),
                        "trouble": sum(a["explain"]["state"] not in ("live", "releasing") for a in mine), "tools": sum(x[0] in ("Tool", *references.PUBLISHES) and x[1] == k[2] for x in self.cluster.objects),
                        "ready": ready["status"], "message": ready["message"]})
        return out

    def map(self, me, ns):
        """An Org as it is now: who asks, the agents, what they reach and through what. A line is a right that exists, or one that's missing."""
        self.get(me, "Org", None, ns)
        o, down = self.cluster.objects, self.down()
        policy = o.get(("AccessPolicy", ns, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
        platform = self.cluster.platform()["doc"]["spec"]
        loops = [(k[2], x["doc"]["spec"]) for k, x in sorted(o.items(), key=str) if k[0] == "Loop" and k[1] == ns]
        ops = {}
        for (n, op), (acts_as, effect) in sorted(references.operations(self.cluster.docs()).items()):
            if n == ns:
                ops.setdefault(op.split(".")[0], []).append({"name": op.split(".")[1], "effect": effect})
        agents, models = [], {}
        for k in sorted(self.objects(me, "Agent")):
            if k[1] != ns:
                continue
            a, st, grant = self.summary(k), o[k]["status"], policy.get("agents", {}).get(k[2])
            in_loops = [n for n, s in loops if k[2] in [x["agent"] for x in s["stages"]]]
            asked = [] if a["schedule"] or grant is None else grant.get("roles", self.org_roles(ns))
            missing = set(st.get("missingGrants", []))
            tools = {t.split(".")[0] for t in a["tools"]}
            agents.append({"name": a["name"], "state": a["explain"]["state"], "title": a["explain"]["title"], "archetype": a["archetype"], "revision": a["revision"],
                           "from": [f"role:{r}" for r in asked] + [f"loop:{n}" for n in in_loops] + (["schedule"] if a["schedule"] else []), "models": a["models"], "tools": sorted(tools),
                           "missing": sorted({m if m in a["models"] else m.split(".")[0] for m in missing if not m.startswith("egress ")})})
            for m in a["models"]:
                models[m] = None
        for m in models:
            x = o.get(("Model", None, m))
            models[m] = {"name": m, "provider": x and x["doc"]["spec"]["provider"], "ready": bool(x) and x["status"]["conditions"][0]["status"] == "True"}
        tools = []
        for n, listed in ops.items():
            x = publisher(o, ns, n)
            via = "code" if "codeSandbox" in x["doc"]["spec"].get("backend", {}) else {"Knowledge": "knowledge", "Memory": "memory"}.get(x["doc"]["kind"])
            provider = via and self.cluster.provider(ns, via)
            tools.append({"name": n, "kind": x["doc"]["kind"], "resource": x["doc"]["metadata"]["name"], "ready": x["status"]["conditions"][-1]["status"] == "True" and provider not in down, "operations": listed})

        def gateway(part):
            n = self.cluster.provider(ns, part)
            return n and {"name": n, "ready": n not in down}
        sources = [{"id": f"role:{r}", "name": r, "what": "role"} for r in self.org_roles(ns)] + [{"id": f"loop:{n}", "name": n, "what": "Loop"} for n, _ in loops]
        if any("schedule" in a["from"] for a in agents):
            sources.append({"id": "schedule", "name": "On a schedule", "what": "nobody asks"})
        use = {**platform["use"], **o[("Org", None, ns)]["doc"]["spec"].get("use", {})}
        return {"org": ns, "sources": sources, "agents": agents, "tools": tools, "models": list(models.values()), "gateways": {"models": gateway("models"), "tools": gateway("tools")},
                "platform": [{"part": p, "name": n, "ready": n not in down} for p, n in use.items() if p not in ("models", "tools")]}

    def activity(self, me, org=None, limit=60):
        """What happened, newest first: changes to git, releases, failed Evals and stops."""
        out = []
        for c in self.repo.log(limit):
            if c["commit"] not in self._touched:
                before = self.repo.tree(c["parent"]) if c["parent"] else Tree({})
                self._touched[c["commit"]] = [k for k, _, _ in self.differences(before, self.repo.tree(c["commit"]))]
            keys = self._touched[c["commit"]]
            orgs = {self.org_of(k) for k in keys}
            if not all(me.sees(o) for o in orgs) or (org and orgs and not orgs & {org, None}):
                continue
            one = keys[0] if len(keys) == 1 and keys[0] in self.cluster.objects else None
            out.append({"at": c["at"], "kind": "change", "text": c["title"], "detail": f"By {c['author']}" + (f", approved by {c['approver']}" if c["approver"] not in (None, c["author"]) else ""),
                        "link": one and {"kind": one[0], "org": one[1], "name": one[2]}})
        for (_, ns, n), o in self.objects(me, "Agent").items():
            if org in (None, ns):
                link, r = {"kind": "Agent", "org": ns, "name": n}, o["status"]["revisions"]
                out += [{"at": seconds(v["since"]), "kind": "live", "text": f"{n} v{v['number']} {'came back' if v.get('returned') else 'went live'}", "detail": "", "link": link} for v in [r.get("current"), *r.get("history", [])] if v and v.get("since")]
                out += [{"at": seconds(e["finishedAt"]), "kind": "failed", "text": f"{n} v{e['revision']} didn't pass {e['name']}", "detail": f"{e['passRate']:g}% passed", "link": link}
                        for e in o["status"].get("evals", []) if e["state"] == "Failed"]
        for (_, ns, n), o in self.objects(me, "Hold").items():
            s = o["doc"]["spec"]
            if org in (None, ns):
                out.append({"at": seconds(o["status"]["since"]), "kind": "stopped", "text": f"{s.get('agent') or s.get('loop') or ns} was stopped", "detail": f"By {s['by']}: {s['reason']}",
                            "link": {"kind": "Agent", "org": ns, "name": s["agent"]} if s.get("agent") else None})
        return sorted(out, key=lambda e: -e["at"])[:limit]

    # --- traces ---

    def trace_store(self, ns):
        """Where an Org's traces are, and why they can't be shown if they can't."""
        name = self.cluster.provider(ns, "traces")
        if not name:
            return {"org": ns, "name": None, "why": "none"}
        driver = self.cluster.platform()["doc"]["spec"]["providers"].get(name, {}).get("driver")
        why = "unreadable" if not drivers.DRIVERS.get(driver, {}).get("read_api") else "down" if name in self.down() else None
        return {"org": ns, "name": name, "driver": setup.LABELS.get(driver, driver), "why": why}

    def may_read(self, me, ns):
        return any(me.has(r, ns) for r in READERS)

    @staticmethod
    def _line(t, reads):
        """One line about a trace, from its steps so far."""
        return {**{k: t[k] for k in ("id", "org", "agent", "revision", "at", "took", "state", "by", "session")}, "person": bool(t["role"]),
                "calls": {k: sum(s["kind"] == k for s in t["spans"]) for k in ("model", "tool")}, "why": t.get("why") or next((s["detail"] for s in t["spans"] if s["state"] not in ("ok", "running")), ""),
                "tokens": sum(sum(s["tokens"].values()) for s in t["spans"] if s["tokens"]), "question": t["question"] if reads else None}

    def _about(self, ns):
        """What the resources say of an Org's tools and models, for steps that only name them."""
        return {"org": ns, "tools": {op: v for (o, op), v in references.operations(self.cluster.docs()).items() if o == ns}, "models": {n: o["doc"]["spec"]["provider"] for (k, _, n), o in self.cluster.objects.items() if k == "Model"},
                "models_through": self.cluster.provider(ns, "models"), "tools_through": self.cluster.provider(ns, "tools")}

    def traces(self, me, org=None, agent=None, limit=100):
        """The newest requests and runs, in every Org the person has a role in, or one, or of one agent.

        Gives a function to call without the lock: a real store takes time to answer, and others shouldn't wait for it."""
        if agent:
            self.get(me, "Agent", org, agent)
        stores, now = [self.trace_store(o["name"]) for o in self.orgs(me) if org in (None, o["name"])], self.cluster.now()
        reads, real = {s["org"]: self.may_read(me, s["org"]) for s in stores}, {s["org"]: (self.stores[s["org"]], self._about(s["org"])) for s in stores if not s["why"] and s["org"] in self.stores}
        found = [t for (ns, n), ts in self.cluster.traces.kept.items() if ns not in real and any(s["org"] == ns and not s["why"] for s in stores) and agent in (None, n) for t in ts if t["at"] <= now]
        lines, count = [self._line(seen(t, now), reads[t["org"]]) for t in sorted(found, key=lambda t: -t["at"])[:limit]], max(0, len(found) - limit)
        known = {k[1:] for k in self.cluster.objects if k[0] == "Agent"}

        def look():
            older = count
            for s in stores:
                if s["org"] in real:
                    store, about = real[s["org"]]
                    try:
                        ts, more = store.recent(agent, reads[s["org"]], now, about, limit)
                        lines.extend({**self._line(t, reads[s["org"]]), "gone": (t["org"], t["agent"]) not in known} for t in ts)
                        older = None if more or older is None else older      # it doesn't say how many
                    except Unreadable as e:
                        s["why"] = e.why
            return {"stores": stores, "traces": sorted(lines, key=lambda t: -t["at"])[:limit], "more": older}
        return look

    def trace(self, me, ns, id):
        """One request, step by step. What people and tools said is left out for those who may not read it. Gives a function, as `traces` does."""
        self.get(me, "Org", None, ns)
        store, now, reads, real = self.trace_store(ns), self.cluster.now(), self.may_read(me, ns), self.stores.get(ns)
        about = real and self._about(ns)
        all_of = [] if real else [seen(t, now) for (o, _), ts in self.cluster.traces.kept.items() if o == ns for t in ts if t["at"] <= now]

        def look():
            found = None
            if real and not store["why"]:
                try:
                    found = real.find(id, reads, now, about)
                except Unreadable as e:
                    store["why"] = e.why
            elif not store["why"]:
                t = next((t for t in all_of if t["id"] == id), None)
                found = t and (t, [x for x in all_of if t["session"] and x["session"] == t["session"] and x["agent"] == t["agent"]])
            if not found:
                raise Refused(f"{store['name']} can't be read right now." if store["why"] and store["name"] else "That trace isn't there. The store may have dropped it.", 503 if store["why"] and store["name"] else 404)
            t, conversation = found
            return {**self._line(t, reads), "spans": [s if reads else {**s, "input": None, "output": None} for s in t["spans"]], "length": t["length"], "reads": reads, "answer": t["answer"] if reads else None, "store": store,
                    "link": t.get("link") if reads else None, "others": t.get("others", 0), "cut": t.get("cut", False), "conversation": [self._line(x, reads) for x in conversation]}
        return look

    # --- operating ---

    def may_stop(self, me, ns):
        return any(me.has(r, ns) for r in STOPPERS)

    def may_resume(self, me, ns, hold):
        return me.has("security-owner", ns) or self.cluster.objects[("Hold", ns, hold)]["doc"]["spec"]["by"] == me.email

    def stop(self, me, ns, name, reason):
        self.get(me, "Agent", ns, name)
        if not self.may_stop(me, ns):
            raise Refused("Its team, the security owner and a Platform admin may stop an agent.", 403)
        if not reason.strip():
            raise Refused("Say why, for whoever finds it stopped.")
        if self.cluster.holds(ns, "agent", name):
            raise Refused(f"{name} is already stopped.", 409)
        self.cluster.hold(ns, name, me.email, reason.strip())

    def resume(self, me, ns, name):
        self.get(me, "Agent", ns, name)
        held = self.cluster.holds(ns, "agent", name)
        if not held:
            raise Refused(f"{name} isn't stopped.", 409)
        if not self.may_resume(me, ns, held[0]):
            raise Refused("Only who stopped it, or the security owner, may let it run again.", 403)
        self.cluster.release(ns, name)

    def go_back(self, me, ns, name, number, reason):
        """A change that makes an earlier revision the wanted one again. Merged at once if the person may."""
        r = self.get(me, "Agent", ns, name)["status"]["revisions"]
        want = next((v for v in [r.get("current"), *r.get("history", [])] if v and v["number"] == number and v.get("since")), None)
        old = want and next((c["doc"] for c in self.repo.history(("Agent", ns, name)) if c["doc"] and checks.revision_hash(c["doc"]["spec"]) == want["hash"]), None)
        if not old:
            raise Refused(f"v{number} never served, or git no longer has it.", 404)
        doc = copy.deepcopy(next(d for d in self.repo.tree().docs() if key(d) == ("Agent", ns, name)))
        for f in REVISION_FIELDS:        # what applies in place, such as replicas, stays as it is now
            doc["spec"].pop(f, None)
            if f in old["spec"]:
                doc["spec"][f] = old["spec"][f]
        made = self.propose(me, [{"doc": doc}], f"{name}: go back to v{number}", reason)
        merged = len(made) == 1 and made[0]["may"]["merge"]
        if merged:
            self.merge(me, made[0]["id"])
        return {"merged": merged, "change": made[0]["id"]}

    # --- rights ---

    def ask(self, me, ns, role, agent, op):
        """May someone with this role, through this agent, use this operation? With each rule that decides."""
        self.get(me, "Agent", ns, agent)
        policy = self.cluster.objects.get(("AccessPolicy", ns, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
        about = references.operations(self.cluster.docs()).get((ns, op))
        if not about:
            raise Refused(f"No Tool, Knowledge or Memory of {ns} publishes {op}.", 404)
        acts_as, effect = about
        grant, checks = policy.get("agents", {}).get(agent, {}), []
        spec = self.cluster.objects[("Agent", ns, agent)]["doc"]["spec"]
        held = self.cluster.holds(ns, "agent", agent)
        if held:
            checks.append({"ok": False, "text": f"{agent} is stopped.", "rule": f"Hold {held[0]}"})
        unattended = role == ""
        if unattended:
            runs = spec["archetype"] == "task"
            checks.append({"ok": runs, "text": f"{agent} {'is a task, so it can run when nobody asks' if runs else 'only answers people'}.", "rule": f"Agent {agent}: archetype"})
            checks.append({"ok": acts_as == "agent", "text": f"{op} acts as the {acts_as}{'' if acts_as == 'agent' else ', and there is none when nobody asks'}.", "rule": f"Tool {op.split('.')[0]}: actsAs"})
        else:
            ok = "roles" not in grant or role in grant["roles"]
            checks.append({"ok": ok and agent in policy.get("agents", {}), "rule": f"AccessPolicy: agents.{agent}.roles",
                           "text": f"{agent} is open to {'' if ok else 'only '}{said(grant['roles']) if 'roles' in grant else 'every role'}{'' if ok else f', not {role}'}." if agent in policy.get("agents", {}) else f"{agent} has no rights at all."})
            may = policy.get("roles", {}).get(op, [])
            checks.append({"ok": role in may, "text": f"{op} may be used by {'' if role in may or not may else 'only '}{said(may) if may else 'nobody'}{'' if role in may or not may else f', not {role}'}.", "rule": f"AccessPolicy: roles.{op}"})
        ok = op in self.cluster.rights(ns, agent)["tools"]
        source = "its own rights" if op in grant.get("tools", []) else said([f"the set {s}" for s in grant.get("sets", []) if op in policy["sets"].get(s, {}).get("tools", [])] or ["no rule"])
        checks.append({"ok": ok, "text": f"{agent} {'is' if ok else 'isn’t'} granted {op}{f', by {source}' if ok else ''}.", "rule": f"AccessPolicy: agents.{agent}"})
        if unattended and effect == "irreversible":
            by = policy.get("approvals", {}).get(op, {}).get("by")
            checks.append({"ok": bool(by), "text": f"It can't be undone, so {said(by, 'or') + ' must approve each call' if by else 'someone must approve it, and nobody is named'}.", "rule": f"AccessPolicy: approvals.{op}"})
        yes = all(c["ok"] for c in checks)
        then = "The business API still checks that the data belongs to the user." if yes and acts_as == "user" else "The business API still checks what this agent may touch." if yes else ""
        return {"yes": yes, "checks": checks, "then": then, "effect": effect}

    def access(self, me, ns):
        """Every operation of an Org: which roles and which agents reach it."""
        self.get(me, "Org", None, ns)
        o = self.cluster.objects.get(("AccessPolicy", ns, "default")) or {"doc": {"spec": {}}, "status": None}      # a new Org has none yet
        policy, names = o["doc"]["spec"], [k[2] for k in sorted(self.objects(me, "Agent")) if k[1] == ns]
        rights = {a: self.cluster.rights(ns, a)["tools"] for a in names}
        ops = [{"name": op, "effect": effect, "actsAs": acts_as, "roles": policy.get("roles", {}).get(op, []), "approvers": policy.get("approvals", {}).get(op, {}).get("by", []),
                "agents": [a for a in names if op in rights[a]]} for (n, op), (acts_as, effect) in sorted(references.operations(self.cluster.docs()).items()) if n == ns]
        st = o["status"] or {"conditions": [{}, {"status": "True"}]}
        return {"exists": o["status"] is not None, "roles": self.org_roles(ns), "agents": names, "operations": ops, "sets": {n: {**s, "agents": [a for a in names if n in policy.get("agents", {}).get(a, {}).get("sets", [])]} for n, s in policy.get("sets", {}).items()},
                "published": st["conditions"][1]["status"] == "True", "notes": [f"{f}: {x}" for f in ("unknown", "withheld", "unenforceable") for x in st.get(f, [])]}

    # --- changes: working them out ---

    def edited(self, me, edits, base=None):
        """Main with the edits, and what each is wrong with."""
        tree, errors, docs = base or self.repo.tree(), [], []
        for e in edits:
            if "delete" in e:
                k = (e["delete"]["kind"], e["delete"].get("namespace"), e["delete"]["name"])
                if not me.sees(self.org_of(k)) or not tree.find(k):
                    raise Refused("It isn't in git.", 404)
                tree.delete(k)
                continue
            if "yaml" in e:
                if len(e["yaml"]) > MAX_TEXT:
                    raise Refused("That's too long.")
                try:
                    doc, text = yaml.safe_load(e["yaml"]), e["yaml"]
                except yaml.YAMLError as x:
                    mark = getattr(x, "problem_mark", None)
                    errors.append(f"Line {mark.line + 1 if mark else '?'}: {getattr(x, 'problem', 'not valid YAML')}")
                    continue
            else:
                doc, text = e["doc"], None
            if not isinstance(doc, dict) or not isinstance(doc.get("metadata"), dict) or not isinstance(doc.get("spec"), dict) or doc.get("kind") not in OWNERS:
                errors.append("A Hold isn't kept in git." if isinstance(doc, dict) and doc.get("kind") == "Hold" else "It needs an apiVersion, a kind loopstrata has, metadata and spec.")
                continue
            wrong = checks.check_resource(copy.deepcopy(doc), "")
            if wrong:
                errors += [w.strip() for w in wrong]
                continue
            k = key(doc)
            if not me.sees(self.org_of(k)):
                raise Refused(f"You have no role in {self.org_of(k)}.", 403)
            if e.get("new") and tree.find(k):
                errors.append(f"There's already a {k[0]} named {k[2]}.")
                continue
            tree.put_text(text) if text is not None else tree.put(doc)
            docs.append(doc)
        return tree, errors, docs

    def grants(self, tree, ns, name, used_by=None):
        """The tree with the AccessPolicy giving an agent what it needs and lacks, and what that is."""
        docs = {key(d): defaults(d) for d in tree.docs()}
        agent, policy = docs.get(("Agent", ns, name)), docs.get(("AccessPolicy", ns, "default"))
        if not agent:
            return tree, []
        spec = policy["spec"] if policy else {}
        about = references.operations(docs.values())
        rights = references.rights_of(spec, name, lambda op: about.get((ns, op), ("", ""))[1])
        missing = self.cluster.missing(agent["spec"], rights, docs.get(("Org", None, ns), {"spec": {}})["spec"].get("defaultEgress", []))
        old_roles = spec.get("agents", {}).get(name, {}).get("roles")
        roles = used_by if used_by is not None else old_roles
        if not missing and roles == old_roles:
            return tree, []
        out = Tree(tree.files)
        raw = next((d for d in tree.docs() if key(d) == ("AccessPolicy", ns, "default")), {"apiVersion": checks.API_VERSION, "kind": "AccessPolicy", "metadata": {"name": "default", "namespace": ns}, "spec": {}})
        grant = raw["spec"].setdefault("agents", {}).setdefault(name, {})
        if roles != old_roles:
            grant["roles"] = roles
            grant.update({f: grant.pop(f) for f in [f for f in grant if f != "roles"]})
        for x in missing:
            field = "egress" if x.startswith("egress ") else "models" if x in agent["spec"].get("needs", {}).get("models", []) else "tools"
            grant.setdefault(field, []).append(x.removeprefix("egress "))
        out.put(raw)
        return out, missing

    def grants_in(self, change, ns, name, wanted):
        """Whether an open change grants an agent all of these."""
        if ("AccessPolicy", ns, "default") not in self.touched(change):
            return False
        try:
            docs = self.once(("docs", change), lambda: {key(d): defaults(d) for d in self.repo.result(change).docs()})
        except Conflict:
            return False
        about = references.operations(docs.values())
        rights = references.rights_of(docs[("AccessPolicy", ns, "default")]["spec"], name, lambda op: about.get((ns, op), ("", ""))[1])
        return set(x.removeprefix("egress ") for x in wanted) <= set(rights["tools"] + rights["models"] + rights["egress"])

    def once(self, what, work):
        """Remembers an answer that depends on git alone, until git changes."""
        if self._seen[0] != self.repo.version:
            self._seen = (self.repo.version, {})
        if what not in self._seen[1]:
            self._seen[1][what] = work()
        return self._seen[1][what]

    def touched(self, change):
        return self.once(("touched", change), lambda: self._touches(change))

    def _touches(self, change):
        try:
            return {k for k, a, b in self.differences(self.repo.tree(), self.repo.result(change))}
        except Conflict:
            return set()

    @staticmethod
    def differences(before, after):
        a, b = {key(d): d for d in before.docs()}, {key(d): d for d in after.docs()}
        return [(k, a.get(k), b.get(k)) for k in sorted(set(a) | set(b), key=str) if a.get(k) != b.get(k)]

    def effect(self, before, after, full=None):
        """What a change does, in words, with how much care each line deserves. `full` is everything asked for with it."""
        out, b_docs, a_docs = [], [defaults(d) for d in before.docs()], [defaults(d) for d in after.docs()]
        ops_b, ops_a = references.operations(b_docs), references.operations([defaults(d) for d in full.docs()] if full else a_docs)

        def say(level, text):
            out.append({"level": level, "text": text})
        for (kind, ns, name), old, new in self.differences(before, after):
            if kind == "Agent":
                self._agent_effect(ns, name, old, new, say)
            elif kind == "AccessPolicy":
                o, n = (old or {"spec": {}})["spec"], (new or {"spec": {}})["spec"]
                for a in sorted(set(o.get("agents", {})) | set(n.get("agents", {}))):
                    ro = references.rights_of(o, a, lambda op: ops_b.get((ns, op), ("", ""))[1])
                    rn = references.rights_of(n, a, lambda op: ops_a.get((ns, op), ("", ""))[1])
                    for x in [x for x in rn["tools"] if x not in ro["tools"]]:
                        acts_as, effect = ops_a.get((ns, x), ("user", "its Tool isn't there yet"))
                        who = [r for r in n.get("roles", {}).get(x, []) if r in rn.get("roles", [r])] if acts_as == "user" else None
                        say("high" if effect == "irreversible" else "normal", f"{a} may use {x} ({effect}){'' if who is None else ', for ' + said(who) if who else ', but nobody who may use the agent may use that, so users are refused'}.")
                    for field, what in (("models", "model"), ("egress", "hosts of")):
                        for x in [x for x in rn[field] if x not in ro[field]]:
                            say("normal", f"{a} may {'call ' + x if field == 'models' else 'reach the ' + what + ' ' + x}.")
                    for field in ("tools", "models", "egress"):
                        for x in [x for x in ro[field] if x not in rn[field]]:
                            say("high", f"{a} may no longer use {x}.")
                    if ro.get("roles") != rn.get("roles") and a in n.get("agents", {}):
                        say("normal", f"{a} is open to {said(rn['roles']) if rn.get('roles') else 'every role of ' + ns}.")
                    for f, what in (("perUser", "limits per user"), ("budget", "budget")):
                        if ro.get(f) != rn.get(f):
                            say("normal", f"{a}'s {what} change{'s' if f == 'budget' else ''}.")
                for op in sorted(set(o.get("roles", {})) | set(n.get("roles", {}))):
                    for r in [r for r in n.get("roles", {}).get(op, []) if r not in o.get("roles", {}).get(op, [])]:
                        eff = ops_a.get((ns, op), ("", "its Tool isn't there yet"))[1]
                        say("high" if eff == "irreversible" else "normal", f"People with the role {r} may use {op} ({eff}), through any agent granted it.")
                    for r in [r for r in o.get("roles", {}).get(op, []) if r not in n.get("roles", {}).get(op, [])]:
                        say("high", f"People with the role {r} may no longer use {op}.")
                if o.get("approvals") != n.get("approvals"):
                    say("high", "Who approves what changes.")
                for f in ("services", "loops"):
                    if o.get(f) != n.get(f):
                        say("normal", f"Rights under {f} change.")
            else:
                verb = "Adds" if not old else "Removes" if not new else "Changes"
                users = self._users(kind, ns, name, b_docs)
                say("high" if not new and users else "normal", f"{verb} the {kind} {name}" + (f", used by {said(users) if len(users) < 5 else f'{len(users)} agents'}." if users else "."))
        return out

    @staticmethod
    def _users(kind, ns, name, docs):
        out = []
        for d in docs:
            if d["kind"] == "Agent" and (ns is None or d["metadata"]["namespace"] == ns):
                s = d["spec"]
                tool = references.PUBLISHES.get(kind, "") + name
                if (kind == "Model" and name in s.get("needs", {}).get("models", [])) or (kind in ("Tool", *references.PUBLISHES) and any(t.startswith(tool + ".") for t in s.get("needs", {}).get("tools", []))) \
                        or (kind == "EgressProfile" and name in s.get("egress", [])) or (kind == "Eval" and name in [e["name"] for e in s.get("evals", [])]):
                    out.append(d["metadata"]["name"])
        return out

    def _agent_effect(self, ns, name, old, new, say):
        if not new:
            return say("high", f"Deletes {name}: its sandboxes go, and its sign-in is disabled.")
        spec = defaults(new)["spec"]
        gate = [e["name"] for e in spec.get("evals", []) if e["blocks"]]
        passes = f"must pass {said(gate)} before anyone uses it" if gate else "goes live without passing any Eval"
        if not old:
            return say("normal" if gate or spec["archetype"] == "task" else "high", f"Creates {name}. Its first revision {'has no Evals: tasks have none' if spec['archetype'] == 'task' else passes}.")
        h = checks.revision_hash(new["spec"])
        if h == checks.revision_hash(old["spec"]):
            fields = sorted(f for f in set(old["spec"]) | set(new["spec"]) if old["spec"].get(f) != new["spec"].get(f))
            return say("normal", f"Applies to the running {name} in place: {said(fields)}. No new revision, so no Evals run.")
        revisions = self.cluster.objects.get(("Agent", ns, name), {"status": {}})["status"].get("revisions", {})
        back = next((r for r in revisions.get("history", []) if r["hash"] == h and r["gate"] == "Passed" and r.get("since")), None)
        if back:
            return say("normal", f"Goes back to v{back['number']}, which passed and served before, so it returns without its Evals.")
        say("normal" if gate or spec["archetype"] == "task" else "high", f"Makes a new revision of {name}" + ("." if spec["archetype"] == "task" else f", which {passes}."))

    @staticmethod
    def open_to(tree, ns, opens):
        """The tree with the AccessPolicy letting these roles use these operations."""
        out = Tree(tree.files)
        raw = next((d for d in tree.docs() if key(d) == ("AccessPolicy", ns, "default")), {"apiVersion": checks.API_VERSION, "kind": "AccessPolicy", "metadata": {"name": "default", "namespace": ns}, "spec": {}})
        for op, roles in opens.items():
            if roles:
                raw["spec"].setdefault("roles", {})[op] = sorted(set(raw["spec"].get("roles", {}).get(op, [])) | set(roles))
        errors = checks.check_resource(copy.deepcopy(raw), "")
        if raw["spec"]:
            out.put(raw)
        return out, [e.strip() for e in errors]

    def warnings(self, me, base, after):
        """What a change makes wrong that wasn't, in the Orgs that this person sees."""
        before, now = (set(references.check_references([defaults(d) for d in tree.docs()])) for tree in (base, after))
        return sorted({str(f) for f in now - before if me.sees(self.org_of((f.kind, f.org, f.name)))})

    def draft(self, me, edits, used_by=None, rights=True, opens=None):
        """What a change would be: what's wrong, what it does, and the changes it takes, one for each owner."""
        base = self.repo.tree()
        after, errors, docs = self.edited(me, edits)
        if errors:
            return {"errors": errors, "warnings": [], "missing": [], "changes": []}
        full, missing = after, []
        tool = next((d for d in docs if d["kind"] == "Tool"), None)
        if opens and tool:
            full, errors = self.open_to(full, tool["metadata"]["namespace"], {op: r for op, r in opens.items() if op.startswith(tool["metadata"]["name"] + ".")})
            if errors:
                return {"errors": errors, "warnings": [], "missing": [], "changes": []}
        if rights:
            for d in docs:
                if d["kind"] == "Agent":
                    full, more = self.grants(full, d["metadata"]["namespace"], d["metadata"]["name"], used_by)
                    missing += more
        warnings = self.warnings(me, base, full)
        by_owner = {}
        for k, old, new in self.differences(base, full):
            by_owner.setdefault(OWNERS[k[0]], []).append((k, new))
        changes = []
        for owner, parts in sorted(by_owner.items(), key=lambda x: x[0] == "security-owner"):
            tree = Tree(base.files)
            for k, new in parts:
                tree.put_text(full.text(k)) if new else tree.delete(k)
            changes.append({"owner": ROLE_NAMES[owner], "role": owner, "effect": self.effect(base, tree, full), "files": base.diff(tree), "_tree": tree})
        warnings += [f"No role may use {t}, so every user's call to it is refused. The security owner adds one under `roles`." for d in docs if d["kind"] == "Agent" and "schedule" not in d["spec"]
                     and d["spec"].get("archetype", "service") != "task" for t in d["spec"].get("needs", {}).get("tools", [])
                     if references.operations(full.docs()).get((d["metadata"]["namespace"], t), ("",))[0] == "user" and not self._roles(full, d["metadata"]["namespace"], t)]
        return {"errors": [], "warnings": warnings, "missing": missing, "changes": changes}

    @staticmethod
    def _roles(tree, ns, op):
        return next((d["spec"].get("roles", {}).get(op) for d in tree.docs() if key(d) == ("AccessPolicy", ns, "default")), None)

    # --- changes: making and deciding them ---

    def propose(self, me, edits, title, reason, used_by=None, opens=None):
        d = self.draft(me, edits, used_by, opens=opens)
        if d["errors"]:
            raise Refused("It isn't valid yet.", errors=d["errors"])
        if not d["changes"]:
            raise Refused("Nothing would change.")
        if not title.strip() or not reason.strip():
            raise Refused("Say what it does and why, for whoever decides.")
        ids = []
        for c in d["changes"]:
            rights = c["role"] == "security-owner" and len(d["changes"]) > 1
            ids.append(self.repo.open(c["_tree"], f"Rights for: {title}" if rights else title, reason, me.git(), related=ids))
        return [self.change(me, i) for i in ids]

    def request_rights(self, me, ns, name, reason):
        self.get(me, "Agent", ns, name)
        base = self.repo.tree()
        tree, missing = self.grants(base, ns, name)
        if not missing:
            raise Refused(f"{name} already has every right it needs.")
        if not reason.strip():
            raise Refused("Say why it needs them, for the security owner.")
        return self.change(me, self.repo.open(tree, f"Rights for {name}", reason, me.git()))

    def change(self, me, change, detail=True):
        c = self.repo.change(change)
        if not c:
            raise Refused("That change is no longer open.", 404)
        out = {k: c[k] for k in ("id", "title", "reason", "author", "at")}
        base = self.repo.tree()
        try:
            after = self.repo.result(change)
        except Conflict as x:
            return {**out, "conflict": str(x), "touches": [], "owners": [], "effect": [], "files": [], "warnings": [], "related": [], "deciders": [], "may": {"merge": False, "why": "It conflicts.", "close": c["email"] == me.email}}
        diff = self.differences(base, after)
        touched = [k for k, _, _ in diff]
        if not all(me.sees(self.org_of(k)) for k in touched):
            raise Refused("That change is no longer open.", 404)
        roles = {(OWNERS[k[0]], self.org_of(k)) for k in touched}
        lacks = sorted({ROLE_NAMES[r] for r, org in roles if not me.has(r, org)})
        own_rights = c["email"] == me.email and any(r == "security-owner" for r, _ in roles)
        why = f"The {said(lacks)} {'decides' if len(lacks) == 1 else 'decide'}." if lacks else "Nobody approves rights they asked for." if own_rights else ""
        out.update(touches=[{"kind": k[0], "org": k[1], "name": k[2]} for k in touched], owners=sorted({ROLE_NAMES[r] for r, _ in roles}), conflict=None,
                   deciders=[{"id": p.id, "name": p.name} for p in self.people.values() if roles and all(p.has(r, org) for r, org in roles) and not (p.email == c["email"] and any(r == "security-owner" for r, _ in roles))],
                   may={"merge": not why, "why": why, "close": c["email"] == me.email or not lacks})
        if detail:
            links = [r for r in self.repo.changes() if r["id"] in c["related"] or change in r["related"]]
            out.update(effect=self.effect(base, after), files=base.diff(after), related=[{"id": r["id"], "title": r["title"]} for r in links],
                       warnings=self.warnings(me, base, after))
        return out

    def changes(self, me):
        out = []
        for c in self.repo.changes():
            try:
                out.append(self.change(me, c["id"], detail=False))
            except Refused:
                pass
        return out

    def merge(self, me, change):
        c = self.change(me, change)
        if not c["may"]["merge"]:
            raise Refused(c["may"]["why"], 409 if c["conflict"] else 403)
        self.repo.merge(change, me.git())
        self.cluster.sync(self.repo.tree().docs())      # Argo CD's part

    def close(self, me, change):
        if not self.change(me, change)["may"]["close"]:
            raise Refused("Only its author, or whoever decides it, can close it.", 403)
        self.repo.close(change)

    # --- home ---

    def home(self, me, org=None):
        """What needs this person, what they wait for, what's going on, and how everything is doing."""
        needs, waits, now = [], [], []
        changes = [c for c in self.changes(me) if not org or not c["touches"] or {t["org"] or (t["kind"] == "Org" and t["name"]) or None for t in c["touches"]} & {org, None}]
        agents, platform = self.agents(me, org), self.platform_view(me)
        for c in changes:
            mine = self.repo.change(c["id"])["email"] == me.email
            item = {"title": c["title"], "detail": c["reason"], "at": c["at"], "change": c["id"]}
            if c["may"]["merge"]:
                needs.append({**item, "kind": "Your change" if mine else "Decide", "by": None if mine else c["author"]})
            elif mine:
                (needs if c["conflict"] else waits).append({**item, "kind": "Conflict" if c["conflict"] else "Waiting", "detail": c["conflict"] or c["may"]["why"]})
        down = self.down()
        for p in platform["providers"]:
            if p["name"] in down:
                item = {"kind": "Provider", "title": f"{p['name']} isn't answering", "detail": "1 agent depends on it." if len(p["agents"]) == 1 else f"{len(p['agents'])} agents depend on it.", "page": "platform"}
                (needs if me.has("platform-admin", "*") else now).append(item)
        for a in agents:
            e, link = a["explain"], {"agent": {"org": a["org"], "name": a["name"]}}
            at = (e["action"] or {}).get("resource")       # what someone else must repair
            if e["state"] in ("live", "degraded") or (e["state"] == "failing" and e["who"] == ROLE_NAMES["platform-admin"] and not at):
                continue      # a provider's failure is listed once, above
            item = {"kind": {"failing": "Failing", "waiting": "Waiting", "stopped": "Stopped", "releasing": "Releasing"}[e["state"]], "title": f"{a['name']}: {e['title'][0].lower() + e['title'][1:]}", "detail": e["detail"], **link}
            asked = (e["action"] or {}).get("change")
            can = me.has(OWNERS[at["kind"]], self.org_of((at["kind"], at["org"], at["name"]))) if at else me.has("agent-team", a["org"])
            if e["state"] in ("failing", "waiting") and can and not asked:
                needs.append({**item, "kind": "Fix"})
            elif not asked:
                now.append(item)
        for k, o in self.objects(me, "AccessPolicy").items():
            if me.has("security-owner", k[1]) and org in (None, k[1]):
                needs += [{"kind": "Fix", "title": "The AccessPolicy can't be enforced as written", "detail": x, "resource": {"kind": k[0], "org": k[1], "name": k[2]}} for x in o["status"].get("unenforceable", [])]
                needs += [{"kind": "Fix", "title": "The AccessPolicy names something that isn't there", "detail": x, "resource": {"kind": k[0], "org": k[1], "name": k[2]}} for x in o["status"].get("unknown", [])]
        states = {}
        for a in agents:
            states[a["explain"]["state"]] = states.get(a["explain"]["state"], 0) + 1
        events = self.activity(me, org)
        week = [e for e in events if e["at"] > time.time() - 7 * 86400]
        order = ["failing", "stopped", "waiting", "degraded", "releasing", "live"]
        return {"needs": needs, "waits": waits, "now": now, "agents": len(agents), "live": sum(a["explain"]["state"] in ("live", "degraded") for a in agents), "states": states,
                "all": [{"org": a["org"], "name": a["name"], "state": a["explain"]["state"], "title": a["explain"]["title"]} for a in sorted(agents, key=lambda a: (order.index(a["explain"]["state"]), a["org"], a["name"]))], "changes": len(changes), "providers": len(platform["providers"]), "down": sorted(down),
                "models": len(platform["models"]), "releases": sum(e["kind"] == "live" for e in week), "failed": sum(e["kind"] == "failed" for e in week), "activity": events[:8], "setup": setup.steps(self, me, org)}
