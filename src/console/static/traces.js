// What agents did: the list of requests and runs, and one of them step by step. Read from the trace store, never copied.
import { ago, api, ctx, effectTag, h, head, orgName, plural, said, state, table, to, toAgent, toOrg, toResource } from "./ui.js";

const STATES = { ok: ["live", "Done"], issue: ["degraded", "Done, with a hitch"], failed: ["failing", "Failed"], stopped: ["stopped", "Stopped midway"], running: ["releasing", "Running now"] };
const STEP = { ok: "live", running: "releasing", refused: "degraded", failed: "failing", stopped: "stopped" };
const bad = (t) => ["failed", "stopped"].includes(t.state);
const long = (s) => s === null ? "…" : s < 1 ? `${Math.round(s * 1000)} ms` : s < 60 ? `${s.toFixed(1)} s` : `${Math.floor(s / 60)} min ${Math.round(s % 60)} s`;
const number = (n) => n.toLocaleString("en");
const version = (t) => t.revision ? ` v${t.revision}` : "";
const asked = (t) => !t.by ? (t.state === "running" ? "A request in progress" : "Nobody says who asked") : t.person ? `Asked by ${t.by}` : t.by === "On its schedule" ? "Started by its schedule" : `Started by ${t.by}`;
const since = (t) => t.by ? `${asked(t)}, ${ago(t.at)}` : `Started ${ago(t.at)}`;
const toTrace = (t) => toOrg(t.org, "traces", t.id);
const calls = (t) => said([plural(t.calls.model, "model call"), ...(t.calls.tool ? [plural(t.calls.tool, "tool call")] : [])]);

const list = (traces, one, empty, id = "traces") => table(["Request", ...(one ? [] : ["Agent"]), "What happened", "Took"], traces.map((t) => [
  h("div", {}, h("a", { href: toTrace(t) }, t.question || asked(t)), h("div", { cls: "small quiet" }, t.question ? since(t) : ago(t.at))),
  ...(one ? [] : [h("div", {}, t.gone ? t.agent : h("a", { href: toAgent(t, "traces") }, t.agent), h("div", { cls: "small quiet" }, [version(t).trim(), !ctx.org && orgName(t.org), t.gone && "no longer here"].filter(Boolean).join(", ")))]),
  h("div", {}, state(...STATES[t.state]), h("div", { cls: "small quiet" }, t.why || calls(t))), long(t.took)]), empty, id);

// Why an Org's traces can't be shown, if they can't.
const missing = (stores, many) => h("div", { cls: "stack filters" }, Object.values(Object.groupBy(stores.filter((s) => s.why), (s) => `${s.why} ${s.driver}`)).map(([s, ...same]) => h("div", { cls: `note ${s.why === "down" ? "bad" : "warn"}` }, h("div", {}, h("strong", {}, { none: "Nothing records what agents do", unreadable: `${s.driver} can't be read from here`, down: `${s.driver} isn't answering`, denied: `${s.driver} doesn't accept the console's key`, old: `${s.driver} is too old to be read`, nokey: `The console has no key for ${s.driver}` }[s.why] + (many ? ` (${said([s, ...same].map((x) => orgName(x.org)))}).` : ".")),
  h("p", {}, { none: "Give the Org a trace store, in its field traces, and every request from then on is shown here.", unreadable: "Agents send their traces there. Open it to see them.", down: "Agents keep working, but what they do meanwhile may not be recorded.", denied: "Check its credential with a Platform admin. Agents send with a key of their own, so what they do may still be recorded.", old: "The console reads Langfuse 4 and newer.", nokey: "Agents send their traces there, and it may hold many. Open it to see them, or start the console with a key that can read." }[s.why])), h("div", { cls: "row" }, [s, ...same].map((x) => h("a", { cls: "button", href: toResource({ kind: "Org", org: null, name: x.org }) }, same.length ? `See ${orgName(x.org)}` : "See the Org"))))));
const unseen = (d) => d.stores.length > 0 && d.stores.every((s) => s.why);      // then "no requests yet" would be a guess
const hidden = (d) => d.traces.some((t) => t.question === null) && h("p", { cls: "small quiet" }, "What people asked is hidden: only the agent's team and the security owner may read it.");

