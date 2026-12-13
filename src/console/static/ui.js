// Small pieces every page uses. Text always goes in as text, never as HTML.

export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k in el && !["list", "form", "type"].includes(k) && typeof v !== "string") el[k] = v;
    else if (k === "value") el.value = v;
    else el.setAttribute(k === "cls" ? "class" : k, v === true ? "" : v);
  }
  el.append(...children.flat(Infinity).filter((c) => c !== null && c !== undefined && c !== false));
  return el;
}

export class Failure extends Error {
  constructor(message, status, errors) { super(message); this.status = status; this.errors = errors || []; }
}

export async function api(path, body) {
  const r = await fetch("/api" + path, body === undefined ? {} : { method: "POST", headers: { "Content-Type": "application/json", "X-Console": "1" }, body: JSON.stringify(body) })
    .catch(() => { throw new Failure("The console isn't answering. Is it still running?", 0); });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Failure(data.message || "Something went wrong in the console.", r.status, data.errors);
  return data;
}

// Who is signed in, and the Org they look at ("" is all of them).
export const ctx = { me: null, org: "" };
export const go = (address) => { if (location.hash === address) dispatchEvent(new HashChangeEvent("hashchange")); else location.hash = address; };
export const orgName = (name) => ctx.me?.orgs.find((o) => o.name === name)?.displayName || name;

export const CLUSTER = "local";
export const to = (...parts) => "#/" + [CLUSTER, ...parts].map(encodeURIComponent).join("/");
export const toOrg = (org, ...parts) => to("orgs", org, ...parts);      // under "orgs", so an Org may have any name
export const toAgent = (a, tab) => toOrg(a.org, "agents", a.name, ...(tab ? [tab] : []));
export const toChange = (id) => to("changes", id);
export const toResource = (r) => r.kind === "Agent" ? toAgent(r) : to("resources", r.kind, r.org || "-", r.name);

export const said = (names, word = "and") => names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} ${word} ${names.at(-1)}`;
export const plural = (n, one, many) => `${n} ${n === 1 ? one : many || one + "s"}`;

export function ago(t) {
  const s = Date.now() / 1000 - (typeof t === "string" ? Date.parse(t) / 1000 : t);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return plural(Math.floor(s / 3600), "hour") + " ago";
  return plural(Math.floor(s / 86400), "day") + " ago";
}

export const state = (kind, text) => h("span", { cls: `state ${kind}` }, text);
export const effectTag = (effect) => effect && h("span", { cls: `tag ${effect}` }, effect === "irreversible" ? "can't be undone" : effect === "reversible" ? "changes, can be undone" : effect === "read" ? "reads" : effect);

// Where there's no room for columns, each row becomes a card and each cell shows its column's name: console.css.
// The roles keep it a table for screen readers either way.
export function table(columns, rows, empty) {
  if (!rows.length) return h("p", { cls: "quiet empty" }, empty);
  return h("div", { cls: "scroll" }, h("table", { role: "table" }, h("thead", { role: "rowgroup" }, h("tr", { role: "row" }, columns.map((c) => h("th", { scope: "col", role: "columnheader" }, c)))),
    h("tbody", { role: "rowgroup" }, rows.map((r) => h("tr", { role: "row" }, r.map((c, i) => h("td", { role: "cell", "data-label": columns[i] }, h("div", {}, c))))))));
}

// The page's title, where it is, and what can be done from it.
export const head = (title, text, { trail = [], actions = [] } = {}) => [
  trail.length > 0 && h("nav", { cls: "trail", "aria-label": "Where you are" }, trail.map(([label, href]) => h("a", { href }, label))),
  h("div", { cls: "head" }, h("div", {}, h("h1", {}, title), text && h("p", {}, text)), actions.filter(Boolean).length > 0 && h("div", { cls: "row" }, actions))];

// Draw a form again without taking the keyboard away from where it was.
export function redraw(box, ...children) {
  const all = () => [...box.querySelectorAll("input, select, textarea, button")], at = document.activeElement, i = all().indexOf(at), y = scrollY;
  const { id, name, value } = at || {};
  box.replaceChildren(...children.flat(Infinity).filter(Boolean));
  if (i < 0) return;
  const now = (id && document.getElementById(id)) || (name && all().find((e) => e.name === name && e.value === value)) || all()[i];
  now?.focus({ preventScroll: true });
  scrollTo(0, y);
}

let fields = 0;
// A label, its control, what to know about it, and what's wrong with it. `make` gets the attributes that tie them together.
export function field(label, make, { hint, error, optional } = {}) {
  const id = `f${++fields}`, about = [hint && `${id}-hint`, error && `${id}-error`].filter(Boolean).join(" ");
  return h("div", { cls: `field ${error ? "wrong" : ""}` }, h("label", { for: id }, label, optional && h("span", { cls: "quiet optional" }, " (optional)")),
    make({ id, "aria-describedby": about || null, "aria-invalid": error ? "true" : null }), hint && h("span", { cls: "small quiet", id: `${id}-hint` }, hint), error && h("span", { cls: "small error", id: `${id}-error` }, error));
}

// Ask for a reason, or just a confirmation, and then do it.
export function ask({ title, text, reason, button, danger, run }) {
  const why = reason && h("textarea", { rows: 3, "aria-label": reason });
  const box = h("dialog", { "aria-label": title }, h("div", { cls: "stack" }, h("h2", {}, title), [text].flat().map((t) => h("p", {}, t)), why && h("label", { cls: "field" }, h("span", {}, reason), why),
    h("div", { cls: "row" }, action(button, async () => { await run(why?.value); box.close(); }, `button ${danger ? "danger" : "main"}`), h("button", { cls: "button", type: "button", onclick: () => box.close() }, "Cancel"))));
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
}

// Carry on as whoever the next step belongs to. Only the simulation can do this.
export const asPerson = (p, label = `Continue as ${p.name}`, where) => action(label, async () => { await api("/sign-in", { person: p.id }); ctx.me = null; go(where || location.hash); });

export function diff(files) {
  return h("details", {}, h("summary", {}, files.length === 1 ? "See the file" : `See the ${files.length} files`), files.map((f) => [
    h("code", {}, f.path + (f.new ? " (new)" : f.deleted ? " (deleted)" : "")),
    h("pre", { cls: "diff", tabindex: "0" }, f.diff.split("\n").map((l) => h("span", { cls: l.startsWith("@@") ? "at" : l[0] === "+" ? "add" : l[0] === "-" ? "cut" : "" }, l || " "))),
  ]));
}

export const effects = (list) => h("ul", { cls: "effect" }, list.map((e) => h("li", { cls: e.level }, e.text)));
export const problems = (title, list, kind = "bad") => list.length > 0 && h("div", { cls: `note ${kind}`, role: kind === "bad" ? "alert" : null }, h("div", {}, h("strong", {}, title), h("ul", {}, list.map((x) => h("li", {}, x)))));

// A button that can't be pressed twice, and shows what went wrong next to itself.
export function action(label, run, cls = "button") {
  const wrong = h("span", { role: "alert", cls: "small" });
  const b = h("button", { type: "button", cls, onclick: async () => {
    b.disabled = true; wrong.textContent = "";
    try { await run(); } catch (e) { wrong.textContent = [e.message, ...(e.errors || [])].join(" "); }
    b.disabled = false;
  } }, label);
  return h("span", { cls: "row" }, b, wrong);
}
