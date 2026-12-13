"""A stand-in for Argo CD, the controller and everything behind it, until they exist.

It takes the resources on main and moves each one's conditions through the steps API.md describes, with the
status the CRDs define and nothing else. No agent runs and nothing outside this process is called. Faults
can be switched on, to see what the console makes of them. What it must report is what a real controller
must: test_console.py checks every status against the schema.
"""
import copy
import hashlib
import json
import threading
import time

import checks
import drivers
import model
import references
from traces import Traces

# How long each step takes here, in seconds. Real gateway deploys take minutes.
IDENTITY, DEPLOY, SNAPSHOT, RETURN, GATE, REPORT = 1, 8, 4, 1, 8, 12


def iso(t):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(t))


def ident(doc):
    return doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]


def digest(x):
    return hashlib.sha256(json.dumps(x, sort_keys=True, default=str).encode()).hexdigest()[:16]


class Simulator:
    def __init__(self):
        self.lock = threading.RLock()
        self.offset = 0
        self.objects = {}              # ident: {"doc", "generation", "status"}
        self.agents, self.live, self.deploys = {}, {}, {}
        self.errors = {}               # Org: what check_references finds in it
        self.down, self.failing = set(), set()   # providers not answering; agents whose next gate fails
        self.traces, self.watched = Traces(self), False      # agents get requests once someone may watch, not while time is wound on

    def now(self):
        return time.time() + self.offset

    # --- what Argo CD does ---

    def sync(self, docs):
        with self.lock:
            docs = copy.deepcopy(docs)
            for d in docs:
                checks.apply_defaults(checks.KINDS[d["kind"]]["spec"], d["spec"])
            seen = set()
            for d in docs:
                k = ident(d)
                seen.add(k)
                o = self.objects.get(k)
                if not o:
                    self.objects[k] = {"doc": d, "generation": 1, "status": {}}
                elif o["doc"]["spec"] != d["spec"]:
                    o["doc"], o["generation"] = d, o["generation"] + 1
            for k in [k for k in self.objects if k not in seen and k[0] != "Hold"]:
                del self.objects[k]
                self.agents.pop(k[1:], None)
            self.check()
            self.reconcile()

    def check(self):
        docs = self.docs()
        orgs = [n for (kind, _, n) in self.objects if kind == "Org"]
        self.errors = {o: references.check_references([d for d in docs if d["metadata"].get("namespace") in (None, o)]) for o in orgs}

    def docs(self):
        return [o["doc"] for k, o in self.objects.items() if k[0] != "Hold"]

    # --- what someone does with kubectl ---

    def hold(self, ns, name, by, reason):
        with self.lock:
            d = {"apiVersion": checks.API_VERSION, "kind": "Hold", "metadata": {"name": f"{name}-stopped", "namespace": ns},
                 "spec": {"agent": name, "reason": reason, "by": by}}
            self.objects[ident(d)] = {"doc": d, "generation": 1, "status": {}}
            self.reconcile()

    def release(self, ns, name):
        with self.lock:
            self.objects.pop(("Hold", ns, f"{name}-stopped"), None)
            self.reconcile()

    # --- what the controller does ---

    def settle(self, start, most=200):
        """Let the time pass until nothing changes, from `start` seconds ago."""
        with self.lock:
            self.offset = -start
            for _ in range(most):
                self.reconcile()
                self.offset += 2
            self.offset = 0

    def reconcile(self):
        with self.lock:
            for step in (self._platform, self._org, self._model, self._policy, self._agent, self._others):
                step()
            if self.watched:
                self.traces.tick()

    def of(self, kind):
        return [(k, o) for k, o in self.objects.items() if k[0] == kind]

    def found(self, ns, kind, name):
        prefix = f"{kind}/{name}: "
        return [e[len(prefix):] for e in self.errors.get(ns, []) if e.startswith(prefix)]

    def write(self, o, conditions, **fields):
        """The conditions in their order, up to the first that's false; `Ready` sums them up."""
        old = {c["type"]: c for c in o["status"].get("conditions", [])}
        out, stopped = [], False
        for t in model.CONDITIONS[o["doc"]["kind"]][:-1]:
            ok, reason, message = conditions.get(t, (True, "Done", ""))
            if stopped and ok is not False:
                ok, reason, message = None, "Waiting", "Waits for the step before it."
            stopped = stopped or ok is not True
            out.append((t, ok, reason, message))
        bad = next((c for c in out if c[1] is not True), None)
        held = fields.get("heldBy")
        ready = (False, "Held", f"Stopped by {', '.join(held)}.") if held else (False, bad[2], bad[3]) if bad else (True, "Ready", "")
        out.append(("Ready", *ready))
        conds = []
        for t, ok, reason, message in out:
            status = {True: "True", False: "False", None: "Unknown"}[ok]
            since = old[t]["lastTransitionTime"] if t in old and old[t]["status"] == status else iso(self.now())
            conds.append({"type": t, "status": status, "reason": reason, "message": message, "lastTransitionTime": since})
        o["status"] = {"observedGeneration": o["generation"], "conditions": conds, **{k: v for k, v in fields.items() if v is not None}}

    def platform(self):
        return self.objects.get(("Platform", None, "default"), {"doc": {"spec": {"providers": {}, "use": {}}}, "status": {}})

    def provider(self, ns, part):
        org = self.objects.get(("Org", None, ns), {"doc": {"spec": {}}})["doc"]["spec"]
        return {**self.platform()["doc"]["spec"]["use"], **org.get("use", {})}.get(part)

    def _platform(self):
        o = self.platform()
        if "generation" not in o:
            return      # nothing is set up yet
        ps = {}
        for n, p in o["doc"]["spec"]["providers"].items():
            d = drivers.DRIVERS.get(p["driver"])
            ps[n] = {"ready": n not in self.down, "features": sorted(d["features"]) if d else []}
            if n in self.down:
                ps[n]["message"] = "Not answering."
        wrong = references.check_platform(o["doc"]) if o["status"].get("observedGeneration") != o.get("generation") else o.get("wrong", [])
        o["wrong"] = wrong
        down = sorted(self.down & set(ps))
        self.write(o, {"ConfigValid": (not wrong, "Invalid" if wrong else "Valid", "; ".join(wrong)),
                       "Reachable": (not down, "NotAnswering" if down else "Answering", f"{', '.join(down)} not answering." if down else "")}, providers=ps)

    def _org(self):
        for (_, _, n), o in self.of("Org"):
            login, wrong = self.provider(n, "identity"), self.found(n, "Org", n)
            up = login not in self.down
            self.write(o, {"IdentityReady": (up and not wrong, "Done" if up and not wrong else "Failed", "; ".join(wrong) if wrong else "" if up else f"{login} not answering.")},
                       namespace=n, scopes={"identity": n, "sandboxes": n, "traces": n})

    def _model(self):
        for (_, _, n), o in self.of("Model"):
            p = o["doc"]["spec"]["provider"]
            wrong = next((self.found(org, "Model", n) for org in self.errors if self.found(org, "Model", n)), [])
            up = p not in self.down and not wrong
            self.write(o, {"Available": (up, "Available" if up else "ProviderDown", "; ".join(wrong) if wrong else "" if up else f"{p} not answering.")})

    def rights(self, ns, agent, spec=None):
        if spec is None:
            spec = self.objects.get(("AccessPolicy", ns, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
        about = references.operations([o["doc"] for k, o in self.objects.items() if k[1] == ns])
        return references.rights_of(spec, agent, lambda op: about.get((ns, op), ("", ""))[1])

    def _policy(self):
        for (_, ns, _), o in self.of("AccessPolicy"):
            spec, h = o["doc"]["spec"], digest(o["doc"]["spec"])
            mine = self.found(ns, "AccessPolicy", ns)
            cannot = [e.removeprefix("not Enforceable: ") for e in mine if e.startswith("not Enforceable")]
            withheld = [f"{e.split()[0].removeprefix('sets.')}: {e.split()[2].rstrip(':')}" for e in mine if " withholds " in e]
            unknown = [e for e in mine if " withholds " not in e and not e.startswith("not Enforceable")]
            if not cannot and self.live.get(ns, {}).get("hash") != h:
                if self.deploys.get(ns, {}).get("hash") != h:
                    self.deploys[ns] = {"hash": h, "at": self.now()}
                gateways = {self.provider(ns, p) for p in ("models", "tools")}
                if self.now() >= self.deploys[ns]["at"] + DEPLOY and not gateways & self.down:
                    self.live[ns] = {"hash": h, "spec": copy.deepcopy(spec)}
            deployed = self.live.get(ns, {}).get("hash") == h
            self.write(o, {"Enforceable": (not cannot, "Unenforceable" if cannot else "Enforceable", "; ".join(cannot)),
                           "Published": (True if deployed else None, "Deployed" if deployed else "Deploying", "" if deployed else "The gateways are being deployed.")},
                       hash=self.live.get(ns, {}).get("hash"), withheld=withheld, unknown=unknown, unenforceable=cannot,
                       agents={a: {k: self.rights(ns, a)[k] for k in ("tools", "models", "egress")} for a in spec.get("agents", {})})

    def holds(self, ns, kind, name):
        return [k[2] for k, o in self.of("Hold") if k[1] == ns and (o["doc"]["spec"].get("org") or o["doc"]["spec"].get(kind) == name)]

    def _agent(self):
        for (_, ns, n), o in self.of("Agent"):
            self._one_agent(ns, n, o)

    def _one_agent(self, ns, n, o):
        now, spec = self.now(), o["doc"]["spec"]
        rt = self.agents.setdefault((ns, n), {"born": now, "number": 0, "current": None, "candidate": None, "history": [], "evals": {}, "reports": {}})
        h = checks.revision_hash(spec)
        cur, cand = rt["current"], rt["candidate"]
        if cand and cand["hash"] != h:
            if cand["gate"] in ("Failed", "Errored"):
                rt["history"].insert(0, cand)
            cand = None
        if not cand and not (cur and cur["hash"] == h):
            old = next((r for r in rt["history"] if r["hash"] == h), None)
            if not old:
                rt["number"] += 1
            proven = bool(old and old["gate"] == "Passed" and old.get("since"))
            cand = {"number": old["number"] if old else rt["number"], "image": spec["image"], "hash": h, "gate": "Passed" if proven else "Pending",
                    "_proven": proven, "_kept": bool(old and old.get("ready"))}
        rt["candidate"] = cand

        login = self.provider(ns, "identity")
        identity = now >= rt["born"] + IDENTITY and (login not in self.down or bool(cur))
        default = self.objects.get(("Org", None, ns), {"doc": {"spec": {}}})["doc"]["spec"].get("defaultEgress", [])
        missing = self.missing(spec, self.rights(ns, n), default)
        broken = [e for e in self.found(ns, "Agent", n) if not e.startswith("not Granted")]
        live = self.live.get(ns)
        deployed = bool(live) and not self.missing(spec, self.rights(ns, n, live["spec"]), default)
        conds = {
            "IdentityReady": (True, "Done", "") if identity else (None, "Creating", f"Waiting for {login}."),
            "Granted": (not missing and not broken, "Granted" if not missing and not broken else "Missing" if missing else "Invalid",
                        "; ".join(([f"Not granted: {', '.join(missing)}."] if missing else []) + broken)),
            "GatewaysReady": (True, "Deployed", "") if deployed else (None, "Deploying", "The gateways are being deployed with its rights."),
        }
        if cand:
            if identity and not missing and not broken and deployed:
                self._release(ns, n, spec, rt, cand, conds)
            else:
                cand.pop("_at", None)
            cand = rt["candidate"]
        self._reports(ns, n, spec, rt)

        def public(r):
            return r and {k: v for k, v in r.items() if not k.startswith("_")}
        revisions = {"current": public(rt["current"]), "candidate": public(cand), "history": [public(r) for r in rt["history"]]}
        self.write(o, conds, missingGrants=missing, heldBy=self.holds(ns, "agent", n),
                   endpoint=f"https://agents.example.net/{ns}/{n}" if identity else None,
                   identityClient=f"agent-{ns}--{n}" if identity else None, audience=f"agent-{ns}--{n}" if identity else None,
                   revisions={k: v for k, v in revisions.items() if v}, evals=list(rt["evals"].values()),
                   sandboxes={"running": 0, "suspended": 0} if spec["archetype"] != "service" else None)

    @staticmethod
    def missing(spec, rights, default_egress):
        needs = spec.get("needs", {})
        return [x for x in needs.get("tools", []) if x not in rights["tools"]] + [x for x in needs.get("models", []) if x not in rights["models"]] \
            + [f"egress {e}" for e in spec.get("egress", []) if e not in rights["egress"] + default_egress]

    def _release(self, ns, n, spec, rt, cand, conds):
        now = self.now()
        cand.setdefault("_at", now)
        took = RETURN if cand["_proven"] and cand["_kept"] else SNAPSHOT
        if now < cand["_at"] + took:
            conds["RevisionReady"] = (None, "Creating", f"Making v{cand['number']}'s template and snapshot.")
            return
        blocking = [e for e in spec.get("evals", []) if e["blocks"]]
        if blocking and not cand["_proven"]:
            cand.setdefault("_gate", now)
            if cand["gate"] in ("Pending", "Running"):
                cand["gate"] = "Running"
                done = now >= cand["_gate"] + GATE
                fails = done and (ns, n) in self.failing
                for e in blocking:
                    self._result(rt, e, cand["number"], "Running" if not done else "Failed" if fails else "Passed", 95.0 if fails else 100.0)
                if done:
                    cand["gate"] = "Failed" if fails else "Passed"
                    self.failing.discard((ns, n))
            if cand["gate"] == "Running":
                conds["GatePassed"] = (None, "Running", f"{', '.join(e['name'] for e in blocking)} running against v{cand['number']}.")
                return
            if cand["gate"] == "Failed":
                conds["GatePassed"] = (False, "Failed", f"v{cand['number']} didn't pass {', '.join(e['name'] for e in blocking)}.")
                return
        cand["gate"] = "Passed"
        if rt["current"]:
            for r in rt["history"]:
                r.pop("ready", None)
            old = {k: v for k, v in rt["current"].items() if k != "returned"}
            rt["history"].insert(0, {**old, "gate": "Passed", "until": iso(now), "ready": True})
        rt["history"] = [r for r in rt["history"] if r["number"] != cand["number"]][:10]
        rt["current"] = {"number": cand["number"], "image": cand["image"], "hash": cand["hash"], "since": iso(now), **({"returned": True} if cand["_proven"] else {})}
        rt["candidate"] = None
        rt["reports"] = {e["name"]: now for e in spec.get("evals", []) if not e["blocks"] or cand["_proven"]}

    def _reports(self, ns, n, spec, rt):
        for e in spec.get("evals", []):
            at = rt["reports"].get(e["name"])
            if at is not None and rt["current"]:
                done = self.now() >= at + REPORT
                self._result(rt, e, rt["current"]["number"], "Passed" if done else "Running", 92.0 if not e["blocks"] else 100.0)
                if done:
                    del rt["reports"][e["name"]]
        rt["evals"] = {k: v for k, v in rt["evals"].items() if k in {e["name"] for e in spec.get("evals", [])}}

    def _result(self, rt, e, number, state, rate):
        r = {"name": e["name"], "revision": number, "source": "0c1d2e3f", "state": state}
        if state in ("Passed", "Failed"):
            r.update(passRate=rate, finishedAt=iso(self.now()), failed=["refund-after-40-days", "another-customers-order"] if state == "Failed" else [])
        rt["evals"][e["name"]] = r

    def _others(self):
        agents = [o["doc"]["spec"] for _, o in self.of("Agent")]
        for (_, ns, n), o in self.of("Tool"):
            wrong = self.found(ns, "Tool", n)
            self.write(o, {"Published": (not wrong, "Invalid" if wrong else "Published", "; ".join(wrong))}, found=sorted(o["doc"]["spec"]["operations"]))
        for (_, ns, n), o in self.of("Knowledge"):
            kb, wrong = self.provider(ns, "knowledge"), self.found(ns, "Knowledge", n)
            up = kb not in self.down and not wrong
            self.write(o, {"DatasetReady": (up, "Done" if up else "Failed", "; ".join(wrong) if wrong else "" if up else f"{kb} not answering.")},
                       tool=f"knowledge-{n}", documents=12, sourceRevisions=["4be1c09"], dataset=digest([ns, n]))
        for (_, ns, n), o in self.of("Memory"):
            store, wrong = self.provider(ns, "memory"), self.found(ns, "Memory", n)
            up = store not in self.down and not wrong
            self.write(o, {"StoreReady": (up, "Done" if up else "Failed", "; ".join(wrong) if wrong else "" if up else f"{store} not answering.")},
                       tool=f"memory-{n}", users=3, entries=14)
        for (_, _, n), o in self.of("EgressProfile"):
            self.write(o, {}, usedBy=sum(n in a.get("egress", []) for a in agents))
        for (_, ns, n), o in self.of("Eval"):
            wrong = self.found(ns, "Eval", n)
            self.write(o, {"Granted": (not wrong, "Invalid" if wrong else "Granted", "; ".join(wrong))}, source="0c1d2e3f",
                       usedBy=sum(n == e["name"] for k, a in self.of("Agent") if k[1] == ns for e in a["doc"]["spec"].get("evals", [])))
        for (_, ns, n), o in self.of("Loop"):
            wrong = self.found(ns, "Loop", n)
            stages = [h for s in o["doc"]["spec"]["stages"] for h in self.holds(ns, "agent", s["agent"])]
            self.write(o, {"Granted": (not wrong, "Invalid" if wrong else "Granted", "; ".join(wrong))}, missing=wrong, heldBy=sorted(set(self.holds(ns, "loop", n) + stages)))
        for _, o in self.of("Hold"):
            o["status"] or self.write(o, {}, since=iso(self.now()), sandboxes=1)
