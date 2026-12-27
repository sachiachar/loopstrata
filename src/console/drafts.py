"""Works out what a change to the resources would be: what's wrong with it, what it does, which rights it lacks, and who decides it.

It needs the resources in git and nothing else, so no cluster and no simulator. The console and the assistant (src/assistant/) both use it.
"""
import copy

import checks
import references
from repo import NotRead, Tree, key, load

# Who owns each kind: the "Written by" column of API.md. A change is merged by someone with that role.
# An Org admin owns none: they look after their Org's users, at the identity provider.
OWNERS = {"Platform": "platform-admin", "Org": "platform-admin", "Model": "platform-admin", "EgressProfile": "security-owner", "AccessPolicy": "security-owner",
          "Tool": "api-owner", "Knowledge": "api-owner", "Memory": "api-owner", "Agent": "agent-team", "Eval": "agent-team", "Loop": "process-owner"}
ROLE_NAMES = {"platform-admin": "Platform admin", "org-admin": "Org admin", "security-owner": "security owner", "api-owner": "API and content owners", "agent-team": "agent's team",
              "process-owner": "process owner"}
MAX_TEXT = 256 * 1024


class Refused(Exception):
    """Something the person asked for can't be done. Says why."""

    def __init__(self, message, status=400, errors=()):
        super().__init__(message)
        self.status, self.errors = status, list(errors)


def said(names, word="and"):
    names = list(names)
    return names[0] if len(names) == 1 else f"{', '.join(names[:-1])} {word} {names[-1]}"


def defaults(doc):
    doc = copy.deepcopy(doc)
    checks.apply_defaults(checks.KINDS[doc["kind"]]["spec"], doc.get("spec", {}))
    return doc


def lacks(spec, rights, default_egress):
    """What an agent needs and isn't granted."""
    needs = spec.get("needs", {})
    return [x for x in needs.get("tools", []) if x not in rights["tools"]] + [x for x in needs.get("models", []) if x not in rights["models"]] \
        + [f"egress {e}" for e in spec.get("egress", []) if e not in rights["egress"] + default_egress]


class Drafts:
    """`repo` has the resources: its tree() gives them. `me`, the person asking, says with sees() which Orgs they see."""

    def __init__(self, repo):
        self.repo = repo

    def history(self, ns, name):
        """An agent's earlier revisions, newest first, as its status has them. None without a cluster."""
        return []

    @staticmethod
    def org_of(k):
        return k[2] if k[0] == "Org" else k[1]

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
                    doc, text = load(e["yaml"]), e["yaml"]
                except NotRead as x:
                    errors.append(str(x)[0].upper() + str(x)[1:])
                    continue
            else:
                doc, text = e["doc"], None
            if not isinstance(doc, dict) or not isinstance(doc.get("metadata"), dict) or not isinstance(doc.get("spec"), dict) or not isinstance(doc.get("kind"), str) or doc["kind"] not in OWNERS:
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
        missing = lacks(agent["spec"], rights, docs.get(("Org", None, ns), {"spec": {}})["spec"].get("defaultEgress", []))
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
                    if a in n.get("agents", {}) and (a not in o.get("agents", {}) or ro.get("roles") != rn.get("roles")):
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
        back = next((r for r in self.history(ns, name) if r["hash"] == h and r["gate"] == "Passed" and r.get("since")), None)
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
        for d in docs:
            if opens and d["kind"] == "Tool":
                full, errors = self.open_to(full, d["metadata"]["namespace"], {op: r for op, r in opens.items() if op.startswith(d["metadata"]["name"] + ".")})
                if errors:
                    return {"errors": errors, "warnings": [], "missing": [], "changes": []}
        if rights:
            for d in docs:
                if d["kind"] == "Agent":
                    full, more = self.grants(full, d["metadata"]["namespace"], d["metadata"]["name"], used_by)
                    missing += more
        for k, _, new in self.differences(base, full):        # the policies that were made here, and not by the person
            if new and k[0] == "AccessPolicy" and (wrong := checks.check_resource(copy.deepcopy(new), "")):
                return {"errors": [w.strip() for w in wrong], "warnings": [], "missing": [], "changes": []}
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
