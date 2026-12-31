// Setting up from nothing, one step at a time: the checklist, the platform, an Org, a model and a tool.
// Each ends in the same change to git as anything else. Answers are kept in this tab until then.
import { review } from "./form.js";
import { api, asPerson, ctx, field, go, h, head, orgName, plural, redraw, state, to, toAgent, toChange, toOrg } from "./ui.js";

// --- the checklist ---

const WHERE = { platform: () => to("setup", "platform"), org: () => to("setup", "org"), tool: (org) => toOrg(org, "tool"), agent: (org) => toOrg(org, "new") };

export function stepList(d) {
  return h("ol", { cls: "todo" }, d.steps.map((s, i) => {
    const next = d.next === s.id, now = s.done ? "done" : next ? "next" : "", link = s.id === "rights" ? s.change ? toChange(s.change) : s.agent && toAgent({ org: d.org, name: s.agent }) : WHERE[s.id](d.org);
    return h("li", { cls: now }, h("span", { cls: "mark", "aria-hidden": "true" }, s.done ? "✓" : i + 1),
      h("div", {}, h("h3", {}, s.title, s.optional && !s.done && h("span", { cls: "quiet optional" }, " (optional)")), h("p", {}, s.text),
        h("p", { cls: "small quiet" }, s.done ? "Done" : s.change ? "Asked for, and waiting for a decision" : s.ready ? "Ready to start" : "Comes later", `. Who: the ${s.owner}`, s.people.length > 0 && ` (${s.people.map((p) => p.name).join(", ")})`, ".")),
      !s.done && (s.ready || s.change) && h("div", { cls: "row" },
        s.change ? h("a", { cls: `button ${next ? "main" : ""}`, href: toChange(s.change) }, "See the request") : s.may && h("a", { cls: `button ${next ? "main" : ""}`, href: link }, s.id === "rights" ? "See the agent" : "Start"),
        !s.may && s.people[0] && asPerson(s.people[0], `Continue as ${s.people[0].name}`, link)));
  }));
}

export async function setupPage() {
  const d = await api(`/setup?org=${encodeURIComponent(ctx.org)}`), must = d.steps.filter((s) => !s.optional), done = must.filter((s) => s.done).length;
  const mine = ctx.me.roles.some((r) => r.role === "platform-admin"), agent = d.steps.at(-1).agent;
  return { live: true, data: d, view: [
    ...head("Set up", d.org ? `From nothing to a first agent, for ${orgName(d.org)}.` : "From nothing to a first agent.", { actions: [d.done && mine && h("a", { cls: "button", href: to("setup", "org") }, "Add another Org")] }),
    h("div", { cls: "progress" }, h("div", { cls: "bar", role: "img", "aria-label": `${done} of ${must.length} steps done` }, h("span")), h("strong", {}, `${done} of ${must.length} done`)),
    d.done && h("div", { cls: "note good" }, h("div", {}, h("strong", {}, "Everything's in place."), h("p", {}, `${agent} has its rights, and goes live as soon as its release is through.`)), h("a", { cls: "button main", href: toAgent({ org: d.org, name: agent }) }, "See the agent")),
    stepList(d), h("p", { cls: "small quiet" }, "Each step is done by the person it belongs to, so nobody gives themselves rights. ", h("a", { href: to("guide") }, "Who does what"))],
  after: (main) => { main.querySelector(".bar span").style.width = `${100 * done / must.length}%`; } };
}

// --- a form in steps ---

const kept = (key, fresh) => { try { return { ...fresh, ...JSON.parse(sessionStorage.getItem(key)) }; } catch { return fresh; } };
export const forget = () => { for (const k of Object.keys(sessionStorage)) if (k.startsWith("setup:")) sessionStorage.removeItem(k); };

