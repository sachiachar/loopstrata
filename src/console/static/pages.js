// The console's pages. Each is a function from its address to what's on the page; the API decides everything else.
import { action, ago, api, ask, asPerson, ctx, diff, effects, effectTag, go, h, head, orgName, plural, problems, said, state, table, to, toAgent, toChange, toOrg, toResource } from "./ui.js";
import { agentForm, yamlForm } from "./form.js";
import { orgCards, orgMap } from "./map.js";
import { stepList } from "./setup.js";
import { tracesOf } from "./traces.js";

const WORK = { service: "Answers questions", session: "Keeps a conversation", task: "Does a job" };
const hasRole = (role) => ctx.me.roles.some((r) => r.role === role);
const ceilings = (b, currency) => [b.modelTokensPerDay && `${b.modelTokensPerDay.toLocaleString("en")} model tokens a day`, b.costPerMonth && `${b.costPerMonth.toLocaleString("en")} ${currency} a month`].filter(Boolean);

// --- the overview ---

const STATES = [["live", "Live or ready"], ["releasing", "Releasing"], ["degraded", "On a fallback"], ["waiting", "Waiting"], ["stopped", "Stopped"], ["failing", "Failing"]];
const tile = (label, value, text, href, cls = "") => h("a", { cls: `tile ${cls}`, href }, h("span", { cls: "label" }, label), h("strong", {}, value), h("span", { cls: "small" }, text));
const feed = (events) => events.length ? h("ol", { cls: "feed" }, events.map((e) => h("li", { cls: e.kind }, h("div", {}, e.link ? h("a", { href: toResource(e.link) }, e.text) : h("span", { cls: "strong" }, e.text)), e.detail && h("div", { cls: "small" }, e.detail), h("div", { cls: "small quiet" }, ago(e.at))))) : h("p", { cls: "quiet" }, "Nothing has happened yet.");
const scope = () => ctx.org ? `?org=${encodeURIComponent(ctx.org)}` : "";

export async function home(choose) {
  const orgs = ctx.me.orgs, one = ctx.org || (orgs.length === 1 ? orgs[0].name : "");
  const [d, m] = await Promise.all([api(`/home${scope()}`), one ? api(`/map/${one}`) : null]);
  const item = (i, calm) => h("div", { cls: `item ${calm ? "calm" : ""}` }, h("span", { cls: "why" }, i.kind), h("div", {}, h("strong", {}, i.title), i.detail && h("p", {}, i.detail), i.at && h("p", { cls: "small" }, i.by ? `Asked by ${i.by}, ${ago(i.at)}` : `Asked ${ago(i.at)}`)),
    h("a", { cls: "button", href: i.change ? toChange(i.change) : i.agent ? toAgent(i.agent) : i.resource ? toResource(i.resource) : to(i.page) }, i.change && !calm ? "Review" : "See"));
  const list = (title, items, calm) => items.length > 0 && h("section", { cls: "panel" }, h("h2", {}, title), h("div", { cls: "items" }, items.slice(0, calm ? 3 : 5).map((i) => item(i, calm))),
    items.length > (calm ? 3 : 5) && h("details", {}, h("summary", {}, `Show ${items.length - (calm ? 3 : 5)} more`), h("div", { cls: "items" }, items.slice(calm ? 3 : 5).map((i) => item(i, calm)))));
  const states = STATES.filter(([s]) => d.states[s]), bar = h("span", { cls: "health", "aria-hidden": "true" }, states.map(([s]) => h("span", { cls: s, "data-n": String(d.states[s]) })));
  const begun = d.providers > 0, trouble = d.agents - d.live - (d.states.releasing || 0), busy = trouble > 0 || d.now.length > 0 || d.waits.length > 0;
  return { live: true, data: [d, m], needs: d.needs.length, after: (main) => main.querySelectorAll(".health span").forEach((x) => { x.style.flexGrow = x.dataset.n; }), view: [
    ...head("Overview", ctx.org ? `${orgName(ctx.org)}, right now.` : orgs.length ? "Everything you have a role in, right now." : "Nothing is set up yet.", { actions: [one && hasRole("agent-team") && h("a", { cls: "button main", href: toOrg(one, "new") }, "New agent"), begun && d.setup.done && hasRole("platform-admin") && h("a", { cls: "button", href: to("setup", "org") }, "Add an Org")] }),
    begun && h("div", { cls: "tiles" },
      h("a", { cls: "tile wide", href: trouble ? to("agents", "trouble") : to("agents") }, h("span", { cls: "label" }, "Agents"), h("strong", {}, d.agents), d.agents > 0 && bar, h("span", { cls: "row small" }, states.length ? states.map(([s, t]) => state(s, `${d.states[s]} ${t.toLowerCase()}`)) : "None yet")),
      tile("Platform", `${d.providers - d.down.length} of ${d.providers}`, d.down.length ? `${said(d.down)} not answering` : "providers answering", to("platform"), d.down.length ? "bad" : ""),
      !ctx.me.live && tile("Open changes", d.changes, d.needs.some((i) => i.change) ? `${d.needs.filter((i) => i.change).length} for you to decide` : d.changes ? "waiting for someone else" : "nothing to decide", to("changes"), d.needs.some((i) => i.change) ? "warn" : ""),
      tile("Releases, last 7 days", d.releases, d.failed ? `and ${d.failed} that failed` : "none failed", to("activity"), d.failed ? "warn" : "")),
    !d.setup.done && h("section", { cls: "panel" }, h("div", { cls: "row between" }, h("h2", {}, begun ? "Finish setting up" : "Start here"), begun && h("a", { href: to("setup") }, "Open the steps")), begun ? stepList({ ...d.setup, steps: d.setup.steps.filter((s) => s.id === d.setup.next || (s.change && !s.done)) }) : stepList(d.setup)),
    begun && h("div", { cls: "dash" }, h("div", { cls: "stack" }, list("Needs you", d.needs), list("You're waiting for", d.waits, true), list("Happening now", d.now, true), !d.needs.length && d.agents > 0 && h("div", { cls: `note ${busy ? "" : "good"}` }, state(busy ? "" : "ok", busy ? "Nothing needs you right now." : "All is well, and nothing needs you.")),
      m ? orgMap(m) : orgs.length > 1 && orgCards(orgs, d.all, choose)),
    h("section", { cls: "panel" }, h("div", { cls: "row between" }, h("h2", {}, "Recent activity"), h("a", { href: to("activity") }, "See all")), feed(d.activity))),
    begun && h("p", { cls: "small quiet" }, "Use and cost aren't shown, because no driver reports them yet.")] };
}

