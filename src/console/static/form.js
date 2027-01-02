// Defining an agent: a form beside what it would do, worked out as you go. Out come one change for each owner.
import { yamlEdit, yamlView } from "./yaml.js";
import { api, ctx, diff, effectTag, effects, go, h, head, orgName, panes, problems, redraw, to, toAgent, toChange, toOrg } from "./ui.js";

const WORK = [
  ["service", "Answers questions", "Each request stands alone. Always on, shared by everyone who uses it."],
  ["session", "Keeps a conversation", "One sandbox per conversation, with its own files. Sleeps when idle."],
  ["task", "Does a job", "Given a goal, runs until it's done and leaves a result."],
];

// What goes beside any edit: its problems, what it does, and the request. `edits` gives what to send, or says what's missing.
// `apply` is the button's text where whoever asks may also decide, and wants it done at once.
export function review(edits, { usedBy = () => null, opens = () => null, title, reason = "", apply, heading = "What this does", done }) {
  const box = h("div", { cls: "stack", "aria-live": "polite" }, h("p", { cls: "quiet" }, "Checking…"));
  const name = h("input", { type: "text", value: title, maxLength: 120 });
  const why = h("textarea", { rows: 3, placeholder: "What it's for. Whoever decides reads this." }, reason);
  const wrong = h("div", { role: "alert" });
  const send = h("button", { type: "button", cls: "button main", disabled: true }, "Request");
  const ask = h("div", { cls: "stack", hidden: true }, h("label", { cls: "field" }, h("span", {}, "Title"), name), h("label", { cls: "field" }, h("span", {}, "Why"), why), h("div", {}, send), wrong);
  let timer, turn = 0, retitle = true, direct = false;
  name.addEventListener("input", () => { retitle = false; });

  async function look() {
    const mine = ++turn, e = edits();
    ask.hidden = true;
    if (typeof e === "string") return box.replaceChildren(h("p", { cls: "quiet" }, e));
    try {
      const d = await api("/drafts", { edits: e, usedBy: usedBy(), opens: opens() });
      if (mine !== turn) return;
      if (d.errors.length) return box.replaceChildren(problems("Not valid yet", d.errors));
      if (!d.changes.length) return box.replaceChildren(h("p", { cls: "quiet" }, "Nothing would change yet."));
      box.replaceChildren(...[
        d.changes.length > 1 && h("p", {}, `This takes ${d.changes.length} changes, because they have different owners. They can be approved in any order.`),
        ...d.changes.map((c) => h("div", {}, h("h3", {}, `Decided by the ${c.owner}`), effects(c.effect), diff(c.files))),
        problems("Worth checking", d.warnings, "warn"),
      ].filter(Boolean));
      if (retitle && typeof title === "function") name.value = title();
      ask.hidden = false;
      send.disabled = false;
      direct = apply && d.changes.every((c) => ctx.me.roles.some((r) => r.role === c.role && (r.orgs.includes("*") || c.role !== "platform-admin")));
      send.textContent = direct ? apply : d.changes.length > 1 ? `Request ${d.changes.length} changes` : "Request this change";
    } catch (x) { if (mine === turn) box.replaceChildren(problems(x.message, x.errors || []) || h("p", { role: "alert" }, x.message)); }
  }
  send.addEventListener("click", async () => {
    send.disabled = true; wrong.textContent = "";
    try {
      const made = await api("/changes", { edits: edits(), usedBy: usedBy(), opens: opens(), title: name.value, reason: why.value });
      if (direct) for (const c of made) if (c.may.merge) { await api(`/changes/${c.id}/merge`, {}); c.merged = true; }
      done(made);
    }
    catch (x) { wrong.textContent = [x.message, ...x.errors].join(" "); send.disabled = false; }
  });
  return { el: h("aside", {}, h("h2", {}, heading), h("div", { cls: "stack" }, box, ask)), changed: (now) => { clearTimeout(timer); timer = setTimeout(look, now === true ? 0 : 450); } };
}

const pick = (type, name, value, checked, onchange, ...label) => h("label", { cls: "pick" }, h("input", { type, name, value, checked, onchange }), h("div", {}, label));
const toggle = (list, x, on) => on ? [...new Set([...list, x])] : list.filter((y) => y !== x);

