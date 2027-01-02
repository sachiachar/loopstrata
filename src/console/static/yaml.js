// YAML in colour: names, text, numbers and comments each look different. It reads a file piece by piece and changes none of it.
import { h } from "./ui.js";

const NAME = /(?:"(?:\\.|[^"\\])*"|'(?:''|[^'])*'|[^\s#{}[\],"'&*!|>%@`-][^#{}[\],]*?|-[^\s#{}[\],][^#{}[\],]*?)(?=\s*:(?:\s|$))/y;
const QUOTED = /"(?:\\.|[^"\\])*"?|'(?:''|[^'])*'?/y;
const VALUE = /^(?:true|false|null|~|[-+]?\d[\d_]*(?:\.\d+)?(?:[eE][-+]?\d+)?)$/;

// Each line as pieces of [what it is, text]: name, text, value, note, mark, or "" for the rest. Joined, they are the line again.
export function pieces(text) {
  let depth = 0, block = null, open = "";       // inside { } or [ ]; inside a block of text; inside a quote that goes on
  return text.split("\n").map((line) => {
    const out = [], put = (kind, s) => s && out.push([kind, s]), indent = line.search(/\S/);
    if (block !== null) {
      if (indent < 0 || indent > block) { put("text", line); return out; }
      block = null;
    }
    let i = 0;
    if (open) {
      const end = line.indexOf(open);
      if (end < 0) { put("text", line); return out; }
      put("text", line.slice(0, end + 1)); i = end + 1; open = "";
    }
    const take = (re) => { re.lastIndex = i; const m = re.exec(line)?.[0]; if (m) i += m.length; return m; };
    while (i < line.length) {
      const c = line[i], space = take(/\s+/y);
      if (space) { put("", space); continue; }
      if (c === "#" && (i === 0 || /\s/.test(line[i - 1]))) { put("note", line.slice(i)); break; }
      const name = take(NAME);
      if (name) { put("name", name); put("", take(/\s+/y)); put("mark", take(/:/y)); continue; }
      if (c === '"' || c === "'") {
        const s = take(QUOTED);
        if (s.length < 2 || s.at(-1) !== c) open = c;
        put("text", s); continue;
      }
      if ("{[".includes(c) || (depth && "}],".includes(c))) { depth += "{[".includes(c) ? 1 : c === "," ? 0 : -1; put("mark", c); i++; continue; }
      const dash = take(/(?:---|\.\.\.)$|-(?=\s|$)/y);
      if (dash) { put("mark", dash); continue; }
      const start = depth === 0 && take(/[|>][-+\d]*(?=\s*(?:#|$))/y);
      if (start) { put("mark", start); block = indent; continue; }
      const word = take(depth ? /(?:(?!\s#)[^,{}[\]])+/y : /(?:(?!\s#).)+/y) || line[i++], rest = word.trimEnd();
      put(VALUE.test(rest) ? "value" : "", rest); put("", word.slice(rest.length));
    }
    return out;
  });
}

const drawn = (line) => line.map(([kind, s]) => kind ? h("span", { cls: `y-${kind}` }, s) : s);

// To read: numbered lines that wrap under themselves, so nothing is out of sight.
export function yamlView(text, label, note) {
  const copy = h("button", { cls: "button small", type: "button", onclick: async () => {
    try { await navigator.clipboard.writeText(text); copy.textContent = "Copied"; } catch { copy.textContent = "Can't copy here"; }
    setTimeout(() => { copy.textContent = "Copy"; }, 2000);
  } }, "Copy");
  return h("div", { cls: "yaml" }, h("div", { cls: "yaml-head" }, h("span", { cls: "small quiet" }, label, note && ` · ${note}`), copy), h("pre", { tabindex: "0", "aria-label": `${label} as YAML` }, h("code", {}, pieces(text.replace(/\n+$/, "")).map((l, n) => {
    const words = h("span", { cls: "yaml-text" }, drawn(l), "\n");
    words.style.setProperty("--in", `${l.map(([, s]) => s).join("").search(/\S|$/) + 2}ch`);
    return h("span", { cls: "yaml-line" }, h("span", { cls: "yaml-number", "aria-hidden": "true", "data-n": String(n + 1) }), words);
  }))));
}

// To change: the same colours behind a text box whose own letters can't be seen.
export function yamlEdit(box) {
  const behind = h("pre", { "aria-hidden": "true" }), follow = () => { behind.scrollTop = box.scrollTop; behind.scrollLeft = box.scrollLeft; };
  const draw = () => { behind.replaceChildren(...pieces(box.value).flatMap((l) => [...drawn(l), "\n"]), " "); follow(); };
  box.addEventListener("input", draw); box.addEventListener("scroll", follow);
  draw();
  return h("div", { cls: "yaml-edit" }, behind, box);
}
