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

// The day and the time, where "1 day ago" would stand in every row.
const moment = (t) => new Date(typeof t === "string" ? t : t * 1000);
const shown = (t, how) => h("time", { datetime: moment(t).toISOString(), title: `${ago(t)}: ${moment(t).toLocaleString("en-GB", { dateStyle: "long", timeStyle: "long" })}` }, moment(t).toLocaleString("en-GB", { hour: "2-digit", minute: "2-digit", ...how }));
export const clock = (t) => shown(t), when = (t) => shown(t, { day: "numeric", month: "short" });
export function day(t, short) {
  const d = moment(t), back = (n) => { const x = new Date(); x.setDate(x.getDate() - n); return x.toDateString(); };
  return d.toDateString() === back(0) ? "Today" : d.toDateString() === back(1) ? "Yesterday" : d.toLocaleDateString("en-GB", { weekday: short ? "short" : "long", day: "numeric", month: short ? "short" : "long", ...(d.getFullYear() === new Date().getFullYear() ? {} : { year: "numeric" }) });
}

export const state = (kind, text) => h("span", { cls: `state ${kind}` }, text);
export const effectTag = (effect) => effect && h("span", { cls: `tag ${effect}` }, effect === "irreversible" ? "can't be undone" : effect === "reversible" ? "changes, can be undone" : effect === "read" ? "reads" : effect);

// Where there's no room for columns, each row becomes a card and each cell shows its column's name: console.css.
// The roles keep it a table for screen readers either way.
// A table that can get long has an `id`, and then it comes in pages.
const twin = (c) => Array.isArray(c) ? c.map(twin) : c instanceof Node ? c.cloneNode(true) : c;      // to measure: an element can only be in one place
export function table(columns, rows, empty, id) {
  if (!rows.length) return h("p", { cls: "quiet empty" }, empty);
  if (id) return paged(id, rows, (some, copy) => table(columns, copy ? some.map((r) => r.map(twin)) : some));
  return h("div", { cls: "scroll" }, h("table", { role: "table" }, h("thead", { role: "rowgroup" }, h("tr", { role: "row" }, columns.map((c) => h("th", { scope: "col", role: "columnheader" }, c)))),
    h("tbody", { role: "rowgroup" }, rows.map((r) => h("tr", { role: "row" }, r.map((c, i) => h("td", { role: "cell", "data-label": columns[i] }, h("div", {}, c))))))));
}

// A window with room for it shows a whole page at once: lists hold as many rows as fit, and only a long text scrolls, in its own box. The same numbers are in console.css.
const ROOMY = globalThis.matchMedia?.("(min-width: 1100px) and (min-height: 560px)") || {}, PAGER = 46;      // a test has no window

