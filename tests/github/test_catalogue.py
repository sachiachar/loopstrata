"""tests/catalogue.py: is every test described and in docs/TESTS.md, and does the script see what's wrong?"""
import subprocess
import sys

import pytest

sys.path.insert(0, __file__.rsplit("/github/", 1)[0])
import catalogue  # noqa: E402

GOOD = """package x

// A test in two
// lines, with <org> and a|b.
//
// More, for who reads the code.
//
// Rule: RULES.md#the-rule
func TestGood(t *testing.T) {
	x()
}
"""


def made(tmp_path, text, product="", name="a/x_test.go"):
    (tmp_path / "RULES.md").write_text("# The rule\n")
    f = tmp_path / name
    f.parent.mkdir(parents=True, exist_ok=True)
    f.write_text(text)
    return catalogue.read(tmp_path, [("a/", "Part", product)], ["a/"])


def test_every_test_is_described_and_the_file_is_up_to_date():
    done = subprocess.run([sys.executable, catalogue.__file__, "--check"], capture_output=True, text=True)
    assert done.returncode == 0, done.stderr


def test_an_entry_has_the_first_paragraph_and_the_rule(tmp_path):
    [e], wrong = made(tmp_path, GOOD)
    assert wrong == [] and e["text"] == "A test in two lines, with <org> and a|b." and e["rules"] == ["RULES.md#the-rule"] and e["kind"] == catalogue.UNIT
    text = catalogue.render([e])
    assert "A test in two lines, with &lt;org> and a\\|b." in text
    assert text.count("[RULES.md: the rule](../RULES.md#the-rule)") == 2        # beside the test, and in the list of rules


@pytest.mark.parametrize("old, new, says", [
    ("// A test in two\n// lines, with <org> and a|b.\n//\n// More, for who reads the code.\n//\n", "", "TestGood has no description"),
    ("// A test in two\n// lines, with <org> and a|b.", "// Good.", "TestGood has no description"),
    ("// Rule: RULES.md#the-rule\n", "// Rule: RULES.md#the-rule\n\n", "TestGood has no description"),        # a comment that isn't the test's
    ("#the-rule", "#another", "names the rule RULES.md#another, which doesn't exist"),
    ("RULES.md", "OTHER.md", "names the rule OTHER.md#the-rule, which doesn't exist"),
    ("x()", 't.Skip("no product")', "TestGood can skip itself"),
    ("// Rule:", "// Runs with: a product\n// Rule:", "names no results"),
    ("// A test in two", "// Not a test: A test in two", ""),       # only a folder for real products has stand-ins that aren't tests
])
def test_what_is_wrong_is_found(tmp_path, old, new, says):
    assert old in GOOD
    entries, wrong = made(tmp_path, GOOD.replace(old, new))
    assert len(entries) == 1 and (says in "\n".join(wrong) if says else wrong == [])


def test_a_file_that_is_not_in_parts_is_found(tmp_path):
    made(tmp_path, GOOD)
    made(tmp_path, "package x\n\nfunc TestMain(m *testing.M) {\n}\n", name="a/new/main_test.go")        # it has no test
    _, wrong = made(tmp_path, GOOD, name="a/new/y_test.go")
    assert wrong == ["a/new/y_test.go has tests, and isn't in PARTS of tests/catalogue.py"]
    parts = [("a/", "Part", ""), ("a/new/y_test.go", "Another part", "")]
    entries, wrong = catalogue.read(tmp_path, parts, ["a/"])
    assert wrong == [] and [e["part"] for e in entries] == ["Part", "Another part"]
    _, wrong = catalogue.read(tmp_path, parts + [("a/gone_test.go", "Part", "")], ["a/"])
    assert wrong == ["a/gone_test.go is in PARTS of tests/catalogue.py, and has no tests"]


def test_how_a_test_runs(tmp_path):
    [e], _ = made(tmp_path, GOOD.replace("x()", "cluster.Start(t)"))
    assert e["kind"] == catalogue.COMPONENT
    [e], wrong = made(tmp_path, GOOD.replace("// Rule:", "// Runs with: a product (RULES.md)\n// Rule:").replace("x()", 't.Skip("none")'))
    assert wrong == [] and e["kind"] == catalogue.REAL and e["real"] == "a product ([results](../RULES.md))"


def test_each_step_of_a_run_with_a_real_product_is_an_entry(tmp_path):
    text = """package x

const lastStep = "last"

// One step of the run with the real product.
func TestRun(t *testing.T) {
	switch role {
	case "first":
		first(t)
	case lastStep:
		last(t)
	}
}

// Another run with the real product.
func TestOther(t *testing.T) {
	steps := map[string]func(*run){"other-first": first, "other-last": func(r *run) { last(r.t) }}
}

// Not a test: a script starts it.
func TestStandIn(t *testing.T) {
	case "helper":
		helper(t)
}

// first: run.sh starts it before the others.
func first(t *testing.T) {
}

// last: no call may fail here.
func last(t *testing.T) {
}

func helper(t *testing.T) {
}
"""
    entries, wrong = made(tmp_path, text, "the product")
    assert wrong == [] and all(e["kind"] == catalogue.REAL for e in entries)
    assert [(e["names"], e["text"]) for e in entries if e["step"]] == [
        (["first", "other-first"], "run.sh starts it before the others."), (["last", "other-last"], "No call may fail here.")]
    assert [e["names"] for e in entries if not e["step"]] == [["TestRun"], ["TestOther"]]
    _, wrong = made(tmp_path, text.replace("// last: no call may fail here.\n", ""), "the product")
    assert len(wrong) == 1 and "last has no description" in wrong[0]