export async function agentForm(org, { name, from }) {
  const [cat, old] = await Promise.all([api(`/catalogue/${org}`), (name || from) ? api(`/agents/${org}/${name || from}`) : null]);
  const creating = !name;
  const spec = old ? structuredClone(old.spec) : { archetype: "service", image: "", needs: {} };
  const raw = old && await api(`/resources/Agent/${org}/${name || from}`);
  const given = raw ? new Set(raw.yaml.match(/^ {2}[a-z]\w*(?=:)/gm)?.map((x) => x.trim())) : new Set();      // fields git has, not defaults the cluster filled in
  let agentName = name || "", settings = JSON.stringify(spec.settings || {}, null, 2), settingsWrong = "", roles = old?.usedBy ? [...old.usedBy] : null, rolesTouched = false;
  spec.needs = { tools: [...(spec.needs?.tools || [])], models: [...(spec.needs?.models || [])] };
  spec.evals = (spec.evals || []).map((e) => ({ ...e }));
  spec.egress = [...(spec.egress || [])];

  function doc() {
    const s = structuredClone(spec), task = s.archetype === "task";
    if (!s.needs.tools.length) delete s.needs.tools;
    if (!s.needs.models.length) delete s.needs.models;
    s.fallback = Object.fromEntries(Object.entries(s.fallback || {}).filter(([a, b]) => b && (s.needs.models || []).includes(a) && (s.needs.models || []).includes(b)));
    for (const f of ["fallback", "egress", "evals", "settings"]) if (!s[f] || !Object.keys(s[f]).length) delete s[f];
    if (s.archetype !== "service") delete s.replicas;
    if (s.archetype !== "session") { delete s.idle; delete s.retain; }
    if (task) { delete s.evals; delete s.card; } else { delete s.task; delete s.schedule; }
    if (s.card && !s.card.description) delete s.card;
    if (s.port === 8080 && !given.has("port")) delete s.port;
    if (s.resources?.cpu === "1" && s.resources?.memory === "1Gi" && !given.has("resources")) delete s.resources;
    if (s.archetype === "service" && !given.has("archetype") && !creating) delete s.archetype;
    for (const e of s.evals || []) { if (e.minPass === 100) delete e.minPass; if (!e.blocks) delete e.blocks; }
    if (s.task && s.task.result === "/workspace/out" && s.task.retain === "24h" && !given.has("task")) delete s.task;
    return { apiVersion: "loopstrata.org/v1alpha1", kind: "Agent", metadata: { name: agentName, namespace: org }, spec: s };
  }
  const side = review(() => !agentName ? "Give it a name to begin." : !spec.image ? "Choose its image." : settingsWrong || [{ doc: doc(), new: creating }], {
    usedBy: () => spec.archetype === "task" && spec.schedule ? null : rolesTouched ? roles : creating ? roles : null,
    title: () => {
      if (creating) return `Add ${agentName}`;
      const image = cat.images.find((i) => `${i.repository}@${i.digest}` === spec.image);
      return image && spec.image !== old.spec.image ? `${agentName}: use image ${image.tag}` : `Change ${agentName}`;
    },
    done: (made) => go(made.length > 1 ? to("changes") : toChange(made[0].id)),
  });
  const set = (f) => (e) => { f(e.target); side.changed(); };
  const again = (f) => (e) => { f(e.target); side.changed(); draw(); };
  const form = h("form", { onsubmit: (e) => e.preventDefault() });

  function draw() {
    const task = spec.archetype === "task", known = cat.images.some((i) => `${i.repository}@${i.digest}` === spec.image);
    const groups = Map.groupBy(cat.tools, (t) => t.tool);
    redraw(form,
      h("fieldset", {}, h("legend", {}, "The agent"), h("div", { cls: "two" },
        h("label", { cls: "field" }, h("span", {}, "Name"), h("input", { type: "text", value: agentName, disabled: !creating, maxLength: 30, spellcheck: false, placeholder: "returns-helper", oninput: set((t) => { agentName = t.value.trim(); }) }),
          creating && h("span", { cls: "small quiet" }, "Lower case, digits and hyphens. It can't be changed later.")),
        h("label", { cls: "field" }, h("span", {}, "Image"), h("select", { onchange: again((t) => { spec.image = t.value; }) },
          !spec.image && h("option", { value: "" }, "Choose…"), spec.image && !known && h("option", { value: spec.image, selected: true }, old.image),
          cat.images.map((i) => h("option", { value: `${i.repository}@${i.digest}`, selected: spec.image === `${i.repository}@${i.digest}` }, `${i.repository.split("/").slice(1).join("/")}:${i.tag}`))),
          spec.image && h("span", { cls: "small quiet" }, `Pinned to ${spec.image.split("@")[1].slice(0, 19)}…, so a moved tag can't change it.`))),
      !task && h("label", { cls: "field" }, h("span", {}, "What it does"), h("input", { type: "text", maxLength: 1024, value: spec.card?.description || "", placeholder: "Answers questions about orders and returns.", oninput: set((t) => { spec.card = { ...spec.card, description: t.value }; }) }),
        h("span", { cls: "small quiet" }, "The people who use it see this."))),
      h("fieldset", {}, h("legend", {}, "How it works"), h("div", { cls: "kinds" }, WORK.map(([v, label, text]) => pick("radio", "work", v, spec.archetype === v, again(() => { spec.archetype = v; }), h("strong", {}, label), h("div", { cls: "small" }, text)))),
        spec.archetype === "service" && h("label", { cls: "field" }, h("span", {}, "Sandboxes sharing the requests"), h("input", { type: "number", min: 1, max: 20, value: spec.replicas || 1, oninput: set((t) => { const n = +t.value; if (n > 1) spec.replicas = n; else delete spec.replicas; }) })),
        spec.archetype === "session" && h("div", { cls: "two" },
          [["idle", "Sleep after", "15m"], ["retain", "Delete after", "168h"]].map(([f, label, eg]) => h("label", { cls: "field" }, h("span", {}, label), h("input", { type: "text", value: spec[f] || "", placeholder: eg, oninput: set((t) => { if (t.value.trim()) spec[f] = t.value.trim(); else delete spec[f]; }) }), h("span", { cls: "small quiet" }, "Such as 15m or 168h.")))),
        task && [h("div", { cls: "kinds" },
          pick("radio", "start", "person", !spec.schedule, again(() => { delete spec.schedule; }), h("strong", {}, "A person or a Loop starts it"), h("div", { cls: "small" }, "It acts as that person, or as itself in a Loop.")),
          pick("radio", "start", "cron", !!spec.schedule, again(() => { spec.schedule ||= { cron: "0 2 * * *", goal: "" }; }), h("strong", {}, "It starts on a schedule"), h("div", { cls: "small" }, "Nobody asks, so it acts as itself, with only the tools made for that."))),
        spec.schedule && h("div", { cls: "two" }, h("label", { cls: "field" }, h("span", {}, "When (cron, UTC)"), h("input", { type: "text", value: spec.schedule.cron || "", oninput: set((t) => { spec.schedule = { ...spec.schedule, cron: t.value.trim() }; }) })),
          h("label", { cls: "field" }, h("span", {}, "What each run must do"), h("textarea", { rows: 2, oninput: set((t) => { spec.schedule = { ...spec.schedule, goal: t.value }; }) }, spec.schedule.goal)))]),
      h("fieldset", {}, h("legend", {}, "What it needs"), h("p", {}, "Naming something here grants nothing. Rights it lacks are requested from the security owner."),
        h("h3", {}, "Models"), !cat.models.length && h("p", { cls: "quiet" }, "The platform has no models yet. A Platform admin adds them."), h("div", {}, cat.models.map((m) => pick("checkbox", "model", m.name, spec.needs.models.includes(m.name), again((t) => { spec.needs.models = toggle(spec.needs.models, m.name, t.checked); }), h("strong", {}, m.name), h("span", { cls: "small quiet" }, ` from ${m.provider}`)))),
        spec.needs.models.length > 1 && h("div", { cls: "two" }, spec.needs.models.map((m) => h("label", { cls: "field" }, h("span", {}, `If ${m} fails`), h("select", { onchange: set((t) => { spec.fallback = { ...spec.fallback, [m]: t.value }; }) },
          h("option", { value: "" }, "The call fails"), spec.needs.models.filter((x) => x !== m).map((x) => h("option", { value: x, selected: spec.fallback?.[m] === x }, `${x} answers`)))))),
        !cat.tools.length && h("p", { cls: "quiet" }, `${orgName(org)} has no tools yet. `, h("a", { href: toOrg(org, "tool") }, "Connect a tool"), ", or go on without."),
        [...groups].map(([tool, ops]) => h("div", {}, h("h3", {}, tool), h("p", { cls: "small" }, ops[0].description, ops[0].actsAs === "agent" ? " Acts as the agent, whoever asks." : " Acts as the user."),
          ops.map((o) => pick("checkbox", "tool", o.name, spec.needs.tools.includes(o.name), set((t) => { spec.needs.tools = toggle(spec.needs.tools, o.name, t.checked); }), o.name.split(".")[1], " ", effectTag(o.effect))))),
        cat.egress.length > 0 && h("div", {}, h("h3", {}, "Other hosts"), cat.egress.map((e) => pick("checkbox", "egress", e.name, spec.egress.includes(e.name), set((t) => { spec.egress = toggle(spec.egress, e.name, t.checked); }), e.name, h("span", { cls: "small quiet" }, ` ${e.hosts.join(", ")}`))))),
      !(task && spec.schedule) && h("fieldset", {}, h("legend", {}, "Who uses it"), h("p", {}, "A role must also be allowed to use each tool."),
        h("div", {}, cat.roles.map((r) => pick("checkbox", "role", r, !roles || roles.includes(r), set((t) => { rolesTouched = true; roles = toggle(roles || cat.roles, r, t.checked); }), r)))),
      !task && h("fieldset", {}, h("legend", {}, "How it's tested"), !spec.evals.some((e) => e.blocks) && h("p", {}, "Nothing has to pass before this agent goes live."),
        cat.evals.map((ev) => { const cur = spec.evals.find((e) => e.name === ev.name); return h("label", { cls: "field" }, h("span", {}, ev.name), h("span", { cls: "small" }, ev.description), h("select", { onchange: again((t) => {
          spec.evals = spec.evals.filter((e) => e.name !== ev.name); if (t.value) spec.evals.push({ ...cur, name: ev.name, blocks: t.value === "blocks" }); }) },
          h("option", { value: "" }, "Don't run it"), h("option", { value: "reports", selected: cur && !cur.blocks }, "Run it and report"), h("option", { value: "blocks", selected: cur?.blocks }, "Must pass before going live"))); }),
        !cat.evals.length && h("p", { cls: "quiet" }, "This Org has no Evals yet. An Eval is a set of test questions an agent must answer well; its team adds them as YAML.")),
      h("fieldset", {}, h("legend", {}, "Its own settings"), h("label", { cls: "field" }, h("span", {}, "Settings (JSON)"), h("textarea", { cls: "code", rows: Math.min(12, settings.split("\n").length + 1), spellcheck: false, oninput: set((t) => {
        settings = t.value; try { const v = JSON.parse(settings || "{}"); settingsWrong = v && typeof v === "object" && !Array.isArray(v) ? "" : "The settings must be an object: { … }."; spec.settings = v; } catch { settingsWrong = "The settings aren't valid JSON yet."; } }) }, settings),
        h("span", { cls: "small quiet" }, "Given to the agent as AGENT_SETTINGS. Their meaning is up to its image.")),
      h("div", { cls: "two" }, [["cpu", "CPU", "1"], ["memory", "Memory", "1Gi"]].map(([f, label, d]) => h("label", { cls: "field" }, h("span", {}, label), h("input", { type: "text", value: spec.resources?.[f] ?? d, oninput: set((t) => { spec.resources = { cpu: "1", memory: "1Gi", ...spec.resources, [f]: t.value.trim() || d }; }) }))))),
    );
  }
  draw();
  side.changed(true);
  return [...head(creating ? "New agent" : `Edit ${name}`, from ? `Starts as a copy of ${from}.` : creating ? `In ${orgName(org)}. Only the name and the image are required.` : "Nothing changes until the request is approved.", {
    trail: [["Agents", to("agents")], !creating && [name, toAgent({ org, name })]].filter(Boolean), actions: [!creating && h("a", { cls: "button", href: toAgent({ org, name }, "yaml") }, "Edit as YAML")] }), h("div", { cls: "beside" }, form, side.el)];
}