export async function activity() {
  const d = await api(`/activity${scope()}`);
  return { live: true, data: d, view: [...head("Activity", "What changed, what went live and what was stopped, newest first."), h("section", { cls: "panel" }, feed(d))] };
}

export async function orgs(choose) {
  const d = await api("/orgs"), may = hasRole("platform-admin"), limit = (l, currency) => [l.agents && `${l.agents} agents`, ...ceilings(l, currency), l.perUser?.requestsPerMinute && `${l.perUser.requestsPerMinute} requests a minute per person`].filter(Boolean);
  return { live: true, data: d, view: [...head("Orgs", "Customers or departments. Each has its own agents, tools and rights, kept apart from the others.", { actions: [may && h("a", { cls: "button main", href: to("setup", "org") }, "Add an Org")] }),
    table(["Org", "State", "Agents", "Tools", "Roles", "Limits", "Open"], d.map((o) => [h("div", {}, h("a", { href: toResource({ kind: "Org", name: o.name }) }, o.displayName), h("div", { cls: "small quiet" }, o.name)), state(o.ready === "True" ? "live" : "failing", o.ready === "True" ? "Ready" : o.message || "Not ready"),
      h("div", {}, o.agents || "None yet", o.trouble > 0 && h("div", { cls: "small" }, state("failing", `${o.trouble} in trouble`))), o.tools || "None yet", o.roles.join(", "), limit(o.limits, o.currency).length ? limit(o.limits, o.currency).map((x) => h("div", {}, x)) : h("span", { cls: "quiet" }, "None"),
      h("button", { cls: "button", type: "button", onclick: () => { choose(o.name); go(o.agents || ctx.me.live ? to("home") : to("setup")); } }, o.agents || ctx.me.live ? "See its map" : "Next step")]), "No Orgs yet. Connect the platform first, then add one.")] };
}

// --- agents ---