// `steps` are [{ title, view(s, errors), check(s) }]; the last shows the result. The step is in the address, so Back works.
function wizard(key, at, { title, text, fresh, steps, final }) {
  const s = kept(`setup:${key}`, fresh), save = () => sessionStorage.setItem(`setup:${key}`, JSON.stringify(s));
  const titles = [...steps.map((x) => x.title), "Review"], bad = steps.findIndex((x) => Object.keys(x.check(s)).length);
  const n = Math.max(0, Math.min((+at || 1) - 1, bad < 0 ? steps.length : bad)), here = (i) => to("setup", key, String(i + 1));
  const form = h("form", { novalidate: true });
  let tried = false;
  const tools = { save: (f) => (e) => { f(e.target); save(); }, again: (f) => (e) => { f(e.target); save(); draw(); } };
  const draw = () => redraw(form, steps[n].view(s, tried ? steps[n].check(s) : {}, tools));
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    tried = true;
    if (!Object.keys(steps[n].check(s)).length) return go(here(n + 1));
    draw();
    form.querySelector("[aria-invalid]")?.focus();
  });
  if (n < steps.length) { draw(); form.append(); }
  const foot = h("div", { cls: "foot" }, n > 0 ? h("a", { cls: "button", href: here(n - 1) }, "Back") : h("a", { cls: "button", href: to("setup") }, "Back to the steps"),
    n < steps.length && h("button", { cls: "button main", type: "button", onclick: () => form.requestSubmit() }, `Next: ${titles[n + 1].toLowerCase()}`), h("span", { cls: "small quiet" }, "Your answers stay in this tab if you leave."));
  return { view: [...head(title, text, { trail: [["Set up", to("setup")]] }),
    h("ol", { cls: "steps", "aria-label": "Steps" }, titles.map((t, i) => h("li", { cls: i < n ? "done" : i === n ? "now" : "", "aria-current": i === n ? "step" : null }, i < n ? h("a", { href: here(i) }, t) : h("span", {}, t)))),
    h("p", { cls: "where small quiet" }, `Step ${n + 1} of ${titles.length}`),
    h("div", { cls: "narrow" }, h("h2", {}, titles[n]), n < steps.length ? form : final(s, here), foot)] };
}

const finish = (key, after) => (made) => { sessionStorage.removeItem(`setup:${key}`); ctx.me = null; go(made.every((c) => c.merged) ? after : made.length > 1 ? to("changes") : toChange(made[0].id)); };
const card = (type, name, value, checked, onchange, title, text) => h("label", { cls: "pick" }, h("input", { type, name, value, checked, onchange }), h("div", {}, h("strong", {}, title), text && h("div", { cls: "small" }, text)));
const doc = (kind, name, spec, ns) => ({ apiVersion: "loopstrata.org/v1alpha1", kind, metadata: ns ? { name, namespace: ns } : { name }, spec });
export const slug = (t, max = 25) => t.normalize("NFKD").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^[^a-z]+/, "").slice(0, max).replace(/-+$/, "");
const summary = (rows) => h("dl", {}, rows.filter(([, v]) => v).flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]));

// --- a product the platform uses ---

const LOCAL_HTTP = /^http:\/\/[a-z0-9.-]+\.svc(\.cluster\.local)?(:\d+)?(\/.*)?$/;
const wrongUrl = (u) => !u ? "Give its address." : !/^https?:\/\/[^\s/]+\S*$/.test(u) ? "An address starts with https:// and has no spaces." : u.startsWith("http://") && !LOCAL_HTTP.test(u) ? "Use https. Plain http is only for a Service in the cluster, http://<service>.<namespace>.svc." : "";
const provider = (driver = "", secret = "") => ({ driver, url: "", secret, config: {} });
const get = (p, f) => p.config[f.path.join(".")] ?? f.default ?? "";
const applies = (p, f) => !f.when || (p.config.auth || "api-key") === f.when;
const keysOf = (d, p) => d.keysByAuth ? d.keysByAuth[p.config.auth || "api-key"] : d.keys;
const driverOf = (o, p) => o.drivers.find((d) => d.name === p.driver);

function checkProvider(o, p, at = "") {
  const d = driverOf(o, p), e = {};
  if (!d) return { [`${at}driver`]: "Choose one." };
  if (d.url && wrongUrl(p.url)) e[`${at}url`] = wrongUrl(p.url);
  if (keysOf(d, p).length && !/^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/.test(p.secret)) e[`${at}secret`] = "A Secret's name has lower case letters, digits, dots and hyphens.";
  for (const f of d.fields) if (f.required && applies(p, f) && !get(p, f)) e[at + f.path.join(".")] = "This is needed.";
  return e;
}

