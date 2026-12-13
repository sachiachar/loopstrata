"""A stand-in for the trace store, and for the agents that would fill it.

No agent runs. Each trace is made up, but from what is real in the simulation at that moment: what the agent
needs, the rights the gateways enforce, its fallback, the providers that don't answer and a Hold. So a trace
shows the same refusals and failures the platform would. Questions, data and times are invented.

One request, or one run of a task, is one trace. Its spans carry the names OpenTelemetry's GenAI conventions
give them: `chat <model>` and `execute_tool <tool>`.
"""
import calendar
import hashlib
import random
import re
import time

import references

KEEP = 150                     # traces kept of each agent
HISTORY = 22 * 3600            # how far back the demo's conversations go
EVERY = {"service": (25, 55), "session": (35, 70), "task": (150, 320)}      # seconds between new ones while someone watches
RANK = {"read": 0, "reversible": 1, "irreversible": 2}

# Made-up work for the demo's tools: what is asked, what goes in, what comes out, and the answer. {o} is an order.
WORK = {
    "orders.get_order_status": ("Where is my order {o}?", '{{"order_id": "{o}"}}', '{{"order_id": "{o}", "status": "shipped", "arrives": "Tuesday"}}', "Order {o} has shipped and should arrive on Tuesday."),
    "orders.create_return_label": ("I'd like to send order {o} back.", '{{"order_id": "{o}"}}', '{{"label": "RL-{o}", "valid_days": 14}}', "Here's the label for returning order {o}: RL-{o}. It's valid for 14 days."),
    "orders.issue_refund": ("Please refund order {o}.", '{{"order_id": "{o}"}}', '{{"refund": "RF-{o}", "amount": "49.00 EUR"}}', "Order {o} is refunded: 49.00 EUR."),
    "knowledge-policies.search": ("Can I still return something after 40 days?", '{{"query": "how long returns are accepted"}}', '{{"passages": ["Items may be returned within 30 days of delivery."]}}', "No. Returns are accepted within 30 days of delivery."),
    "code.run": ("In which month did customers return the most?", '{{"code": "returns.groupby(month).size().idxmax()"}}', '{{"output": "November"}}', "November had the most returns."),
    "memory-preferences.recall": ("What did I say about how to reach me?", '{{"query": "contact"}}', '{{"memories": [{{"id": "01jf3v", "title": "Prefers email", "text": "Contact by email, not by phone."}}]}}', "You prefer email, not phone calls."),
    "memory-preferences.remember": ("Please contact me by email from now on.", '{{"title": "Prefers email", "text": "Contact by email, not by phone.", "tags": ["contact"]}}', '{{"id": "01jf3v"}}', "I'll remember that you prefer email."),
    "memory-preferences.forget": ("Forget how I like to be contacted.", '{{"id": "01jf3v"}}', '{{"forgotten": "01jf3v"}}', "Done, I've forgotten it."),
    "refunds.list_refunds": ("List yesterday's refunds.", '{{"since": "yesterday"}}', '{{"refunds": 14, "over_limit": ["RF-{o}"]}}', "Checked 14 refunds. One is outside the policy: RF-{o}, paid after 30 days."),
    "refunds.flag_refund": ("Flag refunds outside the policy.", '{{"refund": "RF-{o}", "rule": "30 days"}}', '{{"flagged": true}}', "Checked 14 refunds and flagged RF-{o}: it was paid after 30 days."),
    "refunds.reverse_refund": ("Reverse the flagged refunds.", '{{"refund": "RF-{o}"}}', '{{"reversed": true}}', "Reversed RF-{o}. Nothing else was flagged."),
}
OTHER = ("Can you help me with this? (made-up question)", '{{"id": "{o}"}}', '{{"ok": true}}', "Done. (made-up answer)")
ALONE = ("Fix the failing test in the checkout page.", "", "", "Fixed: the total was rounded twice. The change is on a branch.")


def seconds(iso):
    return calendar.timegm(time.strptime(iso, "%Y-%m-%dT%H:%M:%SZ"))


