# The controller, in Go

This is the start of the controller that [CONTROLLER.md](../../docs/CONTROLLER.md) describes. **It sets up nothing yet.** The program starts, watches our kinds and elects a leader among its replicas.
It has no loop and no driver, so it writes no status. [Step 1](../../docs/CONTROLLER.md#the-order-to-build-it-in) of ten is built, and the foundation of step 2.

| Here | What |
|---|---|
| [catalogue/](catalogue/) | The drivers' descriptions (`drivers.json`), and what is needed of the model (`model.json`). [generate.py](../schema/generate.py) writes both: don't edit them |
| [checks/](checks/) | Whether resources fit together ([references.go](checks/references.go)), a driver's settings, the addresses that an Org's team may write, and the revision's hash |
| [status/](status/) | A resource's conditions in their order, and how `Ready` sums them up |
| [api/v1alpha1/](api/v1alpha1/) | The kinds as Go types. [gotypes.py](../schema/gotypes.py) writes `types.go`: don't edit it |
| [engine/](engine/) | What every loop runs in: leader election, what wakes a loop, retries, reading, and writing a status |
| [drivers/](drivers/) | What loops know of a product: the parts' interfaces, their errors, and a credential that goes only to the hosts its Secret names |
| [cmd/controller/](cmd/controller/) | The program |
| [testcluster/](testcluster/) | For tests: a real API server, with the admission policies and the controller's own rights |
| [deployment.yaml](deployment.yaml) | Two replicas of it. No image is published, and nobody has run it in a cluster. Its rights are in [policies/controller-rights.yaml](../../policies/controller-rights.yaml) |

**Not here yet:**
- The loops, the drivers, the gateways and the releases.
- Metrics, and Events on a resource.
- Deleting. [What happens until then](../../docs/CONTROLLER.md#deleting-and-cleaning-up).
- What only a running controller can check, such as `NewOwner` and `NotApproved` ([the reasons](../../docs/CONTROLLER.md#the-reasons)).
- `NotInThisVersion`. The checks accept the parts that come after version 1. The controller must refuse those itself.

## Write a loop

A loop is one file in `loops/`, for one kind. `engine.For` makes it, and `loops` in [main.go](cmd/controller/main.go) lists it.
[engine_test.go](engine/engine_test.go) has small ones, such as that of `TestALoopJudgesAndWritesOnlyWhatChanged`.

| Rule | Because |
|---|---|
| Get a provider from `k.Provider`, each time | It compares the Secret's hosts, and reads the Secret only when it's needed |
| Read everything but our own kinds with `k.Live` | The copy in memory has our kinds only |
| Ask `engine.Ours` before you use, change or delete an object | A name can be another Org's |
| Call a driver through `engine.Ask` | One that hangs or crashes must stop nothing else |
| Give a model service's driver no credential | A model gateway signs in to it, and not the controller |
| Return no error that has a provider's answer in it | The log shows the whole error |
| Make each step safe to do twice | A run can stop anywhere |

**To test one,** give `TestMain` to [testcluster](testcluster/testcluster.go). `cluster.Start` runs your loop and your stand-in drivers as the program does, under the controller's service account and rights.
Write our kinds with `cluster.Git`, and Secrets with `cluster.Admin`. A right that's missing fails the test: add it to [controller-rights.yaml](../../policies/controller-rights.yaml).
A stand-in for a product is for tests only. It never gets into the program.

## Change a check

`checks/references.go` is [references.py](../schema/references.py), function by function: `check_agents` is `checkAgents`. Change both together.

1. Change `references.py`, and add a case to `REFERENCES` in [test_model.py](../../tests/schema/test_model.py).
2. Run `uv run python tests/schema/cases.py`. It writes the case to [tests/fixtures/cases/](../../tests/fixtures/cases/).
3. Change `references.go`, until `go test -count=1 ./checks` passes.
4. Compare the two on more changes, made at random: the last command below.

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one, and [uv](https://docs.astral.sh/uv/). The tests of `engine/` and `cmd/` also need an API server: set `KUBEBUILDER_ASSETS` to a folder with `etcd` and
`kube-apiserver`, such as [envtest's](https://book.kubebuilder.io/reference/envtest). Without it, they're skipped. In CI they fail instead.

```sh
cd src/controller
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race ./...
go test ./checks -run '^$' -fuzz FuzzAddressError -fuzztime 1m     # and FuzzCanonical
go test -count=1 ./checks -run ReferencesAsPython -v -changes 5000 -seed 1  # 300 changes without the flags
```

**No test notices a mistake in these:**
- how many resources a loop handles at the same time;
- the limit of 1 minute for a run, which the Deployment's 90 seconds depend on;
- the chance in the waiting times;
- that `/readyz` waits until every resource was read.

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

[cel-go](https://github.com/cel-expr/cel-go) runs the CEL rules in the drivers' schemas, as the API server does for ours. [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime) 0.25.3 runs the loops, with
the Kubernetes modules 0.37.0, which it was tested with. Update them together. The rest comes with these two: 66 modules are in the program. The licences are Apache-2.0, BSD, MIT and ISC.