function providerForm(o, part, p, errors, { save, again }, at = "") {
  const choices = o.drivers.filter((d) => d.parts.includes(part)), d = driverOf(o, p);
  const setting = (f) => {
    const id = f.path.join("."), set = (t) => { if (t.value) p.config[id] = t.value; else delete p.config[id]; };
    const label = { project: "Project", environment: "Environment", batch: "Deploy changes together within", "firewall.prompt": "Firewall on prompts", "firewall.answer": "Firewall on answers", auth: "How the gateway signs in", tokenUrl: "Token address", checkUrl: "Address for the controller's checks", scope: "Scope", audience: "Audience", retain: "Keep records for" }[id] || id;
    return field(label, (a) => f.enum ? h("select", { ...a, onchange: again(set) }, f.enum.map((v) => h("option", { value: v, selected: get(p, f) === v }, { "api-key": "With a fixed key", oauth: "With OAuth: a token it renews", none: "No sign-in needed" }[v] || v))) : h("input", { ...a, type: "text", value: get(p, f), spellcheck: false, oninput: save(set) }),
      { hint: f.description, error: errors[at + id], optional: !f.required && !f.enum });
  };
  const shown = d ? d.fields.filter((f) => applies(p, f)) : [], first = shown.filter((f) => f.required || f.path[0] === "auth"), rest = shown.filter((f) => !first.includes(f)), keys = d ? keysOf(d, p) : [];
  return h("div", { cls: "stack" },
    h("div", { cls: "kinds", role: "radiogroup", "aria-label": "Product" }, choices.map((c) => card("radio", `${at}driver`, c.name, p.driver === c.name, again(() => { p.driver = c.name; p.config = {}; }), c.label))),
    errors[`${at}driver`] && h("span", { cls: "small error", role: "alert" }, errors[`${at}driver`]),
    d?.url && field("Address", (a) => h("input", { ...a, type: "url", value: p.url, placeholder: "https://", spellcheck: false, oninput: save((t) => { p.url = t.value.trim(); }) }), { error: errors[`${at}url`] }),
    first.map(setting),
    keys.length > 0 && field("Name of the Secret that signs in to it", (a) => h("input", { ...a, type: "text", value: p.secret, spellcheck: false, oninput: save((t) => { p.secret = t.value.trim(); }) }),
      { hint: `A Kubernetes Secret in ${o.namespace}, holding ${keys.map((k) => k.join(" and ")).join(", or ")}. Only its name is asked for: never type a password or key here.`, error: errors[`${at}secret`] }),
    rest.length > 0 && h("details", { open: rest.some((f) => p.config[f.path.join(".")]) }, h("summary", {}, "More settings"), h("div", { cls: "stack" }, rest.map(setting))));
}

function providerSpec(o, p) {
  const d = driverOf(o, p), out = { driver: p.driver }, config = {};
  if (d.url) out.url = p.url;
  if (keysOf(d, p).length) out.credential = { name: p.secret };
  for (const f of d.fields) {
    const v = p.config[f.path.join(".")];
    if (!v || !applies(p, f) || v === f.default) continue;
    f.path.reduce((x, k, i) => i === f.path.length - 1 ? (x[k] = v) : (x[k] ||= {}), config);
  }
  if (Object.keys(config).length) out.config = config;
  return out;
}

// Where a provider's credential may be sent: its own address, also if that's fixed in its driver, where it gets its tokens, where it is checked, and the gateway if that signs in to it. The controller sends it nowhere else.
export function hostsOf(o, p, providers) {
  const gateways = driverOf(o, p).parts.includes("model-api") ? providers.filter((x) => driverOf(o, x).parts.includes("models")).map((x) => x.url) : [];
  const host = (u) => { try { return new URL(u).hostname; } catch { return ""; } };
  return [...new Set([...driverOf(o, p).hosts, ...[p.url, p.config.tokenUrl, p.config.checkUrl, ...gateways].map(host)].filter(Boolean))].join(",");
}

// The Secrets that must be there first. Keys come from files, so they don't end up in the shell's history.
// One step each, since a Platform admin may make a Secret but not change it.
function secrets(o, providers) {
  const need = providers.map((p) => [p, keysOf(driverOf(o, p), p)]).filter(([, k]) => k.length);
  return need.length > 0 && h("details", {}, h("summary", {}, `${plural(need.length, "Secret")} to create in the cluster`), h("p", { cls: "small" }, "The console never sees what's in them. Each says where its keys may be sent, which can't be changed later. Put each key in a file of that name, then:"),
    h("pre", { cls: "diff", tabindex: "0" }, need.map(([p, k]) => h("span", {}, `kubectl -n ${o.namespace} create secret generic ${p.secret} ${k[0].map((x) => `--from-file=${x}`).join(" ")} --dry-run=client -o yaml | kubectl annotate --local -f - loopstrata.org/hosts=${hostsOf(o, p, providers)} -o yaml | kubectl create -f -`))));
}

// A model keeps the provider's name for it; where that can't be a resource's name, it gets one that can.
const modelNames = (text) => [...new Set(text.split(/[\n,]/).map((x) => x.trim()).filter(Boolean))];
const modelDoc = (upstream, from, api) => { const name = slug(upstream, 63); return doc("Model", name, { provider: from, ...(name !== upstream && { upstream }), ...(api && { api }) }); };
const modelsField = (value, error, set) => field("Models it serves", (a) => h("textarea", { ...a, rows: 3, spellcheck: false, placeholder: "claude-sonnet-5-5\nclaude-haiku-4-5", oninput: set }, value), { hint: "One per line, named as the service names them. Agents may use one only once they're granted it.", error });
function wrongModels(text) {
  const names = modelNames(text), short = names.map((n) => slug(n, 63));
  return !names.length ? "Name at least one model." : short.includes("") ? "A model's name needs a letter." : new Set(short).size < short.length ? "Two of these would get the same name here." : "";
}

