"""Reads what an Org's agents did from its Langfuse project (server v4), and, for the demo, sends it there as agents would.

What an agent's spans need, for the console to show them (the names are OpenTelemetry's unless they start with `loopstrata.`):

- every span: the resource's `service.name`, the Agent's name, and `service.version`, its revision
- one root span for each request or run, named `invoke_agent <agent>`, with `gen_ai.conversation.id`, and `loopstrata.role`,
  the role of who asked, or `loopstrata.trigger`, what started it when nobody did
- `chat <model>` and `execute_tool <tool>` for the steps, and `approval <tool>` for the time a person took to approve
- `error.type`: `refused` for what a gateway didn't allow, `stopped` for what a Hold cut off. Anything else failed

Agents write their traces themselves, so they say what an agent reports, not what it was allowed: that's the gateways' to log.
"""
import base64
import calendar
import hashlib
import json
import re
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

DAYS = 7                       # how far back a list looks: Langfuse asks for a bound
UNFINISHED = 3600              # a root span is sent when it ends, so steps newer than this without one may still be running
QUIET = 900                    # and after this long without a new step, nobody is working on it any more
PAGES = 5                      # of 1000 steps, for one list or trace
KEPT = 3                       # seconds an answer is used again: pages ask every 1.5 s
LONGEST = 20_000               # characters of an input or output shown
MOST = 32 * 1024 * 1024        # bytes of one answer
REFUSED = {"refused", "permission_denied", "401", "403"}
STOPPED = {"stopped", "cancelled"}
AGENT = "resourceAttributes.service.name"
HIDDEN = {"refused": "A step was refused.", "failed": "A step failed.", "stopped": "The agent was stopped before this finished."}
GONE = "Nothing more was recorded. The agent may have crashed, or its traces didn't arrive."


class Unreadable(Exception):
    """Langfuse didn't give an answer. `why`: down, denied (it doesn't take the key) or old (before v4)."""

    def __init__(self, why):
        super().__init__(why)
        self.why = why


class Straight(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_):
        return None            # the key goes to the address in the settings and nowhere else


def when(iso):
    """Seconds, from the times Langfuse gives: 2026-12-13T13:39:43.983Z."""
    return calendar.timegm(time.strptime(iso[:19], "%Y-%m-%dT%H:%M:%S")) + float("0" + (re.match(r"\.\d+", iso[19:]) or [""])[0] or 0)


def stamp(t):
    return time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(t)) + f".{int(t % 1 * 1000):03}Z"


def cut(text):
    return text if len(text) <= LONGEST else f"{text[:LONGEST]}\n… ({len(text) - LONGEST:,} more characters in Langfuse)"


def words(x):
    """The text in one message, whatever framework wrote it."""
    if isinstance(x, str):
        return x
    if isinstance(x, list):
        return "\n".join(filter(None, map(words, x)))
    if isinstance(x, dict):
        for k in ("parts", "content", "text"):
            if x.get(k):
                return words(x[k])
        return json.dumps(x, ensure_ascii=False)
    return "" if x is None else str(x)


def plain(raw, last=None):
    """An input or output as text. Of a list of messages: the last one by `last`, or all of them."""
    if not raw:
        return ""
    try:
        x = json.loads(raw) if isinstance(raw, str) else raw
    except ValueError:
        return cut(raw)
    if isinstance(x, dict) and isinstance(x.get("messages"), list):
        x = x["messages"]
    if isinstance(x, list) and x and all(isinstance(m, dict) and "role" in m for m in x):
        if last or len(x) == 1:
            return cut(words(next((m for m in reversed(x) if m["role"] == last), x[-1])))
        return cut("\n\n".join(f"{m['role']}: {words(m)}" for m in x))
    if isinstance(x, dict) and not any(k in x for k in ("parts", "content", "text")) or isinstance(x, list):
        return cut(json.dumps(x, ensure_ascii=False))
    return cut(words(x))