let query = "";
export async function traces(only = "") {
  const d = await api(`/traces${ctx.org ? `?org=${encodeURIComponent(ctx.org)}` : ""}`), rows = h("div", { cls: "fill dense" });
  const is = { "": () => true, failed: bad, hitch: (t) => t.state === "issue" };
  if (!Object.hasOwn(is, only)) throw Object.assign(new Error("There's no such page."), { status: 404 });
  const draw = () => rows.replaceChildren(list(d.traces.filter((t) => is[only](t) && `${t.agent} ${t.question || ""} ${t.by} ${t.why}`.toLowerCase().includes(query.toLowerCase())), false,
    d.traces.length ? "None match. Clear the search, or choose All." : "No requests yet. They appear here as soon as someone uses an agent.", `traces ${query}`));
  draw();
  return { live: true, fit: true, data: d, view: [...head("Traces", "Every request to an agent and every run, newest first. Open one to see what the agent did, step by step."), missing(d.stores, d.stores.length > 1),
    !unseen(d) && [h("div", { cls: "row filters" }, h("input", { type: "search", value: query, placeholder: "Find by agent, question or role", "aria-label": "Find a trace", id: "find", oninput: (e) => { query = e.target.value; draw(); } }),
      h("nav", { cls: "chips", "aria-label": "Which traces" }, [["", "All"], ["failed", "Failed or stopped"], ["hitch", "With a hitch"]].map(([v, t]) => h("a", { href: v ? to("traces", v) : to("traces"), "aria-current": only === v ? "page" : null }, `${t} (${d.traces.filter(is[v]).length})`)))),
    rows, h("div", { cls: "under" }, d.more !== 0 && h("p", { cls: "small quiet" }, `The newest ${d.traces.length}. The store holds ${d.more === null ? "more" : `${number(d.more)} more`}.`), hidden(d))]] };
}

// An agent's own traces, for its page.
export async function tracesOf(a) {
  const d = await api(`/agents/${a.org}/${a.name}/traces`), s = a.spec.schedule;
  return [missing(d.stores), !unseen(d) && list(d.traces, true, s || a.loops.length ? "No runs yet. It starts by itself when it's due." : "No requests yet. They appear here as soon as someone uses it."), hidden(d)];
}

const said_ = (title, text) => text ? h("div", { cls: "said" }, h("h4", {}, title), h("pre", {}, text)) : null;

function step(s, t) {
  const bar = h("span", { cls: `span ${STEP[s.state]}` }), end = s.took === null ? t.length : s.start + s.took;
  bar.style.left = `${Math.min(99, s.start / t.length * 100)}%`;
  bar.style.width = `${Math.max(.6, (end - s.start) / t.length * 100)}%`;
  const what = s.kind === "model" ? `Asked ${s.model}${s.fallback ? " instead" : ""}` : s.kind === "other" ? (s.state === "ok" ? `Ran ${s.name}` : s.name) : s.kind === "approval" ? `Waited for someone to approve ${s.tool}` : ["ok", "running"].includes(s.state) ? `Used ${s.tool}` : `Tried ${s.tool}`;
  const word = { ok: "", running: "running now", refused: "refused", failed: "failed", stopped: "stopped" }[s.state];
  return h("li", {}, h("details", {}, h("summary", {}, h("span", { cls: "turn", "aria-hidden": "true" }, "›"), h("span", { cls: "what" }, state(STEP[s.state], h("span", {}, what, word && h("span", { cls: "quiet" }, `, ${word}`)))), h("span", { cls: "lane", "aria-hidden": "true" }, bar), h("span", { cls: "long" }, long(s.took))),
    h("div", { cls: "inside" }, s.detail && h("p", {}, s.detail), h("dl", {}, [["Through", s.through], ["Provider", s.provider], ["Effect", s.effect && effectTag(s.effect)], ["Acts as", s.actsAs && (s.actsAs === "user" ? "The person who asked" : "The agent itself")], ["Tokens", s.tokens && `${number(s.tokens.in)} in, ${number(s.tokens.out)} out`],
      ["Began", `${long(s.start)} after the start`], ["In the store", h("code", {}, s.name)]].filter(([, v]) => v).flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])),
    said_(s.kind === "model" ? "It was given" : "Sent", s.input), said_(s.kind === "model" ? "It answered" : "Came back", s.output))));
}