let query = "";
export async function agents(only = "") {
  const all = (await api("/agents")).filter((a) => !ctx.org || a.org === ctx.org), org = ctx.org || ctx.me.orgs[0]?.name;
  const trouble = (a) => !["live", "releasing"].includes(a.explain.state);
  const rows = h("div");
  const draw = () => {
    const found = all.filter((a) => (!only || (only === "trouble") === trouble(a)) && `${a.name} ${a.description} ${a.models.join(" ")} ${a.tools.join(" ")}`.toLowerCase().includes(query.toLowerCase()));
    rows.replaceChildren(table(["Agent", "State", "Serving", "Models"], found.map((a) => [
      h("div", {}, h("a", { href: toAgent(a) }, a.name), !ctx.org && h("div", { cls: "small quiet" }, orgName(a.org)), h("div", { cls: "small" }, WORK[a.archetype] + (a.schedule ? ", on a schedule" : "")), a.description && h("div", { cls: "small quiet" }, a.description)),
      h("div", {}, state(a.explain.state, a.explain.title), a.explain.detail && h("div", { cls: "small quiet" }, a.explain.detail)),
      a.revision ? h("div", {}, `v${a.revision}`, h("div", { cls: "small quiet" }, ago(a.since))) : "—", a.models.join(", ")]),
    all.length ? "No agent matches. Clear the search, or choose All." : "No agents yet. The first one takes a name, an image and the tools it needs."));
  };
  draw();
  const may = hasRole("agent-team"), count = { "": all.length, trouble: all.filter(trouble).length, fine: all.filter((a) => !trouble(a)).length };
  return { live: true, data: all, view: [
    ...head("Agents", ctx.org ? `In ${orgName(ctx.org)}.` : "In every Org you have a role in.", { actions: [org && may && h("a", { cls: "button main", href: toOrg(org, "new") }, "New agent")] }),
    h("div", { cls: "row filters" }, h("input", { type: "search", value: query, placeholder: "Find by name, model or tool", "aria-label": "Find an agent", id: "find", oninput: (e) => { query = e.target.value; draw(); } }),
      h("nav", { cls: "chips", "aria-label": "Which agents" }, [["", "All"], ["trouble", "In trouble"], ["fine", "Running normally"]].map(([v, t]) => h("a", { href: v ? to("agents", v) : to("agents"), "aria-current": only === v ? "page" : null }, `${t} (${count[v]})`)))),
    rows] };
}

function track(a) {
  const st = a.explain.state, firstOpen = st === "waiting" ? a.steps.findIndex((s) => s.label === "Rights") : a.steps.findIndex((s) => s.status !== "True");
  return h("ol", { cls: "track", "aria-label": "Release steps" }, a.steps.map((s, i) => {
    const cls = s.status === "True" ? "done" : i !== firstOpen ? "" : ["stopped", "waiting"].includes(st) ? "held" : s.status === "False" ? "failed" : "now";
    const word = { done: "done", now: "in progress", failed: "failed", held: st, "": "not started" }[cls];
    return h("li", { cls, title: s.message || null, "aria-label": `${s.label}: ${word}` }, { done: h("b", {}, "✓"), failed: h("b", {}, "✕"), held: h("b", {}, "!") }[cls], h("span", {}, s.label === "Live" && a.archetype === "task" ? "Ready" : s.label));
  }));
}

const askForRights = (a) => ask({ title: `Request rights for ${a.name}`, text: `It lacks ${said(a.status.missingGrants)}. The security owner decides.`, reason: "Why it needs them", button: "Request",
  run: async (reason) => { go(toChange((await api(`/agents/${a.org}/${a.name}/request-rights`, { reason })).id)); } });
const at = (a, what) => `/agents/${a.org}/${a.name}/${what}`, reload = () => go(location.hash);
const stop = (a) => ask({ title: `Stop ${a.name}?`, text: ["It stops at once: messages are refused, its sandboxes are suspended and no new runs start.", "Nothing is deleted, and it can run again whenever you say so."], reason: "Why, for whoever finds it stopped", button: "Stop the agent", danger: true,
  run: async (reason) => { await api(at(a, "stop"), { reason }); reload(); } });
const resume = (a) => ask({ title: `Let ${a.name} run again?`, text: `${a.explain.title}: "${a.explain.detail}" It starts taking messages again at once.`, button: "Let it run again", run: async () => { await api(at(a, "resume"), {}); reload(); } });
const goBack = (a, number) => ask({ title: `Go back to v${number}?`, text: [`v${number} passed its Evals and served before, so it returns without running them again. Until it's ready, what serves now keeps serving.`, "Its image, settings, CPU and memory go back. Rights and everything else stay as they are now."], reason: "Why, for the history", button: `Go back to v${number}`,
  run: async (reason) => { const r = await api(at(a, "go-back"), { number, reason }); go(r.merged ? toAgent(a) : toChange(r.change)); } });