class Langfuse:
    """One project of one Langfuse. `keys` has a `public-key` and a `secret-key` that can read, so not those of the driver's Secret."""

    def __init__(self, url, keys):
        at = urllib.parse.urlsplit(url)
        if at.scheme != "https" and not (at.scheme == "http" and ((at.hostname or "") in ("127.0.0.1", "localhost", "::1") or (at.hostname or "").endswith((".svc", ".svc.cluster.local")))):
            raise ValueError(f"{url}: keys are sent only over https, to this machine, or to a Service in the same cluster.")
        self.url = url.rstrip("/")
        self._auth = "Basic " + base64.b64encode(f"{keys['public-key']}:{keys['secret-key']}".encode()).decode()
        self._open = urllib.request.build_opener(Straight).open
        self._kept, self._project = {}, None

    def __repr__(self):
        return f"Langfuse({self.url})"         # never its keys

    def call(self, path, body=None, headers={}, timeout=8):
        r = urllib.request.Request(self.url + path, data=None if body is None else json.dumps(body).encode(), headers={"Authorization": self._auth, "Content-Type": "application/json", **headers})
        try:
            with self._open(r, timeout=timeout) as x:
                return json.loads(x.read(MOST))
        except urllib.error.HTTPError as e:
            e.close()
            raise Unreadable({401: "denied", 403: "denied", 404: "old"}.get(e.code, "down")) from None
        except (OSError, ValueError):
            raise Unreadable("down") from None

    def steps(self, where=(), pages=1, **q):
        """Observations, newest first, and whether there are more."""
        out, cursor = [], None
        q = {"limit": 1000, "fields": "basic,metadata,model,usage", **q, **({"filter": json.dumps(list(where))} if where else {})}
        for _ in range(pages):
            d = self.call("/api/public/v2/observations?" + urllib.parse.urlencode({**q, **({"cursor": cursor} if cursor else {})}))
            out += d["data"]
            cursor = d.get("meta", {}).get("cursor")
            if not cursor:
                break
        return out, bool(cursor)

    def again(self, what, f):
        """An answer from a moment ago, or a new one."""
        had = self._kept.get(what)
        if had and time.monotonic() - had[0] < KEPT:
            return had[1]
        for k in [k for k, v in list(self._kept.items()) if time.monotonic() - v[0] >= KEPT]:
            self._kept.pop(k, None)
        got = f()
        self._kept[what] = (time.monotonic(), got)
        return got

    def page(self, id):
        """Where Langfuse shows a trace itself."""
        if not self._project:
            self._project = self.call("/api/public/projects")["data"][0]["id"]
        return f"{self.url}/project/{urllib.parse.quote(self._project, safe='')}/traces/{id}"

    # --- what the console asks ---

    def recent(self, agent, reads, now, about, limit=100):
        """The newest traces, of one agent or all, and whether there are older ones. Doesn't even ask for what was said if the person may not read it."""
        return self.again((agent, reads, limit), lambda: self._recent(agent, reads, now, about, limit))

    def _recent(self, agent, reads, now, about, limit):
        mine = [{"type": "stringObject", "column": "metadata", "key": AGENT, "operator": "=", "value": agent}] if agent else []
        said = {"fields": "basic,metadata,io"} if reads else {"fields": "basic,metadata"}
        roots, more = self.steps(mine, isRootObservation="true", fromStartTime=stamp(now - DAYS * 86400), limit=limit, **said)
        groups = {r["traceId"]: [r] for r in roots}
        late, _ = self.steps(mine, isRootObservation="false", fromStartTime=stamp(now - UNFINISHED))
        open_ = {s["traceId"] for s in late} - groups.keys()
        if open_:              # some are only older than the list reaches
            done, _ = self.steps([self.of(open_)], isRootObservation="true", fields="basic")
            open_ -= {r["traceId"] for r in done}
        if roots:
            for s in self.steps([self.of(groups)], PAGES, isRootObservation="false", fromStartTime=stamp(now - (DAYS + 1) * 86400))[0]:
                groups[s["traceId"]].append(s)
        for s in late:
            if s["traceId"] in open_:
                groups.setdefault(s["traceId"], []).append(s)
        found = [self.build(id, g, reads, now, about) for id, g in groups.items()]
        return sorted(found, key=lambda t: -t["at"])[:limit], more

    def find(self, id, reads, now, about):
        """One trace with its steps and the rest of its conversation, or None."""
        return self.again((id, reads), lambda: self._find(id, reads, now, about))

    def _find(self, id, reads, now, about):
        if not re.fullmatch("[0-9a-f]{32}", id):
            return None
        steps, more = self.steps(pages=PAGES, traceId=id, fields="basic,metadata,model,usage" + (",io" if reads else ""))
        if not steps:
            return None
        t = self.build(id, steps, reads, now, about)
        t["cut"] = more
        if reads:
            t["link"] = self.page(id)
        others = []
        if t["session"]:
            roots, _ = self.steps(sessionId=t["session"], isRootObservation="true", limit=50, fields="basic,metadata" + (",io" if reads else ""))
            groups = {r["traceId"]: [r] for r in roots}
            if groups:
                for s in self.steps([self.of(groups)], PAGES, isRootObservation="false")[0]:
                    groups[s["traceId"]].append(s)
            others = sorted((self.build(i, g, reads, now, about) for i, g in groups.items()), key=lambda x: x["at"])
        return t, [x for x in others if x["agent"] == t["agent"]]

    @staticmethod
    def of(ids):
        return {"type": "stringOptions", "column": "traceId", "operator": "any of", "value": sorted(ids)}

    # --- from Langfuse's steps to a trace ---

    def build(self, id, steps, reads, now, about):
        """A trace as traces.py makes them. `about` is what the resources say of the Org's tools and models."""
        steps = sorted(steps, key=lambda s: (s["startTime"], s.get("parentObservationId") is not None))
        root = next((s for s in steps if s.get("isRootObservation")), None)
        rest, at = [s for s in steps if s is not root], when((root or steps[0])["startTime"])
        info = lambda s, k: (s.get("metadata") or {}).get(k)
        role, trigger = (info(root, f"attributes.loopstrata.{k}") for k in ("role", "trigger")) if root else (None, None)
        last = max(when(s["endTime"] or s["startTime"]) for s in steps)
        running = not root and now - last < QUIET
        spans = [x for x in (self.step(s, at, reads, about) for s in rest) if x]
        before = None
        for s in (s for s in spans if s["kind"] == "model"):
            s["fallback"] = bool(before and before["state"] in ("failed", "refused") and before["model"] != s["model"])
            before = s
        ended = self.ended(root) if root else ("running" if running else "stopped")
        return {"id": id, "org": about["org"], "agent": str(info(root or steps[0], AGENT) or info(root or steps[0], "attributes.gen_ai.agent.name") or (root or steps[0]).get("name")), "revision": info(root or steps[0], "resourceAttributes.service.version"),
                "at": at, "took": None if running else round(last - at, 3), "length": round(max((now if running else last) - at, .001), 3), "role": role, "by": role or trigger, "session": root and root.get("sessionId") or None,
                "state": "failed" if ended == "refused" else "issue" if ended == "ok" and any(s["state"] != "ok" for s in spans) else ended, "why": "" if root or running else GONE,
                "spans": spans, "others": len(rest) - len(spans), "cut": False, "question": plain(root.get("input"), "user") if root and reads else None if not reads else "", "answer": plain(root.get("output"), "assistant") if root and reads else ""}

    @staticmethod
    def ended(s):
        if s.get("level") != "ERROR":
            return "ok"
        kind = str((s.get("metadata") or {}).get("attributes.error.type", "")).lower()
        return "refused" if kind in REFUSED else "stopped" if kind in STOPPED else "failed"

    def step(self, s, at, reads, about):
        """One step in the console's words, or None for a span that's neither a step nor an error."""
        meta, name, state = s.get("metadata") or {}, s.get("name") or "", self.ended(s)
        did = meta.get("attributes.gen_ai.operation.name")
        kind = "approval" if name.startswith("approval ") else "model" if s["type"] in ("GENERATION", "EMBEDDING") else "tool" if s["type"] in ("TOOL", "RETRIEVER") or did == "execute_tool" else "other"
        if kind == "other" and state == "ok" and s["type"] != "AGENT":
            return None
        start, shown = when(s["startTime"]), plain if kind in ("model", "other") else lambda raw, _=None: cut(raw if isinstance(raw, str) else json.dumps(raw, ensure_ascii=False)) if raw else ""     # a tool's data as it is
        out = {"kind": kind, "name": name, "start": round(max(0, start - at), 3), "took": round(max(0, when(s["endTime"]) - start), 3) if s.get("endTime") else None, "state": state,
               "detail": (s.get("statusMessage") or "") if reads else HIDDEN.get(state, ""), "input": shown(s.get("input"), "user") if reads else "", "output": shown(s.get("output")) if reads else "", "tokens": None}
        if out["took"] is None:
            out["state"] = "running"
        if kind == "model":
            model = s.get("model") or meta.get("attributes.gen_ai.request.model") or name.removeprefix("chat ")
            out.update(model=model, through=about["models_through"], provider=meta.get("attributes.gen_ai.provider.name") or about["models"].get(model))
            if s.get("totalUsage"):
                out["tokens"] = {"in": s.get("inputUsage") or 0, "out": s.get("outputUsage") or 0}
        elif kind in ("tool", "approval"):
            tool = str(meta.get("attributes.gen_ai.tool.name") or re.sub("^(execute_tool|approval) ", "", name))
            acts_as, effect = about["tools"].get(tool, (None, None))
            out.update(tool=tool, **({"through": about["tools_through"], "effect": effect, "actsAs": acts_as} if kind == "tool" else {}))
        return out