// --- the platform ---

const EXTRAS = [["knowledge", "Knowledge base", "Lets agents search your documents.", "knowledge-base"],
  ["code", "Code sandbox", "Runs code that agents write, isolated.", "code-runner"], ["history", "History", "Keeps conversations and runs, so a crash doesn't lose them. Agents that keep a conversation or do a job need it.", "conversations"],
  ["audit", "Audit record", "Keeps what agents did, for an auditor. Not in the same place as the history.", "audit-records"],
  ["memory", "Memory", "Keeps what agents remember about each user, from one conversation to the next.", "memories"], ["state", "Database", "Keeps the runs of Loops and people's approvals.", "database"]];

export async function platformWizard(at) {
  const o = await api("/setup/options");
  if (Object.keys(o.providers).length) return { view: [...head("The platform is connected", `It uses ${plural(Object.keys(o.providers).length, "provider")}.`, { trail: [["Set up", to("setup")]] }),
    h("div", { cls: "row" }, h("a", { cls: "button main", href: to("platform") }, "See the platform"), h("a", { cls: "button", href: to("setup", "connect") }, "Connect something else"), h("a", { cls: "button", href: to("setup", "model") }, "Add a model"))] };
  const only = (part) => { const c = o.drivers.filter((d) => d.parts.includes(part)); return c.length === 1 ? c[0].name : ""; };
  const names = (s) => {     // what each provider is called in the Platform
    const out = { login: s.identity, [s.toolsUse === "own" ? "model-gateway" : "gateway"]: s.models }, services = [];
    if (s.toolsUse === "own") out["tool-gateway"] = s.tools;
    for (const x of s.services) { let n = x.driver === "openai-compatible" ? "models" : x.driver, i = 2; while (out[n]) n = `${x.driver === "openai-compatible" ? "models" : x.driver}-${i++}`; out[n] = x; services.push([n, x]); }
    for (const [part, , , n] of EXTRAS) if (s.extras[part]) out[n] = s.extras[part];
    return { out, services };
  };
  const edits = (s) => {
    const { out, services } = names(s), gateway = s.toolsUse === "own" ? "model-gateway" : "gateway";
    const use = { identity: "login", models: gateway, ...(s.toolsUse !== "none" && { tools: s.toolsUse === "own" ? "tool-gateway" : gateway }) };
    for (const [part, , , n] of EXTRAS) if (s.extras[part]) use[part] = n;
    return [{ doc: doc("Platform", "default", { providers: Object.fromEntries(Object.entries(out).map(([n, p]) => [n, providerSpec(o, p)])), use }), new: true },
      ...services.flatMap(([n, x]) => modelNames(x.models).map((m) => ({ doc: modelDoc(m, n), new: true })))];
  };
  const label = (p) => driverOf(o, p)?.label;
  return wizard("platform", at, {
    title: "Connect the platform", text: "You can change all of this later.",
    fresh: { identity: provider(only("identity"), "login"), models: provider(only("models"), "gateway"), toolsUse: "same", tools: provider(only("tools"), "tool-gateway"), services: [{ ...provider("", "models"), models: "" }], extras: {} },
    steps: [
      { title: "Sign-in", check: (s) => checkProvider(o, s.identity), view: (s, e, t) => [h("p", {}, "Where people sign in. Agents act for the person who signed in, so every call carries who it's for."), providerForm(o, "identity", s.identity, e, t)] },
      { title: "Gateways", check: (s) => ({ ...checkProvider(o, s.models), ...(s.toolsUse === "own" && checkProvider(o, s.tools, "tools.")) }), view: (s, e, t) => [
        h("p", {}, "Every model and tool call goes through a gateway. It checks rights and limits, and holds the keys so agents never do."), providerForm(o, "models", s.models, e, t),
        h("h3", {}, "Tool calls"), h("div", { cls: "kinds" }, [["same", "Through the same gateway", "Simplest to run."], ["own", "Through another one", "Kept apart from model calls."], ["none", "No tools for now", "Agents can still answer with a model."]]
          .map(([v, a, b]) => card("radio", "toolsUse", v, s.toolsUse === v, t.again(() => { s.toolsUse = v; }), a, b))), s.toolsUse === "own" && providerForm(o, "tools", s.tools, e, t, "tools.")] },
      { title: "Models", check: (s) => Object.assign({}, ...s.services.map((x, i) => ({ ...checkProvider(o, x, `${i}.`), ...(wrongModels(x.models) && { [`${i}.models`]: wrongModels(x.models) }) })),
          s.services.length > 1 && !s.services.some((x) => wrongModels(x.models)) && wrongModels(s.services.map((x) => x.models).join("\n")) && { [`${s.services.length - 1}.models`]: "Another service already has one of these. Each model has one provider." },
          new Set(s.services.flatMap((x) => modelNames(x.models).map((m) => slug(m, 63)))).size < s.services.flatMap((x) => modelNames(x.models)).length && { [`${s.services.length - 1}.models`]: "Two of these would get the same name here." }),
        view: (s, e, t) => [h("p", {}, "Who serves the models, and which ones agents may be given."), s.services.map((x, i) => h("div", { cls: "stack block" }, s.services.length > 1 && h("div", { cls: "row between" }, h("h3", {}, `Service ${i + 1}`), h("button", { cls: "button", type: "button", onclick: t.again(() => { s.services.splice(i, 1); }) }, "Remove")),
          providerForm(o, "model-api", x, e, t, `${i}.`), modelsField(x.models, e[`${i}.models`], t.save((b) => { x.models = b.value; })))),
        h("div", {}, h("button", { cls: "button", type: "button", onclick: t.again(() => { s.services.push({ ...provider("", `models-${s.services.length + 1}`), models: "" }); }) }, "Add another service"))] },
      { title: "Extras", check: (s) => Object.assign({}, ...EXTRAS.map(([part]) => s.extras[part] ? checkProvider(o, s.extras[part], `${part}.`) : {})),
        view: (s, e, t) => [h("p", {}, "All optional. Skip what you don't need: each can be connected later."), EXTRAS.map(([part, title, text, secret]) => h("div", { cls: "stack block" }, card("checkbox", "extras", part, !!s.extras[part], t.again((b) => { if (b.checked) s.extras[part] = provider(only(part), secret); else delete s.extras[part]; }), title, text),
          s.extras[part] && h("div", { cls: "inset" }, providerForm(o, part, s.extras[part], e, t, `${part}.`))))] },
    ],
    final: (s, here) => {
      const edit = (i) => h("a", { href: here(i), cls: "small" }, "Change"), line = (p) => [label(p), p.url && h("div", { cls: "small quiet" }, p.url)], side = review(() => edits(s), { title: "Set up the platform", reason: "First setup.", apply: "Connect the platform", done: finish("platform", to("setup")) });
      side.changed(true);
      return h("div", { cls: "stack" }, summary([["Sign-in", [line(s.identity), edit(0)]], ["Model gateway", [line(s.models), edit(1)]], ["Tool gateway", [s.toolsUse === "same" ? "The same" : s.toolsUse === "none" ? "None for now" : line(s.tools), " ", edit(1)]],
        ["Models", [s.services.map((x) => h("div", {}, `${modelNames(x.models).join(", ")} from ${label(x)}`)), edit(2)]], ["Extras", [EXTRAS.filter(([p]) => s.extras[p]).map(([p, t]) => h("div", {}, `${t}: ${label(s.extras[p])}`)), !Object.keys(s.extras).length && "None for now ", edit(3)]]]),
      secrets(o, Object.values(names(s).out)), side.el);
    },
  });
}

