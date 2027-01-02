"""Runs fuzz tests in Go: random inputs, to find one that breaks a function.

  python3 tests/fuzz.py                            every fuzz test, for a minute each
  python3 tests/fuzz.py FuzzRead --minutes 10      one of them, for longer

fuzz.yaml runs each of them every night with --hide: then nothing that a test wrote is shown, because that log is public. An input that breaks
something is written to testdata/fuzz/ beside the test. Don't commit it before the fix.
"""
import argparse
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def tests():
    """The folder of each fuzz test, by its name."""
    found = {}
    for file in sorted([*ROOT.glob("src/**/*_test.go"), *ROOT.glob("tests/**/*_test.go")]):
        for name in re.findall(r"^func (Fuzz[A-Z0-9_]\w*)\(", file.read_text(), re.M):
            if name in found:
                sys.exit(f"two fuzz tests have the name {name}: give one another name")
            found[name] = file.parent
    return found


def seconds(output):
    """How long it tried random inputs, as Go's last line about it says: 0 if it tried none."""
    last = re.findall(r"^fuzz: elapsed: (?:(\d+)h)?(?:(\d+)m)?(\d+)s, execs: \d+", output, re.M)
    return sum(int(n or 0) * unit for n, unit in zip(last[-1], (3600, 60, 1))) if last else 0


def run(name, folder, minutes, hide):
    """What's wrong, or nothing."""
    wanted = round(minutes * 60)
    done = subprocess.run(["go", "test", "-run", "^$", "-fuzz", f"^{name}$", "-fuzztime", f"{wanted}s", "-fuzzminimizetime", "1s", "-timeout", "0", "."],
                          cwd=folder, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
    if not hide:
        print(done.stdout, flush=True)
    if done.returncode:
        return "failed" + (". The input isn't shown here. Run the same test on your own computer to find it" if hide else "")
    if seconds(done.stdout) < wanted:       # such as a name that Go doesn't find: it passes then
        return f"ran for {seconds(done.stdout)} of {wanted} seconds"
    return ""


def main():
    options = argparse.ArgumentParser(description="Runs fuzz tests in Go.")
    options.add_argument("names", nargs="*", metavar="test", help="such as FuzzRead. Without one, all of them")
    options.add_argument("--minutes", type=float, default=1)
    options.add_argument("--hide", action="store_true", help="for a public log: show nothing that a test wrote")
    asked = options.parse_args()
    known = tests()
    if unknown := [n for n in asked.names if n not in known]:
        sys.exit(f"no such fuzz test: {', '.join(unknown)}. There are {', '.join(known)}")
    wrong = 0
    for name in asked.names or known:
        fault = run(name, known[name], asked.minutes, asked.hide)
        print(f"{name}: {fault or f'nothing found in {asked.minutes:g} minutes'}", flush=True)
        wrong += bool(fault)
    sys.exit(1 if wrong else 0)


if __name__ == "__main__":
    main()