function explained(a) {
  const e = a.explain;
  if (e.state === "live") return null;
  const x = e.action && (e.action.resume && !a.may.resume ? null : e.action);
  return h("div", { cls: `note ${e.state}` }, h("div", {}, h("strong", {}, e.title), h("p", {}, e.detail), e.who && h("p", { cls: "small" }, `Who can act: the ${e.who}.`.replace("the whoever", "whoever"))),
    x && (x.change ? h("a", { cls: "button", href: toChange(x.change) }, x.text) : x.tab ? h("a", { cls: "button", href: toAgent(a, x.tab) }, x.text) : x.edit ? h("a", { cls: "button", href: toAgent(a, "edit") }, x.text)
      : x.resource ? h("a", { cls: "button", href: toResource(x.resource) }, x.text) : x.page ? h("a", { cls: "button", href: to(x.page) }, x.text) : x.resume ? h("button", { cls: "button", type: "button", onclick: () => resume(a) }, x.text) : x.request ? h("button", { cls: "button", type: "button", onclick: () => askForRights(a) }, x.text) : null));
}

const TABS = [["", "Overview"], ["traces", "Traces"], ["releases", "Releases"], ["rights", "Rights"], ["evals", "Evals"], ["yaml", "YAML"]];
export async function agent(ns, name, tab = "") {
  if (tab === "edit") return { view: await agentForm(ns, { name }) };
  const a = await api(`/agents/${ns}/${name}`), s = a.spec, r = a.status.revisions;
  const bodies = {
    "": () => [h("dl", {}, [
      ["Address", a.archetype === "task" ? null : a.status.endpoint], ["Image", !a.servingImage || a.servingImage === a.image ? a.image : [h("div", {}, a.servingImage, h("span", { cls: "quiet" }, ", serving")), h("div", {}, a.image, h("span", { cls: "quiet" }, ", asked for"))]], ["Models", s.needs.models?.map((m) => h("div", {}, m, s.fallback?.[m] && h("span", { cls: "quiet" }, `, or ${s.fallback[m]} if it fails`)))],
      ["Tools", s.needs.tools?.join(", ")], ["Other hosts", s.egress?.join(", ")], ["Open to", s.schedule ? "Nobody: it starts on its schedule" : a.usedBy ? said(a.usedBy) : a.granted ? "Every role of the Org" : "Nobody yet: it has no rights"],
      ["Schedule", s.schedule && `${s.schedule.cron || "Webhook"} (UTC): ${s.schedule.goal}`], ["Part of", a.loops.length && a.loops.map((l) => h("a", { href: toResource({ kind: "Loop", org: ns, name: l }) }, `Loop ${l}`))],
      ["Limits per user", a.limits.perUser && said(Object.entries(a.limits.perUser).map(([k, v]) => `${v.toLocaleString("en")} ${k === "requestsPerMinute" ? "requests a minute" : "model tokens a day"}`))],
      ["Budget", a.limits.budget && `${ceilings(a.limits.budget, a.currency).join(" and ")}, then ${a.limits.budget.then || "calls are refused"}`], ["Use and cost", h("span", { cls: "quiet" }, "Not reported: no driver reports it yet")],
      ["Settings", s.settings && h("code", {}, JSON.stringify(s.settings))]].filter(([, v]) => v && v.length !== 0).flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]))],
    traces: () => tracesOf(a),
    releases: () => [table(["Revision", "What happened", "Changed by", "Go back"], [r.candidate && { ...r.candidate, now: "releasing" }, r.current && { ...r.current, now: "serving" }, ...(r.history || [])].filter(Boolean).map((v) => {
      const c = a.commits.find((x) => x.made && x.revision === v.number);
      return [h("strong", {}, `v${v.number}`), h("div", {}, v.now === "serving" ? state("live", `Serving. ${v.returned ? "Came back" : "Started"} ${ago(v.since)}`) : v.now ? state(["Failed", "Errored"].includes(v.gate) ? "failing" : "releasing", ["Failed", "Errored"].includes(v.gate) ? "Didn't pass its Evals, never served" : "Being released")
        : state(v.gate === "Passed" ? "" : "failing", v.since ? `Replaced ${ago(v.until)}` : "Didn't pass its Evals, never served"), v.ready && h("div", { cls: "small quiet" }, "Kept, so it can return at once")),
      c ? h("div", {}, c.title, h("div", { cls: "small quiet" }, `${c.author}, ${ago(c.at)}, ${c.commit}`)) : "—",
        v.since && a.may.edit && (v.now !== "serving" || r.candidate) ? h("button", { cls: "button", type: "button", onclick: () => goBack(a, v.number) }, `Go back to v${v.number}`) : h("span", { cls: "quiet" }, v.now === "serving" ? "Serving now" : "—")];
    }), "Nothing has been released yet."), h("section", {}, h("h2", {}, "Every change"), table(["When", "Change", "By", "Revision"], a.commits.map((c) => [ago(c.at), c.title, c.author, c.revision ? `v${c.revision}` : "—"]), "No changes in git yet."))],
    rights: () => [a.status.missingGrants?.length > 0 && problems("It needs these, and isn't granted them", a.status.missingGrants, "warn"), table(["It may use", "Effect", "Granted by", "Asked for"], a.rights.map((x) => [x.name, effectTag(x.effect) || { models: "model", egress: "hosts" }[x.what], x.from, x.needed ? "Yes" : h("span", { cls: "quiet" }, "No: the agent doesn't need it")]), "It has no rights yet."),
      h("p", {}, h("a", { href: toOrg(ns, "rights") }, "Ask who can do what"))],
    evals: () => [table(["Eval", "Result", "Pass rate", "Revision", "When"], (s.evals || []).map((e) => { const x = (a.status.evals || []).find((y) => y.name === e.name) || { state: "Pending" };
      return [h("div", {}, h("a", { href: toResource({ kind: "Eval", org: ns, name: e.name }) }, e.name), h("div", { cls: "small quiet" }, e.blocks ? "Must pass before going live" : `Reports${e.cron ? `, and repeats (${e.cron})` : ""}`)),
        h("div", {}, state({ Passed: "live", Failed: "failing", Errored: "failing", Running: "releasing", Pending: "" }[x.state], x.state), x.failed?.length > 0 && h("div", { cls: "small" }, `Failed: ${x.failed.join(", ")}`)),
        x.passRate !== undefined ? `${x.passRate}% (needs ${e.minPass}%)` : "—", x.revision ? `v${x.revision}` : "—", x.finishedAt ? ago(x.finishedAt) : "—"]; }),
    a.archetype === "task" ? "Tasks have no Evals: their runs act as the agent, so there's no test user to keep them to test data." : "Nothing tests this agent, so any revision goes live. Edit it to add an Eval.")],
    yaml: async () => yamlForm(await api(`/resources/Agent/${ns}/${name}`)),
  };
  const body = Object.hasOwn(bodies, tab) ? bodies[tab] : null;      // the address can have any text, such as "constructor"
  if (!body) throw Object.assign(new Error("There's no such page."), { status: 404 });
  const inside = await body();
  return { live: tab !== "yaml", data: tab === "traces" ? [a, inside.map((x) => x && x.textContent)] : a, view: [
    ...head(name, a.description, { trail: [["Agents", to("agents")]], actions: [a.may.stop && h("button", { cls: "button danger", type: "button", onclick: () => stop(a) }, "Stop"),
      a.may.edit && h("a", { cls: "button", href: toOrg(ns, "new", name) }, "Copy"), !ctx.me.live && h("a", { cls: "button main", href: toAgent(a, "edit") }, "Edit")] }),
    h("div", { cls: "stack" }, h("div", { cls: "row facts" }, state(a.explain.state, a.explain.title), h("span", {}, a.revision ? `v${a.revision} went live ${ago(a.since)}` : "Nothing serving yet"), h("span", {}, WORK[a.archetype])), track(a), explained(a), a.open.length > 0 && !a.explain.action?.change && h("div", { cls: "note" }, h("span", {}, `${plural(a.open.length, "change")} to this agent ${a.open.length === 1 ? "is" : "are"} waiting for a decision.`), h("a", { cls: "button", href: toChange(a.open[0]) }, "See"))),
    h("nav", { cls: "tabs", "aria-label": "About this agent" }, TABS.map(([t, label]) => h("a", { href: toAgent(a, t), "aria-current": t === tab ? "page" : null }, label))), tab === "yaml" ? inside : h("div", { cls: "panel" }, inside)] };
}

