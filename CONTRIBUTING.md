<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Contributing

Loopstrata is at the design stage: the schema, its checks and a [console](src/console/README.md) over a simulated platform
exist. Of the controller, [its checks and its first four loops](src/controller/README.md) exist. It has parts of its first drivers, for Substrate and for model services. No agent runs. So comments on the design help as much as code does.

## Where help counts most

- **The API:** try to describe your own agents and customers with it, and open an issue where it doesn't fit.
  Start with [API.md](docs/API.md).
- **Drivers:** tell us what your identity provider, gateway or knowledge base needs that
  [the contract](docs/DRIVERS.md) doesn't allow for.
- **The [roadmap](ROADMAP.md):** pick something, and open an issue before you start.

For a typo or a small fix, go straight to a pull request. For a new kind, field or driver, open an issue first.
Report a vulnerability [privately](SECURITY.md), never in an issue.

## Titles and labels

GitHub offers a template for [a decision](.github/ISSUE_TEMPLATE/decision.md) and one for [a problem](.github/ISSUE_TEMPLATE/problem.md). Keep its headings, so that all issues read the same.

**A title starts with its area in brackets.** Then it says the decision or the problem in plain words, in 70 characters at most. An example is `[Sign-in] Let the driver describe how to check a user's token`.

The areas are Drivers, Gateways, Sign-in, Agent status, Agent contract, Traces, Audit, Evals, Knowledge, Access and Budgets. If none fits, choose a short new one.

| Label | Means |
|---|---|
| `decision` | A choice that's open for comments, for at least [a week](GOVERNANCE.md#decisions) |
| `problem` | A bug, or a place where the API doesn't fit |
| `area: gateways` | The same area as in the title |
| `blocks: step 3` | That step of [the build order](docs/CONTROLLER.md#the-order-to-build-it-in) waits for the answer |
| `already merged` | It's in `main` already, at least in part. An objection can still change it |

Each template adds its own label, `decision` or `problem`. Only a maintainer can add the others, so leave them out if you can't.

## Setting up

You need git and [uv](https://docs.astral.sh/uv/). `uv run` fetches the rest, in the versions of `uv.lock`.
Only a change to the controller needs more: Go, in the version of [go.mod](src/controller/go.mod) or a newer one.

| To | Run |
|---|---|
| Regenerate the CRDs and docs/REFERENCE.md, and check the examples | `uv run python src/schema/generate.py` |
| Write the cases that Python and Go share, after a change to the checks | `uv run python tests/schema/cases.py` |
| Run the schema's tests | `uv run pytest tests/schema tests/drivers` |
| Run the console's tests | `uv run pytest tests/console` |
| Run the controller's tests, in `src/controller/` | `go test -count=1 -race ./...` |
| Run all the tests in Python | `uv run pytest` |
| Run the console | `uv run src/console/serve.py` |
| Add a dependency, or update them | `uv add <name>`, or `uv lock --upgrade`. Commit `uv.lock` too |

The tests against a real Kubernetes API server are skipped unless you give them one;
[tests/schema/test_apiserver.py](tests/schema/test_apiserver.py) says how.

## Making a change

- **Change the schema in [src/schema/model.py](src/schema/model.py) only.** `crds/` and `docs/REFERENCE.md` are generated from it:
  run `src/schema/generate.py` and commit the result too.
- **A driver is one file,** `src/drivers/<module>/<provider>.py` ([DRIVERS.md](docs/DRIVERS.md#adding-one)). Nothing about a product belongs in
  the API. Its [skill](.claude/skills/) holds what goes wrong with it; [add-driver](.claude/skills/add-driver/SKILL.md) has the steps.
- **Add a test** for each rule you add, including what it must refuse.
- **Update the [docs](docs/README.md)** in the same pull request. The check also validates the complete resources shown in them.
- **Leave [docs/decisions/](docs/decisions/README.md#who-may-change-these-files) to the maintainers.** They add a file for each [decision that's hard to undo](docs/decisions/README.md#when-a-change-needs-a-file). To propose one, open an issue.
- **Update the [website](site/index.html)** and [its summary for AI tools](site/llms.txt) when what they say changes, above all what's built. Vercel publishes it from `main`.
- **Keep it vendor-neutral.** What only one product needs belongs in its driver's settings, not in the API.
- **Keep it simple.** A new field needs a use that the existing ones can't cover.

## The changelog

**Every pull request adds an entry to [CHANGELOG.md](CHANGELOG.md),** under *Unreleased*. This includes changes to documents, tests and the website.

- Write one line that says what is different for the reader, not which files changed.
- Put it under *Added*, *Changed*, *Fixed*, *Removed* or *Security*. Add the heading if it isn't there.
- Start it with **Breaking:** if somebody must change their files or commands, and say what to do.
- If a later change makes an entry under *Unreleased* wrong, correct that entry.

For a release, a maintainer renames *Unreleased* to the version and its date, and starts a new *Unreleased*. The same text becomes the notes on GitHub's [Releases page](https://github.com/sachiachar/loopstrata/releases).

## Pull requests

1. Fork the repository and branch from `main`.
2. Make one change per pull request. Say what it changes and why.
3. Run the tests above. [A workflow](.github/workflows/checks.yaml) runs them on the pull request too, with a real API server.
   It skips them when a pull request changes only documents, so after editing an example or a link in one, run them yourself.
   The workflow always refuses hidden files that aren't in [its list](.github/allowed-files.sh), such as `.vscode/` or `.claude/settings.json`:
   editors and coding agents run some of them when a folder is opened.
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