const whence = (r) => r.inGit ? "as it is in git" : "not in git: as the cluster has it";

// A resource to read beside a list or its facts: its YAML, or what its fields mean.
export const yamlPanes = (r) => panes("yaml", [["YAML", yamlView(r.yaml, `${r.kind} ${r.name}`, whence(r))], ["What its fields mean", fieldList(r)]]);

function fieldList(r) {
  const field = (f) => [h("dt", {}, h("code", {}, f.path.split(".").flatMap((x, i) => i ? [".", h("wbr"), x] : [x]))), h("dd", {}, f.description, " ", h("span", { cls: "quiet small" }, f.type + (f.required ? ", required" : "")))];
  const used = r.fields.filter((f) => f.used), others = r.fields.filter((f) => !f.used);
  return h("div", { cls: "scrolls", tabindex: "0", role: "group", "aria-label": "What the fields mean" }, h("dl", { cls: "fields" }, used.flatMap(field)),
    others.length > 0 && h("details", {}, h("summary", {}, `${others.length} more that it doesn't use`), h("dl", { cls: "fields" }, others.flatMap(field))));
}

export async function yamlForm(r) {
  const label = `${r.kind} ${r.name}`, meaning = h("section", { cls: "panel fill" }, h("h2", {}, "What the fields mean"), fieldList(r));
  if (ctx.me.live || !r.inGit) return [h("div", { cls: "split even fill" }, yamlView(r.yaml, label, whence(r)), meaning)];
  const text = h("textarea", { cls: "code", rows: Math.min(34, r.yaml.split("\n").length + 3), spellcheck: false, "aria-label": `${label} as YAML`, value: r.yaml });
  const side = review(() => [{ yaml: text.value }], { title: `Change ${r.kind} ${r.name}`, done: (made) => go(made.length > 1 ? to("changes") : toChange(made[0].id)) });
  text.addEventListener("input", side.changed);
  side.changed(true);
  return [h("div", { cls: "beside" }, h("div", { cls: "stack" }, yamlEdit(text), meaning), side.el)];
}
