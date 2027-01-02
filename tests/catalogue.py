"""Writes docs/TESTS.md: every test, what it proves, and how it runs. The words come from the comment beside each test.

  python3 tests/catalogue.py           write, and say how many tests there are
  python3 tests/catalogue.py --check   fail if a test has no description, or if the file is out of date

A line in a test's comment can say what the code doesn't show:

  // Rule: docs/CONTROLLER.md#the-owner-mark                   the rule or the promise that the test proves. There can be more than one
  // Runs with: agentgateway (tests/agentgateway/README.md)    a real product, and its results. Without this line, a test may not skip itself
  // Not a test: it is the server                              at its start, and only in a folder for real products: a stand-in that a script starts

Only the folders and files in PARTS are in it so far. To add one, describe its tests and add a line there.
"""
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
OUT = ROOT / "docs/TESTS.md"
CONTROLLER = "src/controller/"
DRIVERS = CONTROLLER + "drivers/"
LOOPS = CONTROLLER + "loops/"

# A folder with tests, or one file of it, its part, and for a run with real products: which, with a link to the results.
PARTS = [
    (CONTROLLER + "cmd/controller/", "The controller's program", ""),
    (CONTROLLER + "engine/", "What every loop uses", ""),
    (CONTROLLER + "status/", "What every loop uses", ""),
    (CONTROLLER + "proxies/", "What every loop uses", ""),
    (CONTROLLER + "checks/", "The checks of resources", ""),
    (CONTROLLER + "catalogue/", "The checks of resources", ""),
    (CONTROLLER + "api/v1alpha1/", "The types of the API", ""),
    (CONTROLLER + "reader/", "The reader", ""),
    (CONTROLLER + "cmd/reader/", "The reader", ""),
    (CONTROLLER + "routes/", "What the controller shares with the other programs", ""),
    (CONTROLLER + "follow/", "What the controller shares with the other programs", ""),
    (DRIVERS, "What every driver uses", ""),
    (DRIVERS + "kubelog/", "What every driver uses", ""),
    (DRIVERS + "gateways/agentgateway/", "The driver for agentgateway", ""),
    (DRIVERS + "gateways/agentgateway/cluster/", "The driver for agentgateway", ""),
    (DRIVERS + "gateways/agentgateway/try/", "The driver for agentgateway",
     "agentgateway, and in some steps Keycloak, Langfuse and Substrate ([agentgateway's results](../tests/agentgateway/README.md), [two customers](../tests/two-customers/README.md#results))"),
    (DRIVERS + "identity/keycloak/", "The driver for Keycloak", ""),
    (DRIVERS + "identity/keycloak/try/", "The driver for Keycloak", "Keycloak ([results](../tests/keycloak/README.md#results))"),
    (DRIVERS + "modelservices/", "The drivers for model services", ""),
    (DRIVERS + "sandboxes/substrate/", "The driver for Substrate", ""),
    (DRIVERS + "traces/langfuse/", "The driver for Langfuse", ""),
    (DRIVERS + "traces/langfuse/try/", "The driver for Langfuse", "Langfuse ([results](../tests/langfuse/README.md#results))"),
] + [(f"{LOOPS}{name}_test.go", part, "") for part, names in {
    "All loops together": "whole",
    "The loops of Platform, Model and EgressProfile": "platform model egressprofile",
    "The loop of an Org": "org crash signin signin_internal traces",
    "The loop of a Tool": "tool toolkeys mcp documents",
    "The loop of an AccessPolicy": "accesspolicy",
    "The loop of the gateways": "gateways gateways_internal removals",
    "The loop of an Agent": "agent egresskeys reach release release_internal events events_internal",
    "What goes when a resource is deleted": "deletion orggone leftover",
}.items() for name in names.split()]
ALL_OF = [CONTROLLER]        # in these, each file with tests must be in PARTS, or its folder

UNIT = "Unit tests, with stand-ins. They run on each pull request that changes code"
COMPONENT = "Component tests, with a real API server and stand-ins for the products. They run on each pull request that changes code"
REAL = "Integration tests, with a real product. A person starts them"