// --- rights ---

export async function rights(ns) {
  const d = await api(`/access/${ns}`);
  const eg = d.operations.find((o) => o.roles.length && o.agents.length);      // open on something in use, not on the first of each
  const choose = (label, options, first) => h("select", { "aria-label": label, onchange: question }, options.map(([v, t]) => h("option", { value: v, selected: v === first }, t)));
  const role = choose("Role", [...d.roles.map((r) => [r, `a ${r}`]), ["", "nobody (an unattended run)"]], eg?.roles[0]), who = choose("Agent", d.agents.map((a) => [a, a]), eg?.agents[0]), op = choose("Operation", d.operations.map((o) => [o.name, o.name]), eg?.name);
  const answer = h("div", { "aria-live": "polite" });
  async function question() {
    if (!who.value || !op.value) return;
    const r = await api(`/access/${ns}/ask?${new URLSearchParams({ role: role.value, agent: who.value, operation: op.value })}`);
    answer.replaceChildren(h("div", { cls: `verdict ${r.yes ? "" : "no"}` }, h("strong", {}, r.yes ? "Yes" : "No"), h("div", { cls: "stack" }, h("ul", { cls: "checks" }, r.checks.map((c) => h("li", {}, state(c.ok ? "ok" : "bad", h("span", {}, c.text, h("code", {}, c.rule)))))), r.then && h("p", { cls: "quiet" }, r.then))));
  }
  await question();
  const empty = !d.agents.length || !d.operations.length;
  return { view: [...head("Rights", `Who may do what in ${orgName(ns)}, as the gateways check it on every call.`, { actions: [d.exists && h("a", { cls: "button", href: toResource({ kind: "AccessPolicy", org: ns, name: "default" }) }, "Open the AccessPolicy")] }),
    !d.published && h("div", { cls: "note" }, "A new version is on its way to the gateways. Until it's there, they enforce the one before."), problems("The policy names things that aren't there, or can't be enforced", d.notes, "warn"),
    empty ? h("div", { cls: "note" }, h("div", {}, h("strong", {}, "Nothing to ask yet."), h("p", {}, "Once there are agents and tools, you can ask here who may do what, and see the rule that decides it.")), !ctx.me.live && h("a", { cls: "button", href: to("setup") }, "See the next step"))
      : h("section", { cls: "panel" }, h("h2", {}, "Ask"), h("div", { cls: "ask" }, h("label", {}, "Can ", role), h("label", {}, "through ", who), h("label", {}, "use ", op, "?")), answer),
    h("section", { cls: "panel" }, h("h2", {}, "Every operation"), table(["Operation", "Effect", "Roles that may use it", "Agents granted it", "Approved by"], d.operations.map((o) => [h("span", { cls: "strong" }, o.name), effectTag(o.effect),
      o.roles.length ? o.roles.join(", ") : h("span", { cls: "quiet" }, o.actsAs === "agent" ? "None: only unattended runs" : "None"), o.agents.length ? o.agents.map((a) => h("div", {}, h("a", { href: toAgent({ org: ns, name: a }, "rights") }, a))) : h("span", { cls: "quiet" }, "None"), o.approvers.join(", ") || "—"]), "No operations yet.")),
    h("section", { cls: "panel" }, h("h2", {}, "Sets"), h("p", {}, "Rights that several agents share."), table(["Set", "Holds", "Agents"], Object.entries(d.sets).map(([n, s]) => [h("span", { cls: "strong" }, n), [...(s.tools || []), ...(s.models || []), ...(s.egress || [])].join(", "), s.agents.join(", ") || "None"]), "No sets: every agent's rights are its own."))] };
}

