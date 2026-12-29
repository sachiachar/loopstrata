"""For CI: which tests of src/controller/loops/ one job runs. The tests share an API server, so they can't run at the same time in one job.

  go test -list . ./loops | python3 tests/split.py 1 4      a pattern for `go test -run`, with the tests of part 1 of 4

Each test is in exactly one part, also one that isn't in SECONDS.
"""
import re
import sys

# The slowest tests, as measured on 29 December 2026. They only make the parts equally long, so a wrong time or an old name breaks nothing.
SECONDS = {
    "TestTheWhole": 107,
    "TestTheGatewaysLoopCanBeKilledAnywhere": 99,
    "TestAReplacementCanBeKilledAnywhere": 57,
    "TestTheAgentsLoopCanBeKilledAnywhere": 49,
    "TestARollCanBeKilledAnywhere": 46,
    "TestAReleaseCanBeKilledAnywhere": 46,
    "TestTheOrgsLoopCanBeKilledAnywhere": 43,
    "TestThePolicysLoopCanBeKilledAnywhere": 42,
    "TestAProviderGoesDownInTheMiddle": 21,
    "TestARemovalDoesNotWaitForAnAnswer": 20,
    "TestAnMCPToolIsAsThePolicyAcceptedIt": 15,
    "TestOneOrgsBadChangeHoldsBackNoOther": 14,
    "TestWhichProviderAnOrgUses": 13,
    "TestAProviderThatComesBackIsSeenSoon": 12,
    "TestAProviderThatHangsStopsOnlyItsOrgs": 12,
}
OTHERS = 2.5        # what any other test takes, about


def split(names, parts):
    """The longest test first, each to the part that has the least to do."""
    out, load = [[] for _ in range(parts)], [0.0] * parts
    for name in sorted(names, key=lambda n: (-SECONDS.get(n, OTHERS), n)):
        least = load.index(min(load))
        out[least].append(name)
        load[least] += SECONDS.get(name, OTHERS)
    return out


def main(part, parts, listed):
    names = re.findall(r"^(?:Test|Example|Fuzz)\w*$", listed, re.M)        # and not the last line, "ok  <package>  <time>"
    if not 1 <= part <= parts or len(names) < parts:
        sys.exit(f"part {part} of {parts}, with {len(names)} tests: nothing to run")     # an empty pattern would run every test, or none
    print(f"^({'|'.join(split(names, parts)[part - 1])})$")


if __name__ == "__main__":
    main(int(sys.argv[1]), int(sys.argv[2]), sys.stdin.read())