TEST = re.compile(r"^func ((?:Test|Fuzz|Benchmark)(?![a-z])\w*)\(")
FUNC = re.compile(r"^func (\w+)\(")
API_SERVER = re.compile(r"\bcluster\.(?:Admin|Controller|Git|Start|Status)\b")
STEP = re.compile(r'(?:case |[{\s])("[a-z-]+"|\w+Step):\s*(?:func\(\w+ \*\w+\) \{ )?(\w+)')       # case "x": x(t)   and   "x": x
NAMED = re.compile(r'\b(?:step|t\.Run)\("((?:[^"\\]|\\.)+)", ')
FENCE = re.compile(r"^```.*?^```", re.M | re.S)


def anchors(f):
    """The anchors that GitHub gives a document's headings."""
    found = re.findall(r"^#+ (.+)$", FENCE.sub("", f.read_text()), re.M)
    return {re.sub(r"[^\w\- ]", "", h.lower()).replace(" ", "-") for h in found}


def leads(rule, root):
    path, _, anchor = rule.partition("#")
    return (root / path).is_file() and (not anchor or anchor in anchors(root / path))


def functions(text):
    """Each function of a Go file: its name, its comment without the slashes, and its code."""
    lines = text.split("\n")
    for i, line in enumerate(lines):
        if not (m := FUNC.match(line)):
            continue
        start, end = i, i
        while start and lines[start - 1].startswith("//"):
            start -= 1
        while not line.endswith("}") and lines[end] != "}":
            end += 1
        yield m[1], [c[2:].strip() for c in lines[start:i]], "\n".join(lines[i:end + 1])


def described(comment):
    """The first paragraph, the rules, and the real product."""
    first, rules, real = [], [], ""
    over = False
    for line in comment:
        if line.startswith("Rule: "):
            rules.append(line.removeprefix("Rule: "))
        elif line.startswith("Runs with: "):
            real = line.removeprefix("Runs with: ")
        elif not line:
            over = bool(first)
        elif not over:
            first.append(line)
    return " ".join(first), rules, real


def steps(found, texts):
    """The steps of a run with a real product. A script names the step, and the test calls its function: each is an entry of its own."""
    consts = dict(re.findall(r'^const (\w+) = "([^"]+)"', "\n".join(texts), re.M))
    out = {}
    for name, comment, code in found:
        if TEST.match(f"func {name}(") and not stand_in(comment):
            for step, does in STEP.findall(code):
                if does in {n for n, _, _ in found}:
                    out.setdefault(does, []).append(consts.get(step, step.strip('"')))
    return out


def stand_in(comment):
    return bool(comment) and comment[0].startswith("Not a test: ")


def read(root=ROOT, parts=PARTS, all_of=ALL_OF):
    """All entries, and what's wrong."""
    entries, wrong = [], []
    for folder in all_of:
        for f in sorted((root / folder).rglob("*_test.go")):
            path = str(f.relative_to(root))
            if not {path, path.rsplit("/", 1)[0] + "/"} & {p for p, _, _ in parts} and any(TEST.match(f"func {n}(") and n != "TestMain" for n, _, _ in functions(f.read_text())):
                wrong.append(f"{path} has tests, and isn't in PARTS of tests/catalogue.py")
    for folder, part, product in parts:
        files = {f: list(functions(f.read_text())) for f in (sorted((root / folder).glob("*_test.go")) if folder.endswith("/") else [root / folder]) if f.is_file()}
        if not files:
            wrong.append(f"{folder} is in PARTS of tests/catalogue.py, and has no tests")
        every = [x for found in files.values() for x in found]
        called = steps(every, [f.read_text() for f in files]) if product else {}
        for f, found in files.items():
            path = str(f.relative_to(root))
            for name, comment, code in found:
                if name == "TestMain" or not TEST.match(f"func {name}(") and name not in called:
                    continue
                if product and stand_in(comment):
                    continue
                text, rules, real = described(comment)
                if name in called:
                    text = text.removeprefix(name).lstrip(": ")
                    text = text[:1].upper() + text[1:] if "." not in text.split(" ")[0] else text        # but not run.sh
                if len(text.split()) < 4:
                    wrong.append(f"{path}: {name} has no description. Say in its comment what must be true")
                if "t.Skip(" in code and not (real or product):
                    wrong.append(f"{path}: {name} can skip itself. Say with which real product it runs, in a line `// Runs with: `")
                wrong += [f"{path}: {name} names the rule {r}, which doesn't exist" for r in rules if not leads(r, root)]
                if real:
                    product_name, _, results = real.removesuffix(")").partition(" (")
                    if not leads(results, root):
                        wrong.append(f"{path}: {name} names no results: `// Runs with: <product> (<document>)`")
                    real = f"{product_name} ([results]({relative(results)}))"
                kind = REAL if real or product else COMPONENT if API_SERVER.search(f.read_text()) else UNIT
                entries.append({"names": called.get(name, [name]), "step": name in called, "file": path, "part": part, "kind": kind, "text": text, "rules": rules, "real": real or product,
                                "named": [n.replace("\\", "") for n in NAMED.findall("\n".join(c for _, _, c in every))] if product and not called else []})
    return entries, wrong


