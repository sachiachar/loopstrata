// The console's frame: signing in, finding your way, and keeping the page up to date. The pages are in pages.js and setup.js.
import { action, api, ask, CLUSTER, ctx, go, h, icon, orgName, to, toOrg } from "./ui.js";
import { activity, agent, agents, change, changes, guide, home, orgs, platform, resources, rights } from "./pages.js";
import { agentForm } from "./form.js";
import { trace, traces } from "./traces.js";
import { connectForm, forget, modelForm, orgWizard, platformWizard, setupPage, toolForm } from "./setup.js";

const app = document.getElementById("app"), NAME = "loopstrata";
const brand = () => [h("b", {}, "loop"), "strata"], logo = () => h("img", { src: "logo.svg", alt: "" });
let shown = {}, frame, timer;

// --- the simulation ---

async function simulation() {
  const d = await api("/simulation"), box = h("dialog", { "aria-label": "Simulation" });
  const turn = (fault, target) => async (e) => { await api("/simulation", { fault, target, on: e.target.checked }); shown = {}; render(); };
  const check = (label, on, f) => h("label", { cls: "pick" }, h("input", { type: "checkbox", checked: on, onchange: f }), h("div", {}, label));
  const part = (title, list) => list.length > 0 && [h("h3", {}, title), h("div", { cls: "kinds" }, list)];
  box.append(h("div", { cls: "stack" }, h("h2", {}, "Make something go wrong"), h("p", {}, "The platform behind this console is simulated. Switch on a fault to see how the console explains it."),
    !d.providers.length && h("p", { cls: "quiet" }, "Nothing can go wrong yet: connect the platform first."),
    part("A provider stops answering", d.providers.map((p) => check(p.name, p.down, turn("provider", p.name)))),
    part("An Org's trace store stops answering", d.stores.map((s) => check(orgName(s.org), s.down, turn("provider", s.name)))),
    part("The next release fails its Evals", d.agents.filter((a) => a.gate).map((a) => check(a.name, a.fails, turn("gate", `${a.org}/${a.name}`)))),
    part("Someone stops an agent with kubectl", d.agents.map((a) => check(a.name, a.held, turn("hold", `${a.org}/${a.name}`)))),
    h("div", { cls: "row" }, h("button", { cls: "button main", type: "button", onclick: () => box.close() }, "Done"), h("button", { cls: "button", type: "button", onclick: () => { box.close(); signIn(); } }, "Start over…"))));
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
}

async function enter(person, where) {
  await api("/sign-in", { person });
  Object.assign(ctx, { me: null, org: "", want: null });
  frame = null;
  go(where);
}

async function signIn() {
  ++turn; clearTimeout(timer);
  const d = await api("/people");
  if (d.simulated === false) { await api("/sign-in", { person: d.people[0].id }); ctx.me = null; return render(); }      // a real platform: nobody to choose
  frame = null; document.title = `Start · ${NAME}`;
  const begin = (start, then) => async () => { await api("/simulation/start", { start }); forget(); await then(); };
  const choose = (start, then) => () => d.changed ? ask({ title: "Start over?", text: "Everything made since the last start is thrown away.", button: "Start over", danger: true, run: begin(start, then) }) : begin(start, then)();
  const option = (start, title, text, then) => h("div", { cls: `option ${d.start === start ? "on" : ""}` }, h("h3", {}, title), h("p", {}, text),
    d.start === start ? h("p", { cls: "small strong" }, "✓ This is what's running now") : action(start === "demo" ? "Load the demo" : "Start empty", choose(start, then)));
  app.replaceChildren(h("header", { cls: "hero" }, h("div", {}, h("div", { cls: "brand" }, logo(), h("span", { cls: "name" }, h("span", { "aria-label": NAME }, brand()))),
    h("div", { cls: "words" }, h("h1", {}, "The agent loop & strata platform"), h("p", {}, "Define agents, see how they're doing, stop them, and know who may do what. The platform here is simulated: no agent runs, and nothing outside this machine changes.")))), h("main", { cls: "signin" },
    !d.start && h("div", { cls: "note bad", role: "alert" }, h("div", {}, h("strong", {}, "The console was updated, but its server is still the old one."), h("p", {}, "Stop it and start it again, then reload this page."))),
    h("h2", {}, "1. What to start with"), h("div", { cls: "options" }, option("demo", "Explore the demo", "A made-up shop, Acme Retail, with six agents already running.", signIn), option("empty", "Set up your own", "Nothing is there yet. You connect a platform and add an Org, step by step.", () => enter("priya", to("setup")))),
    h("h2", {}, "2. Who to be"), h("p", {}, "Each person sees and may do different things. There's no password, and you can switch at any time."),
    h("div", { cls: "people" }, d.people.map((p) => h("button", { type: "button", onclick: () => enter(p.id, d.start === "empty" && p.id === "priya" ? to("setup") : to("home")) }, h("strong", {}, p.name), h("span", {}, p.title), h("span", { cls: "small quiet" }, p.does))))));
  scrollTo(0, 0);
}

