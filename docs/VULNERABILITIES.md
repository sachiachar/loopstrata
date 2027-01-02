# Known flaws and their fixes

This is the list of known flaws in what Loopstrata is built from: the Python packages, the Go modules, Go itself, the GitHub actions and the system packages in our images. It also gets each flaw in Loopstrata's own code, after the fix is out.

**Don't add a flaw here that isn't public yet.** Report it [privately](../SECURITY.md).

## In Loopstrata itself

GitHub has no published advisory for this repository (checked on 2027-01-01).

## In what it's built from

On 2027-01-01 we compared each version that `main` ever used with [OSV](https://osv.dev), a public database of flaws. The versions in use on that day had no known flaw. Earlier versions had these ten. We didn't check if Loopstrata's code ever used the part with the flaw.

*How severe* is GitHub's rating. *Releases with it* says which of Loopstrata's releases named a version with the flaw in `go.mod`.

| Flaw | Part, and its first good version | What can happen | How severe | Releases with it | State |
|---|---|---|---|---|---|
| [CVE-2026-97044](https://pkg.go.dev/vuln/GO-2026-7051) | `golang.org/x/net` 0.64.0 | A host name takes too much processor time | High | 0.1.0 | Fixed by [#109](https://github.com/sachiachar/loopstrata/pull/109), 2026-12-21 |
| [CVE-2026-97047](https://pkg.go.dev/vuln/GO-2026-7052) | `golang.org/x/net` 0.64.0 | Many trailers take too much processor time in `ReverseProxy` | High | 0.1.0 | Fixed by [#109](https://github.com/sachiachar/loopstrata/pull/109), 2026-12-21 |
| [CVE-2026-78661](https://pkg.go.dev/vuln/GO-2026-6860) | `golang.org/x/net` 0.62.0 | An HTML document takes too much processor time | High | 0.1.0 | Fixed by [#109](https://github.com/sachiachar/loopstrata/pull/109), 2026-12-21 |
| [CVE-2026-97045](https://pkg.go.dev/vuln/GO-2026-6866) | `golang.org/x/net` 0.62.0 | Raw text in HTML is written in a wrong way | Medium | 0.1.0 | Fixed by [#109](https://github.com/sachiachar/loopstrata/pull/109), 2026-12-21 |
| [CVE-2026-78659](https://pkg.go.dev/vuln/GO-2026-6603) | `golang.org/x/net` 0.60.0 | Trailers fill the memory of an HTTP/2 server | Not rated | None | Fixed by [#56](https://github.com/sachiachar/loopstrata/pull/56), 2026-12-17 |
| [CVE-2026-78660](https://pkg.go.dev/vuln/GO-2026-6610) | `golang.org/x/net` 0.60.0 | An HTTP/2 client accepts wrong headers | Not rated | None | Fixed by [#56](https://github.com/sachiachar/loopstrata/pull/56), 2026-12-17 |
| [CVE-2026-78669](https://pkg.go.dev/vuln/GO-2026-6611) | `golang.org/x/net` 0.60.0 | Repeated window changes take too much processor time | Not rated | None | Fixed by [#56](https://github.com/sachiachar/loopstrata/pull/56), 2026-12-17 |
| [CVE-2026-78663](https://pkg.go.dev/vuln/GO-2026-6612) | `golang.org/x/net` 0.60.0 | An HTTP/2 server counts returned flow control twice | Not rated | None | Fixed by [#56](https://github.com/sachiachar/loopstrata/pull/56), 2026-12-17 |
| [CVE-2026-97032](https://pkg.go.dev/vuln/GO-2026-6617) | `golang.org/x/net` 0.60.0 | An HTTP/2 server stops | Not rated | None | Fixed by [#56](https://github.com/sachiachar/loopstrata/pull/56), 2026-12-17 |
| [CVE-2026-56851](https://pkg.go.dev/vuln/GO-2026-6629) | `golang.org/x/text` 0.41.0 | A text stops the program | High | None | Fixed by [#56](https://github.com/sachiachar/loopstrata/pull/56), 2026-12-17 |

## How a flaw gets here

| Who looks | What it sees | What it does |
|---|---|---|
| [Dependabot](../.github/dependabot.yml) | Flaws that GitHub has reviewed, in the Python packages, the Go modules and the actions | Shows an alert to the maintainers, and opens a pull request with the fix if it can |
| [A check each day](../.github/workflows/vulnerabilities.yaml) | Flaws that OSV knows, in the same parts and in Go itself | Fails if a flaw isn't in this list, is open, or is back |
| The same check, with [Trivy](https://trivy.dev) | Flaws in our published images: the system packages, and the Go modules in the program. It scans the newest release and the newest daily images, for each platform | The same. It also fails if it can't scan an image |

Both are needed. On 2027-01-01, GitHub had reviewed only two of the ten flaws above.

When one of them reports a flaw:

1. Add a row, with the state `Open`.
2. Merge Dependabot's pull request, or change the version by hand. Go's version is always changed by hand.
3. Change the state to `Fixed by`, with the pull request and the date.

If there is no fix yet, only a maintainer can accept the flaw for a time. The state is then `Accepted until 2027-03-31: ` and the reason. The check fails again after that day.

**A release can still have a flaw that is fixed on `main`.** The check then fails until the next release. A maintainer can accept this for a time too. Add to the state, after the date of the fix: `. In releases, accepted until 2027-03-31: ` and the reason.

To run the check yourself: `python3 src/release/vulnerabilities.py`. It needs Python 3.11 or newer. With `--images` it also scans the images, and needs Trivy. It needs no Docker.

On 2027-01-01 the scan found no known flaw in the images of 0.2.0 and in the daily images.

## Flaws in our own code

| Who looks | When | What it does |
|---|---|---|
| [CodeQL](../.github/workflows/codeql.yaml), GitHub's scanner | On each pull request, after each merge, and each Monday | Reads the code in Go, Python and JavaScript, and the workflows. Its findings are on the repository's *Security* page, for maintainers only |
| [The fuzz tests](../.github/workflows/fuzz.yaml) | Each night, 10 minutes for each test | Give random inputs to the functions that read what others write. The log says which test failed, and never the input |

Nobody has to start them. A person only answers what they find:

1. **Is it a real vulnerability?** Then follow [SECURITY.md](../SECURITY.md). Say nothing in a public issue or pull request before the fix is out.
2. **Is it a mistake without danger?** Fix it in a pull request.
3. **Is it wrong, or only in a test?** Close the finding on GitHub, and write the reason there.

**When a fuzz test fails at night,** run the same test on your own computer, such as `python3 tests/fuzz.py FuzzRead --minutes 10`. It needs Go. It writes the input to `testdata/fuzz/` beside the test. Commit that file with the fix, and not before: each later run of the tests then tries it. The inputs are random, so your run can need more time to find it.

CodeQL leaves out one rule, `go/log-injection`. It looks for a line break that fakes a second line in a log. Our programs write their logs as JSON, where a line break can't do that. [A test](../tests/github/test_scans.py) checks that they do.

To run CodeQL yourself, get [its command line](https://docs.github.com/en/code-security/codeql-cli).

## What nobody checks yet

- Older releases and older daily images. Only the newest ones are scanned.
- The Kubernetes API server that the tests use.
- The image of the [test broker](../tests/broker/README.md). Its base images have no fixed version.
- The products that Loopstrata connects to. [COMPATIBILITY.md](COMPATIBILITY.md#the-gvisor-release) has the flaws in gVisor that decide which release we accept.