def cell(text):
    """Text for a table: `<` and `|` stand for themselves, but not between backticks."""
    return "".join(p if i % 2 else p.replace("<", "&lt;") for i, p in enumerate(re.split(r"(`[^`]*`)", text))).replace("|", "\\|")


def relative(path):
    return path.removeprefix("docs/") if path.startswith("docs/") else "../" + path


def linked(rule):
    path, _, anchor = rule.partition("#")
    return f"[{pathlib.Path(path).name}{': ' + anchor.replace('-', ' ') if anchor else ''}]({relative(rule)})"


def named(e):
    return f"[{'the step ' if e['step'] else ''}{' and '.join(f'`{n}`' for n in e['names'])}](../{e['file']})"


def render(entries):
    out = ["""<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The tests

Generated by [tests/catalogue.py](../tests/catalogue.py) from the comment beside each test: don't edit it.

**It isn't complete yet.** It has the controller's tests, in Go. [Issue 425](https://github.com/sachiachar/loopstrata/issues/425) adds the others, a folder at a time.

- A *stand-in* is a small program that plays a product. It shows what our code does, and not what the product does.
- A test with a real product doesn't run in CI. Its results have a date and a version.
- The kind goes by the file. So a file of component tests can also have a test that needs no API server.
- A test whose name begins with `Fuzz` tries fixed inputs on each pull request, and [random ones each night](VULNERABILITIES.md#flaws-in-our-own-code).
- [The last section](#the-rules-and-their-tests) lists the tests for each rule. A rule that isn't there has no test that names it.
"""]
    for part in dict.fromkeys(e["part"] for e in entries):
        out.append(f"## {part}\n")
        for kind in (UNIT, COMPONENT, REAL):
            if not (here := [e for e in entries if (e["part"], e["kind"]) == (part, kind)]):
                continue
            title, rest = kind.split(",", 1)
            products = {e["real"] for e in here}
            real = len(products) > 1        # else one line says it for all
            only = f" The product: {products.pop()}." if kind == REAL and not real else ""
            out.append(f"### {part}: {title[0].lower()}{title[1:]}\n\n{rest.strip()[0].upper()}{rest.strip()[1:]}.{only}\n")
            out.append("| Test | What it proves | Rule |" + (" Real product |" if real else "") + "\n|---|---|---|" + ("---|" if real else ""))
            for e in here:
                text = cell(e["text"]) + (" Its steps: " + "; ".join(cell(n) for n in e["named"]) + "." if e["named"] else "")
                out.append(f"| {named(e)} | {text} | {', '.join(map(linked, e['rules']))} |" + (f" {e['real']} |" if real else ""))
            out.append("")
    out.append("## The rules and their tests\n\n| Rule | Tests |\n|---|---|")
    for rule in sorted({r for e in entries for r in e["rules"]}):
        out.append(f"| {linked(rule)} | {', '.join(named(e) for e in entries if rule in e['rules'])} |")
    return "\n".join(out) + "\n"


def main(args):
    if args not in ([], ["--check"]):
        sys.exit(__doc__)
    entries, wrong = read()
    text = render(entries)
    if args and (not OUT.exists() or OUT.read_text() != text):
        wrong.append("docs/TESTS.md is out of date: run `python3 tests/catalogue.py`")
    if wrong:
        sys.exit("\n".join(wrong))
    if not args:
        OUT.write_text(text)
    print(f"{len(entries)} tests and steps are described, {sum(bool(e['rules']) for e in entries)} of them name a rule")


if __name__ == "__main__":
    main(sys.argv[1:])
