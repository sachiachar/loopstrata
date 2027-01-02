// An Org as a picture: who asks, its agents, and what they reach through the gateways. Lines are rights.
import { ctx, effectTag, h, plural, said, state, to, toAgent, toOrg, toResource } from "./ui.js";

const FEW = 5;        // agents that an Org's card names; more are marks
const MOST = 14;      // agents drawn; the rest are a link away
const WORK = { service: "Answers questions", session: "Keeps a conversation", task: "Does a job" };
const PARTS = { history: "History", audit: "Audit record", identity: "Sign-in", knowledge: "Knowledge base", memory: "Memory", code: "Code sandbox", sandboxes: "Sandboxes", state: "Database" };
const RANK = ["failing", "stopped", "waiting", "degraded", "releasing", "live"];
const SVG = "http://www.w3.org/2000/svg";
let picked = null;      // what's selected, kept while the page refreshes itself

export function orgMap(m) {
  const agents = [...m.agents].sort((a, b) => RANK.indexOf(a.state) - RANK.indexOf(b.state) || a.name.localeCompare(b.name)), shown = agents.slice(0, MOST);
  const links = shown.flatMap((a) => [...a.from.map((f) => [f, `agent:${a.name}`, true]), ...a.tools.map((t) => [`agent:${a.name}`, `tool:${t}`, !a.missing.includes(t)]), ...a.models.map((x) => [`agent:${a.name}`, `model:${x}`, !a.missing.includes(x)])]);
  const nodes = new Map(), lines = document.createElementNS(SVG, "svg"), detail = h("div", { cls: "detail", "aria-live": "polite" });
  lines.setAttribute("aria-hidden", "true");
  if (picked && picked.org !== m.org) picked = null;

  const node = (id, kind, title, text) => {
    const b = h("button", { type: "button", cls: "node", "aria-pressed": "false", onclick: () => { picked = picked?.id === id ? null : { org: m.org, id }; light(); tell(); place(); },
      onmouseenter: () => light(id), onmouseleave: () => light(), onfocus: () => light(id), onblur: () => light() }, state(kind, title), text && h("span", { cls: "small quiet" }, text));
    nodes.set(id, b);
    return b;
  };
  const near = (id) => new Set([id, ...links.filter(([a, b]) => a === id || b === id).flatMap(([a, b]) => [a, b])]);

  function light(id = picked?.id) {
    const on = id && nodes.has(id) ? near(id) : null;
    nodes.forEach((b, n) => { b.classList.toggle("dim", !!on && !on.has(n)); b.classList.toggle("lit", n === id); b.setAttribute("aria-pressed", String(picked?.id === n)); });
    lines.querySelectorAll("path").forEach((p) => { const touches = p.dataset.a === id || p.dataset.b === id; p.classList.toggle("dim", !!on && !touches); p.classList.toggle("lit", !!on && touches); });
  }

  function tell() {
    const [kind, ...rest] = (picked?.id || "").split(":"), name = rest.join(":"), box = (title, st, rows, href, label, more) => detail.replaceChildren(h("div", { cls: "row between" }, h("div", { cls: "row" }, h("strong", {}, title), st), h("div", { cls: "row" }, more, href && h("a", { cls: "button", href }, label))),
      h("dl", {}, rows.filter(([, v]) => v).flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])));
    const users = (id) => shown.filter((a) => near(id).has(`agent:${a.name}`)).map((a) => a.name);
    detail.hidden = !nodes.has(picked?.id);
    if (detail.hidden) return;
    if (kind === "agent") {
      const a = shown.find((x) => x.name === name), word = (f) => f === "schedule" ? "its schedule" : f.split(":").slice(1).join(":");
      box(name, state(a.state, a.title), [["What it is", WORK[a.archetype] + (a.revision ? `, v${a.revision} serving` : ", nothing serving yet")], ["Started by", said(a.from.map(word)) || "Nobody yet"], ["Tools", said(a.tools) || "None"], ["Models", said(a.models) || "None"], ["Still lacks", said(a.missing)]], toAgent({ org: m.org, name }), "Open the agent", h("a", { cls: "button", href: toAgent({ org: m.org, name }, "traces") }, "See its traces"));
    } else if (kind === "tool") {
      const t = m.tools.find((x) => x.name === name);
      box(name, state(t.ready ? "live" : "failing", t.ready ? "Published" : "Not answering"), [["Operations", t.operations.map((x) => h("div", { cls: "row" }, x.name, effectTag(x.effect)))], ["Used by", said(users(picked.id)) || "No agent"]], toResource({ kind: t.kind, org: m.org, name: t.resource }), `Open the ${t.kind}`);
    } else if (kind === "model") {
      const x = m.models.find((y) => y.name === name);
      box(name, state(x.ready ? "live" : "failing", x.ready ? "Available" : "Not available"), [["Served by", x.provider], ["Used by", said(users(picked.id))]], toResource({ kind: "Model", name }), "Open the Model");
    } else box(m.sources.find((x) => x.id === picked.id).name, "", [["Starts", said(users(picked.id)) || "No agent yet"]], toOrg(m.org, "rights"), "See what it may do");
  }

  const gateway = (g, what) => h("p", { cls: "via small" }, g ? ["Through ", state(g.ready ? "live" : "failing", g.name), !g.ready && ": not answering"] : `The platform has no ${what} gateway`);
  const column = (title, text, ...inside) => h("div", { cls: "column" }, h("h3", {}, title), text && h("p", { cls: "small quiet" }, text), inside);
  const picture = h("div", { cls: "picture" }, lines,
    column("Who asks", null, m.sources.map((x) => node(x.id, "", x.name, x.what))),
    column("Agents", null, shown.length ? shown.map((a) => node(`agent:${a.name}`, a.state, a.name, `${a.title}${a.revision ? ` · v${a.revision}` : ""}`)) : h("p", { cls: "quiet" }, "No agents yet. ", h("a", { href: toOrg(m.org, "new") }, "Define the first")),
      agents.length > MOST && h("a", { href: to("agents") }, `And ${agents.length - MOST} more`)),
    h("div", { cls: "column reach" },
      h("div", { cls: "group" }, h("h3", {}, "Tools"), gateway(m.gateways.tools, "tool"), m.tools.length ? m.tools.map((t) => node(`tool:${t.name}`, t.ready ? "live" : "failing", t.name, plural(t.operations.length, "operation"))) : h("p", { cls: "quiet" }, "None yet.")),
      h("div", { cls: "group" }, h("h3", {}, "Models"), gateway(m.gateways.models, "model"), m.models.length ? m.models.map((x) => node(`model:${x.name}`, x.ready ? "live" : "failing", x.name, `from ${x.provider || "nowhere"}`)) : h("p", { cls: "quiet" }, "None in use yet."))));

  // Without room for lines, the details open right under what was chosen.
  const place = () => { const b = nodes.get(picked?.id); if (b && getComputedStyle(lines).display === "none") b.after(detail); else picture.after(detail); };

  function draw() {
    const box = picture.getBoundingClientRect();
    lines.replaceChildren();
    place();
    if (!box.width || getComputedStyle(lines).display === "none") return;
    lines.setAttribute("viewBox", `0 0 ${box.width} ${box.height}`);
    for (const [a, b, ok] of links) {
      if (!nodes.has(a) || !nodes.has(b)) continue;
      const p = nodes.get(a).getBoundingClientRect(), q = nodes.get(b).getBoundingClientRect(), path = document.createElementNS(SVG, "path");
      const x1 = p.right - box.left, y1 = p.top + p.height / 2 - box.top, x2 = q.left - box.left, y2 = q.top + q.height / 2 - box.top, mid = (x2 - x1) / 2;
      path.setAttribute("d", `M${x1} ${y1}C${x1 + mid} ${y1} ${x2 - mid} ${y2} ${x2} ${y2}`);
      path.dataset.a = a; path.dataset.b = b;
      if (!ok) path.classList.add("lacking");
      lines.append(path);
    }
    light();
  }
  new ResizeObserver(draw).observe(picture);
  tell(); light();
  const trouble = agents.filter((a) => !["live", "releasing"].includes(a.state)).length;
  return h("section", { cls: "panel map", "aria-label": "Map" }, h("div", { cls: "row between" }, h("h2", {}, ctx.me.orgs.find((o) => o.name === m.org)?.displayName || m.org), h("span", { cls: "small quiet" }, `${plural(agents.length, "agent")}, ${trouble || "none"} in trouble. Choose anything to see what it's connected to.`)),
    picture, detail, h("div", { cls: "base" }, h("h3", {}, h("a", { href: to("platform") }, "Platform")), m.platform.map((p) => h("span", { cls: "part" }, state(p.ready ? "live" : "failing", PARTS[p.part] || p.part), h("span", { cls: "small quiet" }, p.ready ? p.name : `${p.name}: not answering`))),
      m.traces && h("span", { cls: "part" }, state(m.traces.ready ? "live" : "failing", "Traces"), h("span", { cls: "small quiet" }, `${m.traces.name}, the Org's own${m.traces.ready ? "" : ": not answering"}`))),
    links.some(([, , ok]) => !ok) && h("p", { cls: "small key" }, h("span", { cls: "dash" }), "Needed, but not granted yet"));
}

// Several Orgs at once: one card each, with a mark for every agent.
export const orgCards = (orgs, agents, choose) => h("section", { cls: "panel" }, h("h2", {}, "Orgs"), h("div", { cls: "cards" }, orgs.map((o) => {
  const mine = agents.filter((a) => a.org === o.name);
  return h("button", { type: "button", cls: "orgcard", onclick: () => choose(o.name) }, h("strong", {}, o.displayName), mine.length <= FEW ? mine.map((a) => h("span", { cls: "mine" }, state(a.state, a.name), h("span", { cls: "small quiet" }, a.title)))
    : h("span", { cls: "marks", "aria-hidden": "true" }, mine.slice(0, 60).map((a) => h("span", { cls: `state ${a.state}`, title: `${a.name}: ${a.title}` }))),
    h("span", { cls: "small quiet" }, `${plural(mine.length, "agent")}, ${mine.filter((a) => !["live", "releasing"].includes(a.state)).length || "none"} in trouble`), h("span", { cls: "small more" }, "See its map"));
})));