// --- the frame ---

function choose(name) { ctx.org = name; frame = null; go(to("home")); }

function buildFrame() {
  const one = ctx.org || ctx.me.orgs[0]?.name;
  const groups = [["Monitor", [["home", "Overview", to("home")], ["agents", "Agents", to("agents")], ["traces", "Traces", to("traces")], !ctx.me.live && ["changes", "Changes", to("changes")], ["activity", "Activity", to("activity")]]],
    ["Configure", [["orgs", "Orgs", to("orgs")], one && ["rights", "Rights", toOrg(one, "rights")], ["platform", "Providers and models", to("platform")], !ctx.me.live && ["setup", "Set up", to("setup")], ["resources", "All resources", to("resources")]]]];
  const nav = h("nav", { cls: "side", id: "menu", "aria-label": "Console" }, groups.map(([title, links]) => h("div", {}, h("h2", {}, title), links.filter(Boolean).map(([id, label, href]) => h("a", { href, "data-page": id }, icon(id), h("span", {}, label))))));
  const guideLink = h("a", { cls: "guide", href: to("guide"), "data-page": "guide" }, "Guide");
  const menu = h("button", { cls: "button menu", type: "button", "aria-expanded": "false", "aria-controls": "menu", onclick: () => open(!nav.classList.contains("open")) }, "Menu");
  const open = (on) => { nav.classList.toggle("open", on); menu.setAttribute("aria-expanded", String(on)); menu.firstChild.data = on ? "Close" : "Menu"; };
  const main = h("main", { tabindex: "-1", id: "main" }), many = ctx.me.orgs.length > 1;
  const pick = h("select", { "aria-label": "Org", onchange: (e) => { const on = location.hash.split("/"); ctx.org = e.target.value; frame = null; go(on[2] === "orgs" && on[4] === "rights" && ctx.org ? toOrg(ctx.org, "rights") : on[2] === "orgs" ? to("home") : location.hash); } },
    many && h("option", { value: "", selected: !ctx.org }, "All Orgs"), ctx.me.orgs.map((o) => h("option", { value: o.name, selected: o.name === ctx.org }, o.displayName)));
  frame = { nav, guideLink, main, open, org: ctx.org, me: JSON.stringify(ctx.me) };
  nav.addEventListener("click", (e) => { if (e.target.closest("a")) open(false); });
  addEventListener("keydown", (e) => { if (e.key === "Escape") frame?.open(false); });
  app.replaceChildren(h("div", { id: "frame" }, h("a", { cls: "skip", href: "#main", onclick: (e) => { e.preventDefault(); main.focus(); } }, "Skip to the page"),
    ctx.me.live ? ctx.me.live.problem && h("div", { cls: "simulated stale", role: "alert" }, h("span", {}, ctx.me.live.problem))
      : h("div", { cls: "simulated" }, h("span", {}, "Simulated platform", h("span", { cls: "long" }, ": no agent runs, and nothing outside this machine changes")), h("button", { cls: "plain", type: "button", onclick: simulation }, "Make something go wrong")),
    h("header", { cls: "top" }, menu, h("a", { cls: "name", href: to("home"), "aria-label": `${NAME}: overview` }, logo(), h("span", {}, brand())), ctx.me.orgs.length > 0 && h("label", { cls: "row scope" }, h("span", { cls: "quiet" }, "Org"), pick),
      h("span", { cls: "push row who" }, ctx.me.live ? h("span", { cls: "row", title: "This console only reads. Changes go through git." }, h("span", { cls: `badge ${ctx.me.live.problem ? "stale" : ""}` }, ctx.me.live.problem ? "Not up to date" : "Live"), h("strong", {}, ctx.me.live.cluster), h("span", { cls: "quiet long" }, "Read only"))
        : [h("span", {}, ctx.me.name), h("button", { cls: "plain", type: "button", onclick: signIn }, "Switch person")], guideLink)), nav, main));
}