// --- an Org ---

export async function orgWizard(at) {
  const o = await api("/setup/options"), taken = ctx.me.orgs.map((x) => x.name);
  const roles = (s) => s.roles.map((r) => r.trim()).filter(Boolean), name = (s) => s.named ? s.name : slug(s.displayName);
  const number = (v) => v === "" || (Number.isInteger(+v) && +v > 0), limits = (s) => {
    const l = { ...(s.agents && { agents: +s.agents }), ...(s.tokens && { modelTokensPerDay: +s.tokens }), ...(s.rate && { perUser: { requestsPerMinute: +s.rate } }) };
    return Object.keys(l).length ? l : null;
  };
  const LIMITS = [["agents", "Agents", "20", "How many it may have."], ["tokens", "Model tokens a day", "50000000", "For all its agents together. This is what caps the cost."], ["rate", "Requests a minute, per person", "20", "So one person can't use it all up."]];
  return wizard("org", at, {
    title: "Add an Org", text: "A customer, department or product whose agents and data are kept apart.", fresh: { displayName: "", name: "", named: false, roles: ["", ""], agents: "", tokens: "", rate: "", traces: null },
    steps: [
      { title: "Name", check: (s) => ({ ...(!s.displayName.trim() && { displayName: "Give it a name." }), ...(s.displayName.trim() && (!/^[a-z]([-a-z0-9]*[a-z0-9])?$/.test(name(s)) || name(s).length > 25 || name(s).includes("--")) && { name: "Start with a letter. Use lower case letters, digits and single hyphens, at most 25." }),
          ...(taken.includes(name(s)) && { name: "There's already an Org with this name." }), ...((["default", "loopstrata-system"].includes(name(s)) || name(s).startsWith("kube-")) && { name: "Kubernetes keeps this name for itself." }) }),
        view: (s, e, t) => [field("Name", (a) => h("input", { ...a, type: "text", maxLength: 100, value: s.displayName, placeholder: "Globex Travel", oninput: t.save((b) => { s.displayName = b.value; const short = b.form.querySelector("[name=short]"); if (short && !s.named) short.value = name(s); }) }), { hint: "As people know it.", error: e.displayName }),
          field("Short name", (a) => h("input", { ...a, name: "short", type: "text", maxLength: 25, value: name(s), spellcheck: false, oninput: t.save((b) => { s.name = b.value.trim(); s.named = !!s.name; }) }), { hint: "Used in addresses and as its namespace. It can't be changed later.", error: e.name })] },
      { title: "Roles", check: (s) => { const r = roles(s); return !r.length ? { 0: "Name at least one role." } : Object.fromEntries(s.roles.map((x, i) => [i, x.trim() && !/^[A-Za-z0-9][A-Za-z0-9._:/-]*$/.test(x.trim()) ? "Letters, digits and . _ : / - only, without spaces." : x.trim() && s.roles.findIndex((y) => y.trim() === x.trim()) < i ? "It's already in the list." : ""]).filter(([, x]) => x)); },
        view: (s, e, t) => [h("p", {}, "The kinds of people who will use its agents. Rights are given to roles, never to single people."), h("p", { cls: "small quiet" }, "Write them exactly as your identity provider does. Who has which role is decided there."),
          s.roles.map((r, i) => h("div", { cls: "with" }, field(`Role ${i + 1}`, (a) => h("input", { ...a, type: "text", value: r, spellcheck: false, placeholder: ["customer", "support_staff"][i] || "", oninput: t.save((b) => { s.roles[i] = b.value; }) }), { error: e[i], optional: i > 0 }),
            s.roles.length > 1 && h("button", { cls: "button", type: "button", "aria-label": `Remove role ${i + 1}`, onclick: t.again(() => { s.roles.splice(i, 1); }) }, "Remove"))), h("div", {}, h("button", { cls: "button", type: "button", onclick: t.again(() => { s.roles.push(""); }) }, "Add a role"))] },
      { title: "Limits", check: (s) => Object.fromEntries(LIMITS.filter(([f]) => !number(s[f])).map(([f]) => [f, "A whole number above 0, or nothing."])),
        view: (s, e, t) => [h("p", {}, "Ceilings for the whole Org. Leave one empty for no limit."), LIMITS.map(([f, label, eg, hint]) => field(label, (a) => h("input", { ...a, type: "text", inputmode: "numeric", value: s[f], placeholder: `Such as ${(+eg).toLocaleString("en")}`, oninput: t.save((b) => { s[f] = b.value.replace(/[\s,]/g, ""); }) }), { hint, error: e[f], optional: true }))] },
      { title: "Traces", check: (s) => s.traces ? checkProvider(o, s.traces) : {},
        view: (s, e, t) => [h("p", {}, "Where its agents record what they do. Each Org has a store of its own, so no Org can see another's."),
          card("checkbox", "traces", "traces", !!s.traces, t.again((b) => { const c = o.drivers.filter((d) => d.parts.includes("traces")); s.traces = b.checked ? provider(c.length === 1 ? c[0].name : "", `traces-${name(s)}`) : null; }), "Keep a record of every request", "Optional. It can be added later."),
          s.traces && h("div", { cls: "inset" }, providerForm(o, "traces", s.traces, e, t))] },
    ],
    final: (s, here) => {
      const n = name(s), l = limits(s), edit = (i) => h("a", { href: here(i), cls: "small" }, "Change");
      const side = review(() => [{ doc: doc("Org", n, { displayName: s.displayName.trim(), roles: roles(s), ...(l && { limits: l }), ...(s.traces && { traces: providerSpec(o, s.traces) }) }), new: true }], { title: `Add ${s.displayName.trim()}`.slice(0, 120), reason: "A new Org.", apply: "Add the Org",
        done: (made) => { if (made.every((c) => c.merged)) ctx.want = n; finish("org", to("setup"))(made); } });
      side.changed(true);
      return h("div", { cls: "stack" }, summary([["Name", [s.displayName, h("span", { cls: "quiet" }, ` (${n}) `), edit(0)]], ["Roles", [roles(s).join(", "), " ", edit(1)]], ["Limits", [LIMITS.filter(([f]) => s[f]).map(([f, label]) => h("div", {}, `${label}: ${(+s[f]).toLocaleString("en")}`)), !l && "None ", edit(2)]],
        ["Traces", [s.traces ? driverOf(o, s.traces).label : "Not recorded", " ", edit(3)]]]), s.traces && secrets(o, [s.traces]), side.el);
    },
  });
}

