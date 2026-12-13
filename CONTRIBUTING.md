# Contributing

Loopstrata is at the design stage: the schema, its checks and a [console](console/README.md) over a simulated platform
exist, and the controller doesn't yet. So comments on the design help as much as code does.

## Where help counts most

- **The API:** try to describe your own agents and customers with it, and open an issue where it doesn't fit.
  Start with [API.md](API.md).
- **Drivers:** tell us what your identity provider, gateway or knowledge base needs that
  [the contract](DRIVERS.md) doesn't allow for.
- **The [roadmap](ROADMAP.md):** pick something, and open an issue before you start.

For a typo or a small fix, go straight to a pull request. For a new kind, field or driver, open an issue first.
Report a vulnerability [privately](SECURITY.md), never in an issue.

## Setting up

You need git and [uv](https://docs.astral.sh/uv/). There's nothing else to install: each command fetches what it needs.

| To | Run |
|---|---|
| Regenerate the CRDs and REFERENCE.md, and check the examples | `uv run --no-project --with pyyaml,jsonschema,cel-python python schema/generate.py` |
| Run the schema's tests | `uv run --no-project --with pyyaml,jsonschema,cel-python,pytest pytest schema` |
| Run the console's tests | `uv run --no-project --with fastapi,httpx,pyyaml,ruamel.yaml,jsonschema,cel-python,pytest pytest console` |
| Run the console | `uv run console/serve.py` |

The tests against a real Kubernetes API server are skipped unless you give them one;
[schema/test_apiserver.py](schema/test_apiserver.py) says how.

## Making a change

- **Change the schema in [schema/model.py](schema/model.py) only.** `crds/` and `REFERENCE.md` are generated from it:
  run `schema/generate.py` and commit the result too.
- **Add a test** for each rule you add, including what it must refuse.
- **Update the docs** in the same pull request. The check also validates the complete resources shown in them.
- **Keep it vendor-neutral.** What only one product needs belongs in its driver's settings, not in the API.
- **Keep it simple.** A new field needs a use that the existing ones can't cover.

## Pull requests

1. Fork the repository and branch from `main`.
2. Make one change per pull request. Say what it changes and why.
3. Run the tests above.
4. Sign off each commit (below).
5. A maintainer reviews it. [GOVERNANCE.md](GOVERNANCE.md) says which changes need more notice.

You may use AI tools. You're responsible for what you submit: read it, test it, be able to explain it, and say in the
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