# --- the demo: sending made-up traces as agents would ---

def attributes(d):
    return [{"key": k, "value": {"intValue": str(v)} if isinstance(v, int) else {"stringValue": str(v)}} for k, v in d.items() if v not in (None, "")]


def message(role, text):
    return json.dumps([{"role": role, "parts": [{"type": "text", "content": text}]}], ensure_ascii=False) if text else ""


def spans_of(t, now, sent):
    """A made-up trace's spans that have ended and weren't sent, as OpenTelemetry. Remembers them in `sent`."""
    root, done, out = t["id"][:16], now >= t["at"] + t["took"], []

    def span(id, name, start, took, parent, error, why, attrs):
        ns = lambda x: str(int((t["at"] + x) * 1e6) * 1000)
        out.append({"traceId": t["id"], "spanId": id, **({"parentSpanId": parent} if parent else {}), "name": name, "kind": 1, "startTimeUnixNano": ns(start), "endTimeUnixNano": ns(start + took),
                    "attributes": attributes({**attrs, "error.type": error}), **({"status": {"code": 2, "message": why}} if error else {})})

    for i, s in enumerate(t["spans"]):
        if i in sent or t["at"] + s["start"] + s["took"] > now:
            continue
        sent.add(i)
        chat = s["kind"] == "model"
        attrs = {"gen_ai.operation.name": "chat", "gen_ai.request.model": s["model"], "gen_ai.provider.name": s["provider"], "gen_ai.input.messages": message("user", s["input"]), "gen_ai.output.messages": message("assistant", s["output"]),
                 **({"gen_ai.usage.input_tokens": s["tokens"]["in"], "gen_ai.usage.output_tokens": s["tokens"]["out"]} if s["tokens"] else {})} if chat else \
            {"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": s["tool"], "gen_ai.tool.call.arguments": s["input"], "gen_ai.tool.call.result": s["output"]} if s["kind"] == "tool" else {"langfuse.observation.input": s["input"]}
        span(hashlib.sha256(f"{t['id']}/{i}".encode()).hexdigest()[:16], s["name"], s["start"], s["took"], root, s["state"] if s["state"] != "ok" else None, s["detail"], attrs)
    if done and "root" not in sent:
        sent.add("root")
        span(root, f"invoke_agent {t['agent']}", 0, t["took"], None, t["state"] if t["state"] in ("failed", "stopped") else None, "The agent was stopped." if t["state"] == "stopped" else "It couldn't answer.",
             {"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": t["agent"], "gen_ai.conversation.id": t["session"], "loopstrata.role": t["role"], "loopstrata.trigger": None if t["role"] else t["by"],
              "gen_ai.input.messages": message("user", t["question"]), "gen_ai.output.messages": message("assistant", t["answer"])})
    return out and {"resource": {"attributes": attributes({"service.name": t["agent"], "service.version": str(t["revision"])})}, "scopeSpans": [{"scope": {"name": "loopstrata-demo"}, "spans": out}]}