// --- adding to a platform that's there ---

async function platformDoc() {
  const r = await api("/resources/Platform/-/default");
  return { platform: r.spec, o: await api("/setup/options") };
}
const beside = (form, side) => h("div", { cls: "beside" }, form, side.el);

export async function connectForm() {
  const { platform, o } = await platformDoc(), p = provider(), form = h("form", { onsubmit: (e) => e.preventDefault() });
  const parts = [["model-api", "A model service", "Another place models come from."], ...[["tools", "Tool gateway", "Every tool call goes through it. Tools need it.", "tool-gateway"], ...EXTRAS].filter(([x]) => !platform.use[x])];
  let part = "", name = "", models = "";
  const wrong = () => !part ? "Choose what to connect." : Object.keys(checkProvider(o, p)).length ? "Fill in the form to see what it does." : !/^[a-z]([-a-z0-9]*[a-z0-9])?$/.test(name) ? "Give it a name, in lower case letters, digits and hyphens." : platform.providers[name] ? `There's already a provider named ${name}.` : part === "model-api" ? wrongModels(models) : "";
  const side = review(() => wrong() || [{ doc: doc("Platform", "default", { ...platform, providers: { ...platform.providers, [name]: providerSpec(o, p) }, use: part === "model-api" ? platform.use : { ...platform.use, [part]: name } }) }, ...(part === "model-api" ? modelNames(models).map((m) => ({ doc: modelDoc(m, name), new: true })) : [])],
    { title: () => `Connect ${name}`, reason: "", done: (made) => go(made.length > 1 ? to("changes") : toChange(made[0].id)) });
  const t = { save: (f) => (e) => { f(e.target); side.changed(); }, again: (f) => (e) => { f(e.target); side.changed(); draw(); } };
  const draw = () => redraw(form, h("fieldset", {}, h("legend", {}, "What to connect"), h("div", { cls: "kinds" }, parts.map(([v, label, text, n]) => card("radio", "part", v, part === v, t.again(() => {
    part = v; const c = o.drivers.filter((d) => d.parts.includes(v)); Object.assign(p, provider(c.length === 1 ? c[0].name : "", n || "")); name = n || ""; }), label, text)))),
    part && h("fieldset", {}, h("legend", {}, "The product"), providerForm(o, part, p, {}, t), field("What to call it", (a) => h("input", { ...a, type: "text", value: name, maxLength: 63, spellcheck: false, oninput: t.save((b) => { name = b.value.trim(); }) }), { hint: "By what it's for, so the product can change without the name being wrong." }), part === "model-api" && modelsField(models, "", t.save((b) => { models = b.value; }))));
  draw(); side.changed(true);
  return { view: [...head("Connect something else", "Another product for the platform to use.", { trail: [["Platform", to("platform")]] }), beside(form, side)] };
}

