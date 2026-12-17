# 0011. The same checks in Python and Go, kept in step by shared cases

| Status | Date |
|---|---|
| Accepted | 16 Dec 2026 |

## The problem

CI and the console check resources in Python. The controller is in Go ([0007](0007-go-for-the-controller.md)), and must reach the same verdicts. Otherwise CI could accept what the controller refuses.

## The decision

- **The checks exist in both languages,** function by function. `model.py` stays the only source of the schema.
- **A check returns a finding, and not only a sentence.** It has the resource, the condition, the reason and the message.
- **Both languages run the same cases,** from files that a script writes. The findings must be the same.
- **A test also compares the two on random changes** (added on 17 Dec 2026).

## What we refused

| Instead | Why not |
|---|---|
| Look for words in the text of a check, as the simulator did | The text doesn't say which Org it's about |
| Port the kinds' schemas and CEL rules too | The API server applies them already |
| One language for all the checks | [0007](0007-go-for-the-controller.md) says why the controller isn't in Python. To move the checks for CI to Go: not written down at the time |

## What follows

- A program can read what's wrong, and who must act.
- **Each change to a check is made twice,** and needs a case for what it refuses.
- **Go refuses a little more.** [The README](../../src/controller/README.md#where-it-differs-from-python) lists the few inputs.
- **The tests take longer,** and compare with Python only where uv is installed. CI fails without it.
- It was built on 17 Dec 2026, with [#30](https://github.com/sachiachar/loopstrata/pull/30), and its tests run in CI. No controller used it then.

## Links

- **Issue:** none
- **Pull requests:** [#23](https://github.com/sachiachar/loopstrata/pull/23) for the design, [#30](https://github.com/sachiachar/loopstrata/pull/30) for the code
- **Details:** [One set of rules, in two languages](../CONTROLLER.md#one-set-of-rules-in-two-languages)