def seen(t, now):
    """A made-up trace as a trace store would show it now: as far as it has got."""
    done, spans = now >= t["at"] + t["took"], []
    for s in t["spans"]:
        if t["at"] + s["start"] <= now:
            spans.append(dict(s) if t["at"] + s["start"] + s["took"] <= now else {**s, "took": None, "state": "running", "detail": "", "output": "", "tokens": None})
    return {**t, "spans": spans, "length": t["took"] if done else round(max(now - t["at"], .1), 3), **({} if done else {"took": None, "state": "running", "answer": ""})}


def daily(cron, start, end):
    """When a schedule of the form "minute hour * * *" ran between two times. Others aren't simulated."""
    m = re.fullmatch(r"(\d+) (\d+) \* \* \*", cron or "")
    if not m:
        return []
    first = int(start // 86400) * 86400 + int(m[2]) * 3600 + int(m[1]) * 60
    return [t for t in range(first, int(end) + 1, 86400) if t > start]


class Traces:
    def __init__(self, sim):
        self.sim, self.kept, self.next, self.ran = sim, {}, {}, {}

    # --- who would start what ---

    def unattended(self, ns, name, spec):
        """What starts an agent when nobody asks: (its schedule or Loop, its cron, how long after, its goal)."""
        if spec.get("schedule"):
            return ("On its schedule", spec["schedule"].get("cron"), 0, spec["schedule"]["goal"])
        for (_, lns, loop), o in self.sim.of("Loop"):
            for i, s in enumerate(o["doc"]["spec"]["stages"]):
                if lns == ns and s["agent"] == name:
                    return (f"Loop {loop}", o["doc"]["spec"].get("trigger", {}).get("cron"), i * 600, s["goal"])
        return None

    def history(self):
        """Fills in the past, once, for the demo."""
        now = self.sim.now()
        for (_, ns, n), o in self.sim.of("Agent"):
            spec, rng = o["doc"]["spec"], random.Random(f"{ns}/{n}")
            if self.unattended(ns, n, spec):
                continue              # tick() adds its runs
            t = now - HISTORY
            while t < now - 120:
                self.turns(ns, n, o, t, rng.choice((1, 2, 3)) if spec["archetype"] == "session" else 1)
                t += rng.uniform(1500, 5400) * (3 if spec["archetype"] == "task" else 1)

    def tick(self):
        """What starts now. Time may have jumped, so at most one per agent, but every run on a schedule."""
        now = self.sim.now()
        for (_, ns, n), o in self.sim.of("Agent"):
            k, spec = (ns, n), o["doc"]["spec"]
            rt = self.sim.agents.get(k)
            if self.sim.holds(ns, "agent", n):
                self.cut(k, now)
                self.next.pop(k, None)
                self.ran[k] = now
                continue
            if not rt or not rt["current"]:
                continue
            alone = self.unattended(ns, n, spec)
            if alone:
                for t in daily(alone[1], self.ran.get(k, rt["born"]) - alone[2], now - alone[2]):
                    self.turns(ns, n, o, t + alone[2])
                self.ran[k] = now
            elif k not in self.next:
                self.next[k] = now + random.uniform(4, 15)
            elif now >= self.next[k]:
                self.turns(ns, n, o, now)
                self.next[k] = now + random.uniform(*EVERY[spec["archetype"]])
        for k in [k for k in self.kept if ("Agent", *k) not in self.sim.objects]:
            self.kept.pop(k), self.next.pop(k, None), self.ran.pop(k, None)

    def cut(self, k, now):
        """A Hold ends what is running."""
        for t in self.kept.get(k, []):
            if t["at"] <= now < t["at"] + t["took"]:
                t["took"] = round(now - t["at"], 3)
                t["spans"] = [s for s in t["spans"] if s["start"] <= t["took"]]
                for s in t["spans"]:
                    if s["start"] + s["took"] > t["took"]:
                        s.update(took=round(t["took"] - s["start"], 3), state="stopped", detail="The agent was stopped before this finished.", output="", tokens=None)
                t.update(state="stopped", answer="")

    # --- one request ---

    def turns(self, ns, n, o, at, count=1):
        """A conversation of `count` requests, or the next request of one that's still going."""
        mine = self.kept.setdefault((ns, n), [])
        session = None
        if o["doc"]["spec"]["archetype"] == "session":
            last = mine[-1] if mine else None
            same = [t for t in mine if last and t["session"] == last["session"]]
            session = last["session"] if count == 1 and last and len(same) < 4 and at - last["at"] < 600 else hashlib.sha256(f"{ns}/{n}/s{at}".encode()).hexdigest()[:12]
        for _ in range(count):
            t = self.one(ns, n, o, at, session, mine[-1] if mine and session and mine[-1]["session"] == session else None)
            if not t:
                return
            mine.append(t)
            at += t["took"] + 25
        del mine[:-KEEP]

    def revision(self, ns, n, at):
        r = self.sim.agents[(ns, n)]
        return next((v["number"] for v in [r["current"], *r["history"]] if v and v.get("since") and seconds(v["since"]) <= at), r["current"]["number"])

    def one(self, ns, n, o, at, session, before):
        sim, spec = self.sim, o["doc"]["spec"]
        rng = random.Random(f"{ns}/{n}/{at}")
        policy = sim.live.get(ns, {}).get("spec", {})
        about = references.operations([x["doc"] for k, x in sim.objects.items() if k[1] == ns])
        rights, grant = sim.rights(ns, n, policy), policy.get("agents", {}).get(n)
        store, alone = sim.provider(ns, "traces"), self.unattended(ns, n, spec)
        roles = [] if grant is None else grant.get("roles", sim.objects.get(("Org", None, ns), {"doc": {"spec": {"roles": []}}})["doc"]["spec"]["roles"])
        if not store or store in sim.down or (not alone and (not roles or sim.provider(ns, "identity") in sim.down)):
            return None                     # nowhere to send it, or nobody can ask
        role = None if alone else before["role"] if before and before["role"] in roles else rng.choice(roles)

        def refusal(op):
            """Why the tool gateway would refuse a call, in the order it checks."""
            acts_as, _ = about.get((ns, op), (None, None))
            if acts_as is None:
                return f"No Tool publishes {op}."
            if op not in rights["tools"]:
                return f"{n} isn't granted {op}."
            if alone:
                return "" if acts_as == "agent" else f"{op} acts for the user who asks, and nobody asked."
            return "" if role in policy.get("roles", {}).get(op, []) else f"The role {role} may not use {op}."

        spans, clock = [], [round(rng.uniform(.05, .2), 3)]

        def span(kind, name, took, state="ok", detail="", **more):
            s = {"kind": kind, "name": name, "start": round(clock[0], 3), "took": round(took, 3), "state": state, "detail": detail, "input": "", "output": "", "tokens": None, **more}
            spans.append(s)
            clock[0] += s["took"] + rng.uniform(.01, .05)
            return s

        order, slow, size = str(rng.randint(8100, 8999)), 5 if spec["archetype"] == "task" else 1, [rng.randint(500, 900)]
        models, gateway, fallback = spec.get("needs", {}).get("models", []), sim.provider(ns, "models"), spec.get("fallback", {})

        def ask(prompt, answer):
            """Calls the model, and its fallback if that fails. Says whether one answered."""
            tried = []
            for m in [models[0], fallback.get(models[0])] if models else []:
                if not m or m in tried:
                    continue
                tried.append(m)
                x = sim.objects.get(("Model", None, m))
                provider = x and x["doc"]["spec"]["provider"]
                facts = {"through": gateway, "provider": provider, "model": m, "fallback": len(tried) > 1}
                wrong = f"{gateway} isn't answering." if gateway in sim.down else f"{n} isn't granted {m}." if m not in rights["models"] else f"There's no Model {m}." if not x else f"{provider} isn't answering." if provider in sim.down else ""
                if wrong:
                    span("model", f"chat {m}", rng.uniform(1.5, 3) if "answering" in wrong else .04, "refused" if "granted" in wrong else "failed", wrong, input=prompt, **facts)
                    continue
                out = rng.randint(40, 220) * slow
                span("model", f"chat {m}", rng.uniform(.6, 1.8) * slow, tokens={"in": size[0], "out": out}, input=prompt, output=answer, **facts)
                size[0] += out + rng.randint(80, 300)
                return True
            return False

        tools = sorted(spec.get("needs", {}).get("tools", []), key=lambda op: RANK.get(about.get((ns, op), ("", "read"))[1], 0))
        allowed, denied = [op for op in tools if not refusal(op)], [op for op in tools if refusal(op)]
        if alone:
            plan = tools
        else:
            top = rng.choice(denied if denied and (not allowed or rng.random() < .15) else allowed) if tools else None
            plan = [op for op in ("orders.get_order_status",) if top in ("orders.create_return_label", "orders.issue_refund") and op in allowed] + ([top] if top else [])
        question, _, _, answer = [x.format(o=order) for x in (WORK.get(plan[-1], OTHER) if plan else ALONE)]
        if alone:             # a report on its own work, not on the rules it looked up
            done = [op for op in plan if not op.startswith(tuple(references.PUBLISHES.values()))]
            question, answer = alone[3], WORK.get(done[-1], OTHER)[3].format(o=order) if done else answer
        state, lost = "ok", ""
        said = question
        for op in plan:
            _, data, result, _ = [x.format(o=order) for x in WORK.get(op, OTHER)]
            if not ask(said, f"Use {op} with {data}"):
                state = "failed"
                break
            acts_as, effect = about.get((ns, op), (None, None))
            x = sim.objects.get(("Tool", ns, op.split(".")[0]))
            backend = next(k.lower() for k, prefix in references.PUBLISHES.items() if op.startswith(prefix)) if not x else "code" if "codeSandbox" in x["doc"]["spec"]["backend"] else None
            behind, via = backend and sim.provider(ns, backend), sim.provider(ns, "tools")
            if backend == "code" and x["doc"]["spec"]["backend"]["codeSandbox"].get("route") == "direct":
                via = behind      # it checks the rights itself
            facts = {"through": via, "provider": behind, "tool": op, "effect": effect, "actsAs": acts_as, "input": data}
            why = refusal(op)
            by = policy.get("approvals", {}).get(op, {}).get("by") if alone and effect == "irreversible" and not why else None
            if via in sim.down or behind in sim.down:
                span("tool", f"execute_tool {op}", rng.uniform(2, 4), "failed", f"{via if via in sim.down else behind} isn't answering.", **facts)
                lost = f"I can't reach {op.split('.')[0]} right now. Please try again later."
            elif why:
                span("tool", f"execute_tool {op}", .03, "refused", f"{'The code sandbox' if via == behind else 'The gateway'} refused it. {why}", **facts)
                lost = "I'm not allowed to do that for you."
            else:
                if by:
                    span("approval", f"approval {op}", rng.uniform(40, 90), detail=f"It can't be undone and nobody asked for it, so someone with the role {' or '.join(by)} had to approve it. They did.", tool=op, input=data)
                if acts_as == "user" and op.startswith("orders.") and rng.random() < .1:
                    span("tool", f"execute_tool {op}", rng.uniform(.08, .3), "refused", "The business API refused it: the data isn't this user's.", **facts)
                    lost = "I can't find that order among yours. Could you check the number?"
                else:
                    span("tool", f"execute_tool {op}", rng.uniform(1, 3) if backend == "code" else rng.uniform(.08, .7), **facts, output=result)
                    said = result
                    continue
            said = spans[-1]["detail"]
            break
        if state == "ok":
            for _ in range(0 if plan else 2):
                ask(said, "(works in its sandbox)")
            if not ask(said, lost or answer):
                state = "failed"
        if state == "ok" and any(s["state"] != "ok" for s in spans):
            state = "issue"
        return {"id": hashlib.sha256(f"{ns}/{n}/{at}".encode()).hexdigest()[:32], "org": ns, "agent": n, "revision": self.revision(ns, n, at), "at": at, "took": round(clock[0] + .05, 3),
                "state": state, "role": role, "by": alone[0] if alone else role, "session": session, "spans": spans, "question": question, "answer": "" if state == "failed" else lost or answer}