export async function modelForm() {
  const { platform, o } = await platformDoc(), from = Object.entries(platform.providers).filter(([, p]) => o.drivers.find((d) => d.name === p.driver)?.parts.includes("model-api")).map(([n]) => n);
  let provides = from[0], upstream = "", kind = "";
  const side = review(() => !slug(upstream, 63) ? "Name the model to see what it does." : [{ doc: modelDoc(upstream.trim(), provides, kind), new: true }], { title: () => `Add the model ${upstream.trim()}`, done: (made) => go(toChange(made[0].id)) });
  const form = h("form", { onsubmit: (e) => e.preventDefault() }, h("fieldset", {}, h("legend", {}, "The model"),
    field("Served by", (a) => h("select", { ...a, onchange: (e) => { provides = e.target.value; side.changed(); } }, from.map((n) => h("option", { value: n }, n))), { hint: h("a", { href: to("setup", "connect") }, "Connect another model service") }),
    field("Name", (a) => h("input", { ...a, type: "text", spellcheck: false, placeholder: "claude-sonnet-5-5", oninput: (e) => { upstream = e.target.value; side.changed(); } }), { hint: "Exactly as the service names it." }),
    field("Used for", (a) => h("select", { ...a, onchange: (e) => { kind = e.target.value; side.changed(); } }, h("option", { value: "" }, "Agents: chat and tools"), h("option", { value: "openai-embeddings" }, "The knowledge base: embeddings")))));
  side.changed(true);
  return { view: [...head("Add a model", "Agents can ask for it once it's added, and use it once they're granted it.", { trail: [["Platform", to("platform")]] }), beside(form, side)] };
}

// --- a tool ---