// --- changes ---

export async function changes() {
  const all = (await api("/changes")).filter((c) => !ctx.org || !c.touches.length || c.touches.some((t) => [null, ctx.org].includes(t.kind === "Org" ? t.name : t.org)));
  return { live: true, data: all, view: [...head("Changes", "What's waiting for a decision. Every change is a commit in git, and takes effect once its owner approves it.", { actions: [h("a", { cls: "button", href: to("activity") }, "See past changes")] }),
    table(["Change", "Asked by", "Decided by", "State"], all.map((c) => [h("div", {}, h("a", { href: toChange(c.id) }, c.title), h("div", { cls: "small quiet" }, c.touches.map((t) => `${t.kind} ${t.name}`).join(", "))), h("div", {}, c.author, h("div", { cls: "small quiet" }, ago(c.at))), c.owners.join(", "),
      c.conflict ? state("failing", "Conflicts") : c.may.merge ? state("waiting", "You can decide") : h("span", { cls: "quiet" }, c.may.why)]), "Nothing is waiting. When someone changes an agent, a right or the platform, it shows up here first.")] };
}

export async function change(id) {
  const c = await api(`/changes/${id}`);
  return { view: [...head(c.title, `Asked by ${c.author}, ${ago(c.at)}`, { trail: [["Changes", to("changes")]] }),
    h("div", { cls: "stack" }, h("p", { cls: "strong" }, c.reason), c.conflict && problems("It can't be merged", [c.conflict]),
      h("section", {}, h("h2", {}, "What it does"), effects(c.effect)), problems("Worth checking", c.warnings, "warn"), c.files.length > 0 && diff(c.files),
      c.related.map((r) => h("p", {}, "Goes with: ", h("a", { href: toChange(r.id) }, r.title), ". Either can be approved first.")),
      h("section", {}, h("h2", {}, `Decided by the ${c.owners.join(" and the ") || "author"}`), c.may.why && h("p", {}, c.may.why, !c.may.merge && c.deciders.length > 0 && ` That's ${said(c.deciders.map((p) => p.name), "or")}.`), h("div", { cls: "row" },
        !c.may.merge && c.deciders[0] && asPerson(c.deciders[0]),
        c.may.merge && action("Approve and merge", async () => { await api(`/changes/${id}/merge`, {}); ctx.me = null; const a = c.touches.find((t) => t.kind === "Agent"); go(a && c.touches.length === 1 && !c.effect[0].text.startsWith("Deletes") ? toAgent(a) : to("home")); }, "button main"),
        c.may.close && action("Close without merging", async () => { await api(`/changes/${id}/close`, {}); go(to("changes")); }))))] };
}

