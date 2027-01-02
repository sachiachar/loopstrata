<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Contributing

Loopstrata is at the design stage: the schema, its checks, a [console](src/console/README.md) over a simulated platform and [an MCP server for AI tools](src/assistant/README.md)
exist. Of the controller, [its checks and its first nine loops](src/controller/README.md) exist, and the reader. Of `agent-proxy`, [its view of the cluster, its checks of tokens and roles, its reading of a message, its way to a sandbox, its port for users, its address for the controller, and the request's id](src/proxy/README.md) exist. So does [the identity broker](src/broker/README.md). The controller has parts of its first drivers, for Keycloak, Substrate and for model services. Only [a test agent](tests/two-customers/README.md#results) has run, on a test cluster. So comments on the design help as much as code does.

## Where help counts most

- **The API:** try to describe your own agents and customers with it, and open an issue where it doesn't fit.
  Start with [API.md](docs/API.md).
- **Drivers:** tell us what your identity provider, gateway or knowledge base needs that
  [the contract](docs/DRIVERS.md) doesn't allow for.
- **The [roadmap](ROADMAP.md):** pick something. Look for its issue, or open one.

Report a vulnerability [privately](SECURITY.md), never in an issue.

## From an issue to a release

**Every change starts from an issue.** This includes a small fix, a document and the website. A fix for a vulnerability is different: it starts from a [private report](SECURITY.md).

The issue says why, and each part links to the next:

```mermaid
flowchart LR
    issue["Issue"] --> branch["Linked branch"] --> pr["Pull request,<br/>which names the issue"]
    pr -- "merged: the issue is closed,<br/>and a comment says what was done" --> issue
```

| Step | What to do |
|---|---|
| 1. Issue | Look for one, or open one with [a template](#titles-and-labels). For a small fix, start at once. For a change that needs more notice, such as a new kind or field, or a change to the driver contract, wait for [the decision](GOVERNANCE.md#decisions) |
| 2. Branch | If you may write to this repository, run `gh issue develop 12 --name 12-short-name --base main --checkout`. It makes the branch and links it to issue 12. In a fork, use the same form of name: the pull request makes the link |
| 3. Pull request | Write `Fixes #12` in its description. If more pull requests must follow, write `Part of #12`, and `Fixes #12` in the last one. If the change affects what is built or how it works, update the [design pages](docs/design/index.html) in the same pull request |
| 4. Merge | GitHub closes the issue when the pull request is merged into `main`. If work is left, open it again |
| 5. Comment | Right after the merge, whoever did the work comments on the issue. Say what was done, with the pull request, what was tested and what wasn't. Say what follows, and in which issue |

### Dependabot

[Dependabot](.github/dependabot.yml) proposes new versions of the Python packages, the Go modules, the GitHub actions, the base images of our programs' images and the scanner of these images, each Monday. Its pull requests are the exception to the steps above:

- They need no issue, and no file in [changes/](#the-changelog). A maintainer reviews each one, and merges it when the checks pass.
- An update needs an issue if it also needs a change to our code or docs, or changes a version that a document names. Open the issue, and do the work in its branch, with an entry file. Then close Dependabot's pull request.
- An update that fixes a known flaw also needs a row in [VULNERABILITIES.md](docs/VULNERABILITIES.md#how-a-flaw-gets-here). A maintainer adds it.

**Each release is a [milestone](https://github.com/sachiachar/loopstrata/milestones) on GitHub.** An issue's milestone says which release it is planned for. *Later* holds what has no release yet. Only a maintainer sets the milestone. [ROADMAP.md](ROADMAP.md#releases) says what each release brings.

## Titles and labels

GitHub offers a template for [a decision](.github/ISSUE_TEMPLATE/decision.md), one for [a problem](.github/ISSUE_TEMPLATE/problem.md) and one for [work](.github/ISSUE_TEMPLATE/work.md). Keep its headings, so that all issues read the same.

**A title starts with its area in brackets.** Then it says the decision, the problem or the work in plain words, in 70 characters at most. An example is `[Sign-in] Let the driver describe how to check a user's token`.

The areas are Drivers, Gateways, Sign-in, Agent status, Agent contract, Traces, Audit, Evals, Knowledge, Access, Budgets, Tools, Assistant and Project. If none fits, choose a short new one.

| Label | Means |
|---|---|
| `decision` | A choice that's open for comments, for at least [a week](GOVERNANCE.md#decisions) |
| `problem` | A bug, or a place where the API doesn't fit |
| `work` | A change to make, in the code, a document or the website |
| `area: gateways` | The same area as in the title |
| `blocks: step 3` | That step of [the build order](docs/CONTROLLER.md#the-order-to-build-it-in) waits for the answer |
| `already merged` | It's in `main` already, at least in part. An objection can still change it |

Each template adds its own label: `decision`, `problem` or `work`. Only a maintainer can add the others, so leave them out if you can't.

## Setting up

You need git and [uv](https://docs.astral.sh/uv/). `uv run` fetches the rest, in the versions of `uv.lock`.
Only a change to the controller or to `agent-proxy` needs more: Go, in the version of [go.mod](src/controller/go.mod) or a newer one.

| To | Run |
|---|---|
| Regenerate the CRDs and docs/REFERENCE.md, and check the examples | `uv run python src/schema/generate.py` |
| Write the cases that Python and Go share, after a change to the checks | `uv run python tests/schema/cases.py` |
| Write [the list of the tests](docs/TESTS.md), after a change to a test of the controller's drivers or loops | `python3 tests/catalogue.py` |
| Run the schema's tests | `uv run pytest tests/schema tests/drivers` |
| Run the console's tests, and the assistant's | `uv run pytest tests/console tests/assistant` |
| Run the controller's tests, in `src/controller/` | `go test -count=1 -race -timeout 25m ./...` |
| Run the tests of `agent-proxy`, in `src/proxy/`, of the identity broker, in `src/broker/`, or of the request's id, in `src/requestid/` | `go test -count=1 -race ./...` |
| Run [the fuzz tests](docs/VULNERABILITIES.md#flaws-in-our-own-code), for a minute each | `python3 tests/fuzz.py` |
| Run all the tests in Python | `uv run pytest` |
| Run the console | `uv run src/console/serve.py` |
| Show and check the [changelog entries](#the-changelog) of the next release | `python3 src/release/changelog.py`, and with `--check` |
| Add a dependency, or update them | `uv add <name>`, or `uv lock --upgrade`. Commit `uv.lock` too |

The tests against a real Kubernetes API server are skipped unless you give them one;
[tests/schema/test_apiserver.py](tests/schema/test_apiserver.py) says how.

## Making a change

- **Change the schema in [src/schema/model.py](src/schema/model.py) only.** `crds/` and `docs/REFERENCE.md` are generated from it:
  run `src/schema/generate.py` and commit the result too.
- **A driver is one file,** `src/drivers/<module>/<provider>.py` ([DRIVERS.md](docs/DRIVERS.md#adding-one)). Nothing about a product belongs in
  the API. Its [skill](.claude/skills/) holds what goes wrong with it; [add-driver](.claude/skills/add-driver/SKILL.md) has the steps.
- **For an agent that runs on Loopstrata,** [add-agent](.claude/skills/add-agent/SKILL.md) has the steps. Its code goes in a repository of its own.
- **Add a test** for each rule you add, including what it must refuse.
- **Update the [docs](docs/README.md)** in the same pull request. The check also validates the complete resources shown in them.
- **Leave [docs/decisions/](docs/decisions/README.md#who-may-change-these-files) to the maintainers.** They add a file for each [decision that's hard to undo](docs/decisions/README.md#when-a-change-needs-a-file). To propose one, open an issue.
- **Update the [website](site/index.html)** and [its summary for AI tools](site/llms.txt) when what they say changes, above all what's built. Vercel publishes it from `main`.
- **Keep it vendor-neutral.** What only one product needs belongs in its driver's settings, not in the API.
- **Keep it simple.** A new field needs a use that the existing ones can't cover.

## The changelog

**Every pull request adds a changelog entry, as a new file in [changes/](changes/README.md).** This includes changes to documents, tests and the website. Don't add entries to [CHANGELOG.md](CHANGELOG.md): two pull requests that change the same lines conflict.

- Name the file after your branch, such as `changes/74-changelog-files.md`.
- Write a heading in it: `### Added`, `### Changed`, `### Removed`, `### Fixed` or `### Security`. Under it, write a line that starts with `- `. Say what is different for the reader, not which files changed.
- To go on over more lines, start each with two spaces. An entry has no blank line. A file can have more headings and entries.
- Start the line with **Breaking:** if somebody must change their files or commands, and say what to do.
- Write each link from the top folder, such as `[the guide](docs/AGENT-GUIDE.md)`. The entry moves into CHANGELOG.md, which is there.
- If a later change makes an entry wrong, correct it where it is: in its file, or in CHANGELOG.md if it's there already. This is the only edit to CHANGELOG.md in a pull request.

`python3 src/release/changelog.py` shows the entries of the next release, and `--check` checks the files. [The workflow](.github/workflows/checks.yaml) runs `--check` on every pull request. It doesn't see a missing file: the reviewer checks that the pull request adds one.

For a release, a maintainer brings a branch up to date with `main` and runs `python3 src/release/changelog.py --release 0.2.0`. `--date 2026-12-24` sets another date than today. The script moves the entries into CHANGELOG.md, under the version and the date, and deletes the files. The maintainer reads the text, adds a short summary of the release if needed, and opens a pull request. If [Dependabot's](#dependabot) pull requests were merged since the last release, the maintainer adds one entry under *Changed*: `- Dependencies are updated.` Merge no other pull request until it's merged: its entry file would stay out of the release. The same text becomes the notes on GitHub's [Releases page](https://github.com/sachiachar/loopstrata/releases). After it's merged and *Checks passed* is green on `main`, the maintainer tags that commit, such as `v0.2.0`, and pushes the tag. [images.yaml](.github/workflows/images.yaml) then publishes [the images](src/controller/README.md#the-images) of the four programs with that tag. The daily images stay for 30 more days. The maintainer adds the release's table from `python3 src/release/images.py` to the notes.

## Pull requests

1. Start from [an issue](#from-an-issue-to-a-release). Branch from `main`, in a fork if you can't write to this repository.
2. Make one change per pull request. Say what it changes and why, and name the issue: `Fixes #12`.
3. Run the tests above. [A workflow](.github/workflows/checks.yaml) runs them on the pull request too, with a real API server.
   When a pull request changes only documents, it runs the tests that read one, and skips the slow ones and those in Go. When it adds only its file in `changes/`, it runs none.
   The workflow always refuses hidden files that aren't in [its list](.github/allowed-files.sh), such as `.vscode/` or `.claude/settings.json`:
   editors and coding agents run some of them when a folder is opened.
   [CodeQL](docs/VULNERABILITIES.md#flaws-in-our-own-code) scans every pull request too.
4. Sign off each commit (below).
5. A maintainer reviews it. [GOVERNANCE.md](GOVERNANCE.md) says which changes need more notice.

You may use AI tools; [AGENTS.md](AGENTS.md) is their guide to this repository. You're responsible for what you submit: read it, test it, be able to explain it, and say in the
pull request that you used them.

## Signing off your commits

Every commit needs a `Signed-off-by` line with your name and email address. `git commit -s` adds it:

```
Signed-off-by: Your Name <you@example.com>
```

With it you agree to the [Developer Certificate of Origin](https://developercertificate.org/): you wrote the change, or
otherwise have the right to submit it under this project's licence. If your employer owns what you write, ask it first.

Contributions are under the [Apache License 2.0](LICENSE). You keep your copyright, and there's no other agreement to
sign. New dependencies need a licence on
[CNCF's allowlist](https://github.com/cncf/foundation/blob/main/policies-guidance/allowed-third-party-license-policy.md),
such as Apache 2.0, MIT or BSD.