export async function toolForm(org) {
  const [cat, o] = await Promise.all([api(`/catalogue/${org}`), api("/setup/options")]), form = h("form", { onsubmit: (e) => e.preventDefault() });
  const s = { name: "", description: "", backend: "openapi", url: "", actsAs: "user", ops: [{ name: "", effect: "read", roles: [] }] };
  const named = () => s.ops.filter((x) => x.name.trim());
  const side = review(() => !o.use.tools ? "The platform has no tool gateway yet. A Platform admin connects one first." : !slug(s.name) || !s.description.trim() ? "Give it a name and say what it does." : wrongUrl(s.url) || (!named().length ? "Name at least one operation." : new Set(named().map((x) => x.name.trim())).size < named().length ? "Two operations have the same name." : "")
    || [{ doc: doc("Tool", s.name, { description: s.description.trim(), backend: { [s.backend]: { url: s.url } }, actsAs: s.actsAs, operations: Object.fromEntries(named().map((x) => [x.name.trim(), { effect: x.effect }])) }, org), new: true }],
  { opens: () => s.actsAs === "user" ? Object.fromEntries(named().map((x) => [`${s.name}.${x.name.trim()}`, x.roles])) : null, title: () => `Connect the tool ${s.name}`, done: (made) => go(made.length > 1 ? to("changes") : toChange(made[0].id)) });
  const save = (f) => (e) => { f(e.target); side.changed(); }, again = (f) => (e) => { f(e.target); side.changed(); draw(); };
  const draw = () => redraw(form,
    h("fieldset", {}, h("legend", {}, "The tool"), h("div", { cls: "two" }, field("Name", (a) => h("input", { ...a, type: "text", maxLength: 40, value: s.name, spellcheck: false, placeholder: "orders", oninput: save((t) => { s.name = t.value.trim(); }) }), { hint: "Lower case letters, digits and hyphens." }),
      field("What it does", (a) => h("input", { ...a, type: "text", maxLength: 1024, value: s.description, placeholder: "Orders, returns and refunds.", oninput: save((t) => { s.description = t.value; }) }), { hint: "Models read this to decide when to use it." }))),
    h("fieldset", {}, h("legend", {}, "What serves it"), h("div", { cls: "kinds" }, card("radio", "backend", "openapi", s.backend === "openapi", again(() => { s.backend = "openapi"; }), "A business API", "Described by an OpenAPI document."), card("radio", "backend", "mcp", s.backend === "mcp", again(() => { s.backend = "mcp"; }), "An MCP server", "One you already run.")),
      field(s.backend === "openapi" ? "Address of the OpenAPI document" : "Address of the MCP server", (a) => h("input", { ...a, type: "url", value: s.url, placeholder: "https://", spellcheck: false, oninput: save((t) => { s.url = t.value.trim(); }) })),
      h("h3", {}, "Whose data it sees"), h("div", { cls: "kinds" }, card("radio", "actsAs", "user", s.actsAs === "user", again(() => { s.actsAs = "user"; }), "The person's who asks", "The API checks that the data is theirs. Choose this unless nobody asks."), card("radio", "actsAs", "agent", s.actsAs === "agent", again(() => { s.actsAs = "agent"; }), "The agent's own", "For runs nobody asked for, such as a nightly check."))),
    h("fieldset", {}, h("legend", {}, "Its operations"), h("p", {}, "Only what you list is reachable. Say honestly what can't be undone: that decides where a person must approve."), s.ops.map((x, i) => h("div", { cls: "stack block" },
      h("div", { cls: "two" }, field(s.backend === "openapi" ? "Operation (its operationId)" : "Operation", (a) => h("input", { ...a, type: "text", maxLength: 63, value: x.name, spellcheck: false, placeholder: "get_order_status", oninput: save((t) => { x.name = t.value; }) })),
        field("What it does to the business", (a) => h("select", { ...a, onchange: save((t) => { x.effect = t.value; }) }, [["read", "Only reads"], ["reversible", "Changes something, can be undone"], ["irreversible", "Changes something, can't be undone"]].map(([v, t]) => h("option", { value: v, selected: x.effect === v }, t))))),
      s.actsAs === "user" && h("div", { cls: "row", role: "group", "aria-label": "Who may use it" }, h("span", { cls: "strong" }, "Who may use it"), cat.roles.map((r) => h("label", { cls: "pick" }, h("input", { type: "checkbox", name: `roles-${i}`, value: r, checked: x.roles.includes(r), onchange: save((t) => { x.roles = t.checked ? [...x.roles, r] : x.roles.filter((y) => y !== r); }) }), h("div", {}, r)))),
      s.ops.length > 1 && h("div", {}, h("button", { cls: "button", type: "button", onclick: again(() => { s.ops.splice(i, 1); }) }, "Remove")))), h("div", {}, h("button", { cls: "button", type: "button", onclick: again(() => { s.ops.push({ name: "", effect: "read", roles: [] }); }) }, "Add an operation"))));
  draw(); side.changed(true);
  return { view: [...head("Connect a tool", `For the agents of ${orgName(org)}.`, { trail: [["Set up", to("setup")]] }), beside(form, side)] };
}