// A long list, a page at a time. Where you are is kept for each address, so a refresh or the way back from an item doesn't lose it.
// `name` keeps one place for several addresses, `at` is the item that must be in sight, and `bare` shows only the first page.
const turned = new Map(), fitted = new Map(), sought = new Map();
export function paged(id, items, draw, { size = 20, name = location.hash, at = -1, bare = false } = {}) {
  const box = h("div", { cls: "paged" }), key = `${name} ${ctx.org} ${id}`;
  const even = () => items.flatMap((_, i) => i % size ? [] : [i]);
  let starts = (ROOMY.matches && fitted.get(key)?.filter((i) => i < items.length)) || even();
  if (at >= 0 && sought.get(key) !== at) { sought.set(key, at); turned.set(key, at); }
  const here = () => Math.max(0, starts.findLastIndex((s) => s <= (turned.get(key) || 0)));
  const show = (n, by) => {
    const last = starts.length - 1, from = starts[n], end = starts[n + 1] ?? items.length;
    if (by) turned.set(key, from);
    const button = (to, label, step, attrs) => h("button", { type: "button", cls: "page", onclick: () => show(to, step), ...attrs }, label);
    const near = [...Array(last + 1).keys()].filter((i) => i === 0 || i === last || Math.abs(i - n) < 2);
    box.replaceChildren(draw(items.slice(from, end)), ...(last && !bare ? [h("nav", { cls: "pages", "aria-label": "Pages" },
      h("span", { cls: "small quiet", role: "status" }, `${from + 1}–${end} of ${items.length}`),
      h("div", { cls: "row" }, button(n - 1, "Previous", "previous", { disabled: n === 0, "data-step": "previous" }),
        near.map((i, x) => [x > 0 && i - near[x - 1] > 1 && h("span", { cls: "quiet", "aria-hidden": "true" }, "…"), button(i, String(i + 1), "number", { "aria-label": `Page ${i + 1}`, "aria-current": i === n ? "page" : null })]),
        button(n + 1, "Next", "next", { disabled: n === last, "data-step": "next" })))] : []));
    if (!by) return;
    if (box.getBoundingClientRect().top < 0) box.scrollIntoView({ block: "start" });
    (box.querySelector(`[data-step=${by}]:not(:disabled)`) || box.querySelector(".page[aria-current]")).focus({ preventScroll: true });
  };
  // Draw every row out of sight, and see how many fit in the room there is.
  const fit = () => {
    const probe = h("div", { cls: "paged probe", "aria-hidden": "true" }, draw(items, true));
    box.append(probe);
    const rows = [...probe.querySelectorAll("tbody > tr, ol > li")].map((r) => r.getBoundingClientRect().height), rest = probe.getBoundingClientRect().height - rows.reduce((a, b) => a + b, 0);
    probe.remove();
    const pack = (room) => { const found = [0]; let used = 0; rows.forEach((r, i) => { if (used + r > room + 1 && i > found.at(-1)) { found.push(i); used = 0; } used += r; }); return found; };
    const room = box.clientHeight - rest, all = pack(room);
    return all.length === 1 || bare ? all : pack(room - PAGER);
  };
  new ResizeObserver(() => {
    if (!box.clientHeight) return;      // not in sight
    const roomy = ROOMY.matches && box.closest("main.fit"), now = roomy ? fit() : even();
    if (roomy) fitted.set(key, now); else fitted.delete(key);
    if (String(now) === String(starts)) return;
    starts = now; show(here());
  }).observe(box);
  show(here());
  return box;
}

// Parts of one box that take turns. Which one is open is kept while the page refreshes itself.
const opened = new Map();
export function panes(id, parts, ...more) {
  parts = parts.filter(Boolean);
  const buttons = parts.map(([label], i) => h("button", { type: "button", cls: "pane-tab", onclick: () => { opened.set(id, i); show(); } }, label)), bodies = parts.map(([, body]) => h("div", { cls: "pane fill" }, body));
  const show = () => { const on = Math.min(opened.get(id) || 0, parts.length - 1); buttons.forEach((b, i) => { if (i === on) b.setAttribute("aria-current", "true"); else b.removeAttribute("aria-current"); bodies[i].hidden = i !== on; }); };
  show();
  return [h("div", { cls: "row between pane-head" }, h("div", { cls: "pane-tabs", role: "group", "aria-label": "Show" }, buttons), more), bodies];
}

// A small drawing beside a word, never instead of one.
const ICONS = { home: "M4 11l8-7 8 7v9h-5v-6H9v6H4z", agents: "M5 9h14v10H5zM12 9V5M9 14h.01M15 14h.01", traces: "M4 6h9M8 12h12M6 18h8", activity: "M3 12h4l3-8 4 16 3-8h4", changes: "M7 4v16M17 4v4c0 5-10 3-10 8", rights: "M12 3l7 3v5c0 5-3 8-7 10-4-2-7-5-7-10V6z",
  orgs: "M5 20V4h9v16M14 9h5v11M3 20h18M8 8h3M8 12h3M8 16h3", platform: "M12 4l8 4-8 4-8-4zM4 12l8 4 8-4M4 16l8 4 8-4", setup: "M4 7h10M18 7h2M4 17h2M10 17h10M16 5v4M8 15v4", resources: "M6 3h8l4 4v14H6zM14 3v4h4M9 12h6M9 16h6" };
export function icon(name) {
  const make = (tag, attrs) => { const el = document.createElementNS("http://www.w3.org/2000/svg", tag); for (const k in attrs) el.setAttribute(k, attrs[k]); return el; };
  const svg = make("svg", { viewBox: "0 0 24 24", class: "icon", "aria-hidden": "true" });
  svg.append(make("path", { d: ICONS[name] }));
  return svg;
}

// The page's title, where it is, and what can be done from it.
export const head = (title, text, { trail = [], actions = [] } = {}) => [
  trail.length > 0 && h("nav", { cls: "trail", "aria-label": "Where you are" }, trail.map(([label, href]) => h("a", { href }, label)), h("span", { "aria-current": "page" }, title)),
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