const gone = async () => { throw Object.assign(new Error("There's no such page."), { status: 404 }); };
function page() {
  const [cluster, a, b, c, d] = location.hash.replace(/^#\//, "").split("/").map(decodeURIComponent);
  if (!a || cluster !== CLUSTER || a === "home") return ["home", () => home(choose)];
  if (ctx.me.live && (["changes", "setup"].includes(a) || ["new", "tool"].includes(c) || location.hash.split("/")[6] === "edit")) return ["", gone];
  if (a === "agents") return ["agents", () => agents(b)];
  if (a === "activity") return ["activity", () => activity(b)];
  if (a === "traces") return ["traces", () => traces(b)];
  if (a === "changes") return ["changes", b ? () => change(b) : changes];
  if (a === "setup") return ["setup", { platform: () => platformWizard(c), org: () => orgWizard(c), connect: connectForm, model: modelForm }[b] || (b ? gone : setupPage)];
  if (a === "resources") return ["resources", () => resources(b, c, d)];
  if (a === "orgs" && b) {
    if (ctx.org && ctx.org !== b && ctx.me.orgs.some((o) => o.name === b)) { ctx.org = b; buildFrame(); shown = {}; }
    if (c === "agents" && d) return ["agents", () => agent(b, d, location.hash.split("/")[6])];
    if (c === "traces" && d) return ["traces", () => trace(b, d)];
    if (c === "new") return ["agents", async () => ({ view: await agentForm(b, { from: d }) })];
    if (c === "tool") return ["setup", () => toolForm(b)];
    if (c === "rights") return ["rights", () => rights(b)];
    return ["", gone];
  }
  const plain = { platform, guide, orgs: () => orgs(choose) };
  return plain[a] ? [a, plain[a]] : ["", gone];
}

let turn = 0;
async function render() {
  const mine = ++turn, address = location.hash;
  clearTimeout(timer);
  try {
    const me = await api("/me");
    if (mine !== turn) return;
    if (!ctx.me || JSON.stringify(me) !== frame?.me) {      // signed in, or the Orgs changed
      ctx.me = me;
      if (ctx.want && me.orgs.some((o) => o.name === ctx.want)) { ctx.org = ctx.want; ctx.want = null; }
      if (!me.orgs.some((o) => o.name === ctx.org)) ctx.org = me.orgs.length === 1 ? me.orgs[0].name : "";
      frame = null;
    }
    if (!frame) { buildFrame(); shown = {}; }
    const [id, make] = page(), p = await make();
    const needs = p.needs ?? (await api(`/home${ctx.org ? `?org=${encodeURIComponent(ctx.org)}` : ""}`)).needs.length;
    if (mine !== turn) return;
    [...frame.nav.querySelectorAll("a"), frame.guideLink].forEach((a) => {
      if (a.dataset.page === id) a.setAttribute("aria-current", "page"); else a.removeAttribute("aria-current");
      if (a.dataset.page === "home") a.replaceChildren(...[...a.children].slice(0, 2), ...(needs ? [h("span", { cls: "count", "aria-label": `${needs} need you` }, String(needs))] : []));
    });
    const data = p.data && JSON.stringify(p.data), fresh = shown.address !== address;
    const busy = frame.main.contains(document.activeElement) && document.activeElement.matches("input, select, textarea");
    if (fresh || !p.live || (data !== shown.data && !busy)) {
      const open = [...frame.main.querySelectorAll("details")].map((x) => x.open), focus = fresh ? -1 : [...frame.main.querySelectorAll("a, button, summary")].indexOf(document.activeElement);
      frame.main.classList.toggle("fit", !!p.fit);
      frame.main.replaceChildren(...p.view.flat(Infinity).filter(Boolean));
      p.after?.(frame.main);
      if (fresh) {
        scrollTo(0, 0);
        const list = to("resources"), row = shown.address?.startsWith(list) && address.startsWith(list) && frame.main.querySelector(".picks [aria-current]");      // the next one of a list: stay in the list
        if (row) row.focus({ preventScroll: true });
        else if (shown.address) frame.main.focus({ preventScroll: true });      // a new page: keyboards and screen readers start at its top
        document.title = `${frame.main.querySelector("h1")?.textContent || ""} · ${NAME}`;
      } else {
        frame.main.querySelectorAll("details").forEach((x, i) => { x.open = !!open[i]; });
        if (focus >= 0) [...frame.main.querySelectorAll("a, button, summary")][focus]?.focus({ preventScroll: true });
      }
      shown = { address, data };
    }
    if (p.live) timer = setTimeout(render, 1500);
  } catch (e) {
    if (mine !== turn) return;
    if (e.status === 401) return signIn();
    if (!e.status && e.status !== 0) console.error(e);
    frame?.main.classList.remove("fit");
    if (frame) frame.main.replaceChildren(h("h1", {}, e.status === 404 ? "Not here" : "Something went wrong"), h("p", { role: "alert" }, e.message), h("p", {}, h("a", { href: to("home") }, "Go to the overview")));
    else app.replaceChildren(h("main", { cls: "signin" }, h("p", { role: "alert" }, e.message)));
    shown = {};
    if (e.status === 0) timer = setTimeout(render, 3000);
  }
}
addEventListener("hashchange", render);
render();