// --- platform and resources ---

export async function platform() {
  const d = await api("/platform"), FOR = { identity: "sign-in", models: "model gateway", tools: "tool gateway", knowledge: "knowledge base", code: "code sandbox", history: "records of conversations and runs", audit: "the audit record", memory: "what agents remember", state: "records of Loops and approvals", sandboxes: "sandboxes" };
  const links = (l) => l.length ? h("details", {}, h("summary", {}, plural(l.length, "agent")), l.map((a) => h("div", {}, h("a", { href: toAgent(a) }, a.name), a.fallback && h("span", { cls: "quiet small" }, `, falls back to ${a.fallback}`)))) : h("span", { cls: "quiet" }, "None");
  const bad = d.providers.filter((p) => !p.ready), may = hasRole("platform-admin");
  if (!d.providers.length) return { live: true, data: d, view: [...head("Platform", "The products every agent depends on."), h("div", { cls: "note" }, h("div", {}, h("strong", {}, "Nothing is connected yet."), h("p", {}, "Start by saying which sign-in, gateways and model services agents go through.")), h("a", { cls: "button main", href: to("setup") }, "Set up"))] };
  return { live: true, data: d, view: [...head("Platform", bad.length ? `${said(bad.map((p) => p.name))} ${bad.length === 1 ? "isn't" : "aren't"} answering.` : "The products every agent depends on. Every one is answering.", { actions: [may && h("a", { cls: "button", href: to("setup", "model") }, "Add a model"), may && h("a", { cls: "button", href: to("setup", "connect") }, "Connect something else"), h("a", { cls: "button", href: toResource({ kind: "Platform", org: null, name: "default" }) }, "Open the YAML")] }),
    h("section", { cls: "panel" }, h("h2", {}, "Providers"), table(["Provider", "State", "Used for", "Agents that depend on it"], [...d.providers].sort((a, b) => a.ready - b.ready).map((p) => [h("div", {}, h("span", { cls: "strong" }, p.name), h("div", { cls: "small quiet" }, p.driver)), state(p.ready ? "live" : "failing", p.ready ? "Answering" : p.message), [...p.for.map((x) => FOR[x]), ...(p.models.length ? [`models: ${p.models.join(", ")}`] : [])].join(", "), links(p.agents)]))),
    h("section", { cls: "panel" }, h("h2", {}, "Models"), table(["Model", "Provider", "State", "Used by"], d.models.map((m) => [h("a", { href: toResource({ kind: "Model", org: null, name: m.name }) }, m.name), m.provider, state(m.available ? "live" : "failing", m.available ? "Available" : "Not available"), m.api.endsWith("-embeddings") ? h("span", { cls: "quiet" }, "The knowledge base") : links(m.usedBy)])))] };
}