export async function trace(ns, id) {
  const t = await api(`/traces/${ns}/${id}`), done = t.took !== null, refused = t.spans.some((s) => s.state === "refused" && /gateway|granted/.test(s.detail)), failed = t.spans.some((s) => s.state === "failed");
  const note = { issue: "It answered, but not everything went as planned.", failed: "It couldn't answer.", stopped: "Someone stopped the agent before it was done." }[t.state];
  const nth = t.conversation.findIndex((x) => x.id === t.id) + 1;
  return { live: !done || t.conversation.length > 0, fit: true, data: t, view: [
    ...head(t.question || asked(t), null, { trail: [["Traces", to("traces")], [t.agent, toAgent(t, "traces")]], actions: [t.link && h("a", { cls: "button", href: t.link, target: "_blank", rel: "noopener noreferrer", title: "In a new tab. You need an account there." }, "Open in Langfuse ↗"), h("a", { cls: "button", href: toAgent(t) }, "Open the agent")] }),
    h("div", { cls: "row facts" }, state(...STATES[t.state]), h("span", {}, `${t.agent}${version(t)}`), h("span", {}, since(t)), done && h("span", {}, `Took ${long(t.took)}`), t.tokens > 0 && h("span", {}, `${number(t.tokens)} tokens`), nth > 0 && t.conversation.length > 1 && h("span", {}, `Question ${nth} of ${t.conversation.length} in this conversation`)),
    note && h("div", { cls: `note gap ${STATES[t.state][0]}` }, h("div", {}, h("strong", {}, note), t.why && h("p", {}, t.why)), failed ? h("a", { cls: "button", href: to("platform") }, "See the platform") : refused ? h("a", { cls: "button", href: toOrg(ns, "rights") }, "See who may do what") : null),
    h("div", { cls: "split steps fill" }, h("section", { cls: "panel scrolls" }, h("div", { cls: "row between" }, h("h2", {}, "Step by step"), h("span", { cls: "small quiet" }, `${calls(t)}. Open a step for its details.`)),
      h("ol", { cls: "spans" }, h("li", { cls: "axis", "aria-hidden": "true" }, h("span", {}), h("span", {}), h("span", { cls: "marks" }, h("span", {}, "0"), h("span", {}, long(t.length / 2)), h("span", {}, long(t.length))), h("span", {})), t.spans.map((s) => step(s, t))),
      (t.others > 0 || t.cut) && h("p", { cls: "small quiet" }, t.cut ? "It has more steps than are shown here." : `${plural(t.others, "technical detail")} left out${t.link ? ": see Langfuse" : ""}.`)),
    h("div", { cls: "stack scrolls" }, t.reads ? h("section", { cls: "panel" }, h("h2", {}, "The answer"), t.answer ? h("p", { cls: "answer" }, t.answer) : h("p", { cls: "quiet" }, done ? "None: it ended before there was one." : "Not yet.")) : h("div", { cls: "note gap" }, "What was asked, sent and answered is hidden: only the agent's team and the security owner may read it."),
    t.conversation.length > 1 && h("section", { cls: "panel" }, h("h2", {}, "The whole conversation"), h("ol", { cls: "talk" }, t.conversation.map((x) => h("li", {}, state(STATES[x.state][0], x.id === t.id ? h("strong", {}, x.question || asked(x)) : h("a", { href: toTrace(x) }, x.question || asked(x))), h("div", { cls: "small quiet" }, `${ago(x.at)}, took ${long(x.took)}`))))))),
    h("p", { cls: "small quiet under" }, `Read from ${t.store.driver}, as trace `, h("code", {}, t.id), ". The console keeps no copy.")] };
}
