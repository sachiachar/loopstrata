# The controller, in Go

This is the start of the controller that [CONTROLLER.md](../../docs/CONTROLLER.md) describes. **It's not a controller yet:** nothing here watches a cluster or changes one. It has
[step 1](../../docs/CONTROLLER.md#the-order-to-build-it-in) of ten: what decides if resources are right, and nothing that acts on it.

| Here | What |
|---|---|
| [catalogue/](catalogue/) | The drivers' descriptions (`drivers.json`), and what is needed of the model (`model.json`). [generate.py](../schema/generate.py) writes both: don't edit them |
| [checks/](checks/) | Whether resources fit together ([references.go](checks/references.go)), a driver's settings, the addresses that an Org's team may write, and the revision's hash |
| [status/](status/) | A resource's conditions in their order, and how `Ready` sums them up |

**Not here yet:**
- The loops, the drivers, the gateways, the releases and the kinds as Go types.
- What only a running controller can check, such as `NewOwner` and `NotApproved` ([the reasons](../../docs/CONTROLLER.md#the-reasons)).
- `NotInThisVersion`. The checks accept the parts that come after version 1. The controller must refuse those itself.

## Change a check

`checks/references.go` is [references.py](../schema/references.py), function by function: `check_agents` is `checkAgents`. Change both together.

1. Change `references.py`, and add a case to `REFERENCES` in [test_model.py](../../tests/schema/test_model.py).
2. Run `uv run python tests/schema/cases.py`. It writes the case to [tests/fixtures/cases/](../../tests/fixtures/cases/).
3. Change `references.go`, until `go test -count=1 ./checks` passes.
4. Compare the two on more changes, made at random: the last command below.

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one, and [uv](https://docs.astral.sh/uv/).

```sh
cd src/controller
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race ./...
go test ./checks -run '^$' -fuzz FuzzAddressError -fuzztime 1m     # and FuzzCanonical
go test -count=1 ./checks -run ReferencesAsPython -v -changes 5000 -seed 1  # 300 changes without the flags
```

Keep `-count=1`. Go's cache doesn't see a change in Python or in the shared cases, which are outside the module. Without it, the answer can be `ok (cached)` for checks that differ.

Some tests ask the checks in Python the same questions, and compare the answers ([python_test.go](checks/python_test.go), [cases_test.go](checks/cases_test.go)). Without uv, these tests are skipped. In CI they fail instead.

## Where it differs from Python

The verdicts are the same, with these exceptions. In each, Go refuses more:

| What | In Python | Here |
|---|---|---|
| An address that Go's `net/url` can't read, or reads with another host | Allowed, if its host is | Refused. The reader is in Go too, so it couldn't open what was checked |
| A host with a Kelvin sign (`U+212A`), which is a `k` in small letters | Allowed | Refused |
| A setting that ends with a line break, where its pattern ends with `$` | Allowed | Refused, as the API server does |

The words for wrong settings (`ConfigInvalid`) can differ too. Neither language repeats the value, since it could be a credential that somebody put there by mistake.

## Dependencies

[cel-go](https://github.com/cel-expr/cel-go) runs the CEL rules in the drivers' schemas, as the API server does for ours. The rest comes with it. The licences are Apache-2.0, BSD-3-Clause and MIT.