export async function resources(kind, ns, name) {
  if (name) {
    const r = await api(`/resources/${kind}/${ns}/${name}`), ready = r.conditions.at(-1);
    return { view: [...head(`${kind} ${name}`, `${r.summary} Decided by the ${r.owner}.`.replace("the whoever", "whoever"), { trail: [["All resources", to("resources")]] }),
      h("div", { cls: "stack" }, h("div", { cls: `note ${ready.status === "True" ? "good" : "waiting"}` }, h("div", { cls: "row" }, r.conditions.map((c) => h("span", { title: c.message || null }, state(c.status === "True" ? "live" : c.status === "False" ? "failing" : "", c.type))))), problems("Reported", [...new Set([ready.message, ...r.notes])].filter(Boolean), "warn")), h("section", {}, ...(await yamlForm(r)))] };
  }
  const all = (await api("/resources")).filter((r) => !ctx.org || (r.kind === "Org" ? r.name === ctx.org : !r.org || r.org === ctx.org));
  return { live: true, data: all, view: [...head("All resources", "Everything that's defined, as it is in git. Open one to read or change its YAML."),
    table(["Kind", "Name", "State", "Decided by"], all.map((r) => [r.kind, h("a", { href: r.kind === "Agent" ? toAgent(r) : toResource(r) }, r.name), h("div", {}, state(r.ready === "True" ? "live" : r.ready === "False" ? "failing" : "releasing", r.ready === "True" ? "Ready" : "Not ready"), r.message && h("div", { cls: "small quiet" }, r.message)), r.owner]), "Nothing is defined yet.")] };
}

// --- the guide ---

export function guide() {
  const terms = [["Agent", "A program that uses a language model to answer people or do a job. It runs in a sandbox, shut off from everything it hasn't been given."], ["Org", "A customer or department. Its agents, data and rights are kept apart from every other Org's."],
    ["Platform", "The products all agents share: sign-in, gateways, model services, databases."], ["Trace", "The record of one request: each model call, each tool call, what was refused and how long it all took."], ["Gateway", "What every model and tool call passes through. It checks rights and limits, and holds the keys, so agents never do."],
    ["Model", "A language model agents may be granted, such as claude-sonnet-5-5."], ["Tool", "Something an agent can do through a business API or MCP server, such as looking up an order. Each operation says whether it can be undone."],
    ["Role", "A kind of person, such as customer or support_staff. Rights go to roles."], ["Rights", "What an agent may use, and who may use it through which agent. Kept in the Org's AccessPolicy."], ["Eval", "Test questions an agent must answer well before a new version goes live."],
    ["Revision", "A version of an agent: v1, v2. The old one keeps serving until the new one is ready."], ["Loop", "A process of several stages, each done by an agent, with a person accepting the result."], ["Change", "A request to change anything. It's a commit in git, and takes effect when its owner approves it."]];
  const find = [["See how an Org is doing", "Overview", to("home")], ["Set up the platform or add an Org", "Set up", to("setup")], ["Find out why an agent isn't working", "Agents, in trouble", to("agents", "trouble")], ["Stop an agent, or go back to an earlier version", "Open it under Agents: Stop is at the top, Go back under Releases", to("agents")],
    ["Know who may do what", "Rights", ctx.org || ctx.me.orgs[0] ? toOrg(ctx.org || ctx.me.orgs[0].name, "rights") : to("setup")], ["Approve something", "Changes", to("changes")], ["Find out what changed last night", "Activity", to("activity")]];
  return { view: [...head("Guide", "What the words mean, who does what, and where to find things."),
    h("section", { cls: "panel" }, h("h2", {}, "I want to…"), table(["To do this", "Go to"], find.filter(([, , href]) => !ctx.me.live || ![to("setup"), to("changes")].includes(href)).filter(([a]) => !ctx.me.live || !a.startsWith("Stop an agent")).map(([a, b, href]) => [a, h("a", { href }, b)]))),
    h("section", { cls: "panel" }, h("h2", {}, "How an agent goes live"), h("ol", { cls: "plainlist" }, ["Its team defines it: an image, and the models and tools it needs.", "That becomes two requests: the agent, which its team approves, and its rights, which the security owner approves.", "The platform gives it an identity, sends its rights to the gateways and prepares a sandbox.", "Its Evals run. If one that must pass doesn't, the version before keeps serving.", "It's live. Anyone allowed can stop it at once, or go back to an earlier version."].map((t) => h("li", {}, t)))),
    h("section", { cls: "panel" }, h("h2", {}, "Who does what"), table(["Who", "Decides about"], [["Platform admin", "The platform, models and Orgs"], ["Org admin", "Which people of their Org have which role, at the identity provider. They see their own Org here, and decide nothing"], ["Security owner", "Rights: what each agent may use, and who may use it. Nobody approves rights they asked for"], ["API and content owners", "Tools, Knowledge and Memories"], ["Agent's team", "Agents and their Evals"], ["Process owner", "Loops"], ["Cluster admin", "The Kubernetes cluster that everything runs in. They don't work in this console"]])),
    h("section", { cls: "panel" }, h("h2", {}, "Words"), h("dl", {}, terms.flatMap(([t, d]) => [h("dt", {}, h("strong", {}, t)), h("dd", {}, d)])))] };
}