class Sender(threading.Thread):
    """Sends the simulation's traces to the Orgs' projects while it runs. Nothing asks for a page, so it keeps the simulation going too."""

    def __init__(self, console):
        super().__init__(daemon=True)
        self.console, self.seen, self.sent = console, None, {}

    def due(self):
        """What to send now, by Org. Called with the console's lock held."""
        sim, now = self.console.cluster, self.console.cluster.now()
        if self.seen is not sim:           # a new start: its past is sent once, into a project that has none
            has = {ns for ns, store in self.console.stores.items() if store.steps(isRootObservation="true", fromStartTime=stamp(now - 86400), toStartTime=stamp(now - 3600), limit=1, fields="basic")[0]}
            self.seen, self.sent = sim, {}
            for ns in has:
                self.sent.update({t["id"]: {"root", *range(len(t["spans"]))} for (o, _), ts in sim.traces.kept.items() if o == ns for t in ts if t["at"] + t["took"] <= now})
        out, live = {}, set()
        for (ns, _), ts in sim.traces.kept.items():
            for t in ts if ns in self.console.stores else ():
                live.add(t["id"])
                r = spans_of(t, now, self.sent.setdefault(t["id"], set()))
                if r:
                    out.setdefault(ns, []).append(r)
        self.sent = {k: v for k, v in self.sent.items() if k in live}
        return out

    def once(self):
        with self.console.lock:
            self.console.cluster.reconcile()
            due = self.due()
        for ns, spans in due.items():
            for i in range(0, len(spans), 50):
                self.console.stores[ns].call("/api/public/otel/v1/traces", {"resourceSpans": spans[i:i + 50]}, {"x-langfuse-ingestion-version": "4"}, timeout=30)

    def run(self):
        while True:
            try:
                self.once()
            except Unreadable as e:
                if e.why != getattr(self, "said", None):
                    print(f"  Sending the demo's traces failed ({e.why}); those are lost, as an agent's would be.", flush=True)
                self.said = e.why
            time.sleep(1)
