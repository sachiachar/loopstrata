# The controller, in Go

This is the start of the controller that [CONTROLLER.md](../../docs/CONTROLLER.md) describes. [Steps 1 and 2a](../../docs/CONTROLLER.md#the-order-to-build-it-in) of ten are built:
the loops for Platform, Org, Model and EgressProfile. Of step 3, [the reader](../../docs/CONTROLLER.md#reading-what-an-org-points-to), the loops for Tools and [AccessPolicies](../../docs/CONTROLLER.md#accesspolicy), and [the gateways' loop](../../docs/CONTROLLER.md#what-the-gateways-loop-does-now) are built. Of step 4, [an Agent's account, its routes and most of its release](../../docs/CONTROLLER.md#what-is-built-of-an-agent) are built. **These drivers are begun:** Keycloak's and Substrate's do [what an Org needs](../../docs/CONTROLLER.md#org), and those for model services say [whether these answer](../../docs/CONTROLLER.md#model). agentgateway's renders, deploys and asks each copy which rules it uses. The gateways' loop calls it, and the two [ran together](../../tests/agentgateway/README.md#the-joint-run) on kind, for Models only. Langfuse's checks [an Org's project and its key](../../docs/CONTROLLER.md#the-key-for-traces). The loops were tested with stand-ins for the products, which the program doesn't have. The whole program [ran on a cluster](../../tests/two-customers/README.md#results) with Keycloak, agentgateway, Langfuse and Substrate, for two Orgs with a test agent. They also ran [with a real Keycloak](../../tests/keycloak/README.md). They also ran on a computer [with a real Langfuse](../../tests/langfuse/README.md#results), which ran in a test cluster.

So in a cluster, the program would do only this today:

| Kind | It |
|---|---|
| Platform | Says `DriversFound` is `False`, with the reason `DriverNotFound`: [examples/acme/](../../examples/acme/) names `ragflow` and `s3`, and the program has neither. With agentgateway, the gateways' loop deploys its configuration and judges `GatewaysDeployed`. It takes the rights from `policy-<org>` |
| Org | Makes the Org's namespace and a RoleBinding in it. With Keycloak for sign-in, it then makes a realm, and writes [how to check a user's token](../../docs/CONTROLLER.md#how-a-users-token-is-checked) in `signin-<org>`. After that comes the space for sandboxes, but only if the Org has [gateways of its own](../../docs/DRIVERS.md#an-issuer-for-each-org). With a Langfuse in its `traces`, it then checks the project and the key. If both are right, it puts the key in the Secret `traces` |
| Model | Says in `Available` whether its service answers, for the drivers `anthropic` and `openai-compatible` |
| EgressProfile | Checks its hosts, and counts the Agents that use it. It can be `Ready` |
| Tool | Asks the reader which of its operations the OpenAPI document or the MCP server has, and says so in `OperationsFound`. The reader also gives back [a trimmed copy](../../docs/CONTROLLER.md#the-trimmed-copy). The loop checks it again, and [keeps it in a ConfigMap](../../docs/CONTROLLER.md#keeping-the-copy). The gateways' loop gives it to the driver. The AccessPolicy's loop takes each operation's method and path from it. The reader refuses a document that no gateway can serve safely. With an `openapi` backend, it's `Published` when the Org's tool gateway has it live, as [the policy in force](../../docs/CONTROLLER.md#accesspolicy) approved it. With agentgateway, that needs [the setting `openapi`](../../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools) |
| AccessPolicy | Accepts a version that the gateways can enforce, and keeps it in `policy-<org>`. [The record](../../docs/AGENT-PROXY.md#who-may-use-an-agent) has the uid of each Agent and Tool. It also has each Tool's kind of backend, host, server and `actsAs`, and each operation's effect, name at the backend, method and path. A version waits [a minute at most](../../docs/CONTROLLER.md#waiting-for-a-document) for a document that isn't read yet. The version is `Published` when each gateway of the Org has it live. A version that's refused leaves the one before in force |
| Agent | For a `service`, makes its client at the identity provider, and puts the credential in the broker's namespace. Then it says whether the policy in force grants all that the Agent needs, and whether the live gateways and [the broker's routes](../../docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker) have it. If so, it starts the agent's sandboxes, and releases a new version beside the one that serves. [What isn't built](../../docs/CONTROLLER.md#what-is-built-of-an-agent) |
| The other five | Reads them, and writes nothing |

| Here | What |
|---|---|
| [catalogue/](catalogue/) | The drivers' descriptions (`drivers.json`), and what is needed of the model (`model.json`). [generate.py](../schema/generate.py) writes both: don't edit them |
| [checks/](checks/) | Whether resources fit together ([references.go](checks/references.go)), a driver's settings, the addresses that an Org's team may write, and the revision's hash |
| [status/](status/) | A resource's conditions in their order, and how `Ready` sums them up |
| [api/v1alpha1/](api/v1alpha1/) | The kinds as Go types. [gotypes.py](../schema/gotypes.py) writes `types.go`: don't edit it |
| [follow/](follow/) | A view of the cluster that knows how old it is. `agent-proxy` and the identity broker use it, and the controller doesn't |
| [routes/](routes/) | [The format of `routes-<org>`](../../docs/IDENTITY-BROKER.md#what-the-controller-gives-it), which the broker reads and [loops/routes.go](loops/routes.go) writes |
| [engine/](engine/) | What every loop runs in: leader election, what wakes a loop, retries, reading, writing a status and [Events](../../docs/CONTROLLER.md#events), and [the metrics](../../docs/CONTROLLER.md#who-may-read-the-metrics) |
| [loops/](loops/) | What the controller does for each kind, a file for each. The stand-ins for the products are in its tests |
| [drivers/](drivers/) | What loops know of a product: the parts' interfaces, their errors, [what they log](../../docs/CONTROLLER.md#to-find-a-fault-in-a-driver), and a credential that goes only to the hosts its Secret names |
| [drivers/identity/keycloak/](drivers/identity/keycloak/) | The driver for Keycloak, also for agents' clients. And a test that [tries it with a real one](../../tests/keycloak/README.md) |
| [drivers/traces/langfuse/](drivers/traces/langfuse/) | The driver for Langfuse, and a test that [tries it with a real one](../../tests/langfuse/README.md) |
| [drivers/sandboxes/substrate/](drivers/sandboxes/substrate/) | The driver for Substrate, and a program that [tries it on a cluster](../../tests/cluster/README.md#the-driver) |
| [drivers/modelservices/](drivers/modelservices/) | The drivers `anthropic` and `openai-compatible`: one GET without a credential |
| [drivers/gateways/agentgateway/](drivers/gateways/agentgateway/) | The driver for agentgateway: render, deploy, and which rules each copy uses. Also limits and budgets, with [counter.yaml](drivers/gateways/agentgateway/counter.yaml) for the counter that they need. Its tests in `cluster/` run on an API server with the controller's rights in [controller-agentgateway.yaml](../../policies/controller-agentgateway.yaml) and [controller-openapi.yaml](../../policies/controller-openapi.yaml) |
| [proxies/](proxies/) | How the controller asks each replica of `agent-proxy` where it sends requests |
| [cmd/controller/](cmd/controller/) | The program |
| [reader/](reader/), [cmd/reader/](cmd/reader/) | The reader, a program of its own: it opens the addresses that an Org's team wrote, without rights and without credentials. It reads OpenAPI documents, and can list the tools of an MCP server. Also how the controller asks it |
| [testlog/](testlog/) | For tests: keeps what is logged |
| [testcluster/](testcluster/) | For tests: a real API server, with the admission policies and the controller's own rights |
| [Dockerfile](Dockerfile) | The image of the controller, and of the reader: [the images](#the-images) |
| [deployment.yaml](deployment.yaml) | Two replicas of it, and two of the reader, with its NetworkPolicy. The reader's NetworkPolicy [was tried on a kind cluster](../../tests/reader/README.md#results) on 18 Dec 2026. Set the digests of [the images](#the-images) in it, and the addresses that say `SET-AT-INSTALLATION`. It ran in a cluster once, [on 17 Dec 2026](../../tests/cluster/README.md#the-driver). It needs Substrate there. Its rights are in [policies/controller-rights.yaml](../../policies/controller-rights.yaml) and [controller-substrate.yaml](../../policies/controller-substrate.yaml) |

**Not here yet:**
- The loops of the other kinds and the other drivers.
- Some of [the metrics](../../docs/CONTROLLER.md#what-to-watch).
- Cleaning up after anything but an Org, an Agent, an AccessPolicy and a Tool. [What happens until then](../../docs/CONTROLLER.md#deleting-and-cleaning-up).
- Parts of an Agent's release, such as Evals and rolls: [the list](../../docs/CONTROLLER.md#what-is-built-of-an-agent).
- `NotInThisVersion` in the shared checks, which accept the parts that come after version 1. The loops refuse those themselves.

## See it work

This test needs the two programs that [the tests](#run-the-tests) need, and no cluster. It takes about 2 minutes:

```sh
cd src/controller
go test -count=1 -run TheWhole -v ./loops
```

It starts two replicas with the loops of the program, on a real API server, with the controller's own rights and the admission policies. Only the products and the reader are stand-ins. It applies [examples/acme/](../../examples/acme/), and prints
what each resource says. Then two providers go down and come back, and the leader loses its connection while it sets up a second Org. This is the table while the two providers are down:

```
AccessPolicy default      Enforceable       True
                          Published         True
                          Ready             True
Agent service-agent       IdentityReady     Unknown  Waiting
                          Granted           Unknown  Waiting
                          Recoverable       Unknown  Waiting
                          GatewaysReady     Unknown  Waiting
                          RevisionReady     Unknown  Waiting
                          GatePassed        Unknown  Waiting
                          Ready             Unknown  Waiting
EgressProfile git-github  Valid             True
                          Ready             True
Model claude-haiku-4-5    Available         True
                          Ready             True
Model claude-sonnet-5-5   Available         True
                          Ready             True
Model qwen3-14b-awq       Available         False  NoAnswer
                          Ready             False  NoAnswer
Org acme                  NamespaceReady    True
                          IdentityReady     False    NoAnswer
                          SandboxesReady    Unknown  Waiting
                          TracesReady       Unknown  Waiting
                          AuditReady        Unknown  Waiting
                          Ready             False    NoAnswer
Platform default          DriversFound      True
                          ConfigValid       True
                          Reachable         False    NoAnswer
                          GatewaysDeployed  Unknown  Waiting
                          Ready             False    NoAnswer
Tool orders               OperationsFound   True
                          Published         True
                          Ready             True
Tool refunds              OperationsFound   True
                          Published         False    NotApproved
                          Ready             False    NotApproved
```

The gateway keeps what it has while the sign-in service is down. So the AccessPolicy and the Tool `orders` are still `Published`.

When all is well, the Platform is `Ready`, and its `GatewaysDeployed` is `True`. The test's stand-in for agentgateway takes the configuration, and the test checks that it has the AccessPolicy's limits, Models and operations. These two are still not `Ready`:
- **The Org.** Its `AuditReady` is `Unknown`, with `NotChecked`. A later step judges that.
- **The Agent.** Its `GatewaysReady` is `Unknown`, with `Deploying`. It needs the search of a Knowledge, and the loop for that kind isn't built. So no gateway gets the search, and the Agent isn't started. Other tests start one, with stand-ins.

The AccessPolicy is `Enforceable`: it was accepted, and is in force. It names no operation of the Tool `refunds`, so that one is `NotApproved`. The test applies the AccessPolicy last, as [Argo CD's waves](../../docs/CONTROLLER.md#with-argo-cd) do. A name that isn't there when the policy is accepted gets nothing until the policy changes.

To see the gateways' loop alone, run `go test -count=1 -run '^Test(AGateway|GatewaysDeployed|OneDeploy|OneOrgs|ARefused|AConfiguration|OnlyWhat|ARestart|ADeployThat|TheGateways|ARemoval|WhatIsTakenAway|AnOrgThatNeverStops)' -v ./loops` in this folder. Its tests move the loop's clock, so they don't wait 15 minutes.

To see the AccessPolicies' loop alone, run `go test -count=1 -run '(Policy|MadeAgainGets|AppearsLater|LostRecord|RecordThat|RulesDoNotFit|AToolIsPublished|AnEffect|CopyInMemory)' -v ./loops`. It works with the gateways' loop there, and the same stand-in.

## Write a loop

A loop is one file in [loops/](loops/), for one kind. `engine.For` makes it, and `All` in [loops.go](loops/loops.go) lists it. `engine.ForWithCleanUp` makes one that also [cleans up after a deletion](../../docs/CONTROLLER.md#deleting-and-cleaning-up). Its kind needs the right `patch` in [controller-rights.yaml](../../policies/controller-rights.yaml).
Short ones to begin from are [model.go](loops/model.go) and [egressprofile.go](loops/egressprofile.go).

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

## The images

[images.yaml](../../.github/workflows/images.yaml) publishes the images of Loopstrata's four programs to GitHub's registry. The controller and the reader come from [the Dockerfile](Dockerfile) here, `agent-proxy` from [its own](../proxy/Dockerfile), and the identity broker from [its own](../broker/Dockerfile).

| Image | What it is | Tags | How long it stays |
|---|---|---|---|
| `ghcr.io/sachiachar/loopstrata/controller`, `…/reader`, `…/agent-proxy`, `…/identity-broker` | **A release.** For use | `v0.2.0`, `latest` for the newest one, and `sha-` with 12 characters of the commit | Always |
| The same names with `-daily`, such as `…/controller-daily` | **A daily image.** The top of `main`, for tests only | The next release and the date, such as `0.3.0-dev.20261231`, `main` for the newest one, and `sha-` | Until 30 days after the next release |

**A release:** a maintainer pushes the tag. The commit must be on `main`, and its *Checks passed* must pass there. A release deletes no image.

**The daily images:** the workflow runs once a day, at 03:17 UTC, for the commit at the top of `main`. It builds all four if a file of `src/controller/`, `src/proxy/`, `src/broker/` or `src/requestid/` changed since the last images, other than a `.md` file. It also builds them if one of the four has no image. After a release, it still compares with the last daily images. The commit's *Checks passed* must pass. Pull requests build no image. A second run on one day gives its images a version of their own, such as `0.3.0-dev.20261231.2`. Before 31 December 2026 it took the version of the first run, so some older images have only their `sha-` tag.

**How long a daily image stays:** a release that comes after it starts the 30 days. A cluster that runs a daily image has that time to change to the release. The day's run then deletes the image, with [images.py](../release/images.py). It keeps what a newer image also uses, and always the image `main`. If it can't read all of that, it deletes nothing.

**The catalogue:** this lists each published image, with its version, time, commit and digest. Releases and daily images have a table each. It reads the public registry, and needs no sign-in:

```sh
python3 src/release/images.py
```

Each run of the workflow has the same list in its summary. On GitHub's page of a package, new images also say if they're a release or a daily image.

**A run by hand:** a maintainer can start the day's run early, with *Run workflow* on GitHub or `gh workflow run images.yaml --ref main`. It follows the same rules, so it builds nothing when nothing changed. The workflow refuses a run by hand on another branch or on a tag.

**The wait for the checks:** after a merge, the checks take about 8 minutes. The workflow waits for their result for up to 40 minutes, also for a release. If they fail, or no result comes, it publishes nothing. A new merge to `main` doesn't cancel the checks of the commit before it.

The next release is the lowest open [milestone](https://github.com/sachiachar/loopstrata/milestones) that is newer than the newest release tag. So close a milestone when its release is done. Until then, the daily images name the milestone after it. If no open milestone is newer, the run fails.

Each image is for `linux/amd64` and `linux/arm64`. It runs as user 65532, and has no shell. It has the system's certificate authorities, and nothing more than the program.

**Known flaws:** [a scan each day](../../docs/VULNERABILITIES.md#how-a-flaw-gets-here) looks for them in the newest release and the newest daily images.

Pull an image by its digest, never by a tag. The workflow writes the digest in its summary. Check where an image came from:

```sh
gh attestation verify oci://ghcr.io/sachiachar/loopstrata/controller@sha256:<digest> --repo sachiachar/loopstrata
```

The answer names the commit and the workflow that built it.

**The list of parts (SBOM):** each platform's image has one, in the format SPDX 2.3. It names the program's Go modules, Go itself and the system packages, each with its version. It is signed, and bound to the digest of that platform's image. So first get that digest, then the SBOM:

```sh
image=ghcr.io/sachiachar/loopstrata/controller-daily
docker buildx imagetools inspect $image:main     # shows the digest for linux/amd64 and for linux/arm64
gh attestation verify oci://$image@sha256:<digest of the platform> --repo sachiachar/loopstrata \
  --predicate-type https://spdx.dev/Document/v2.3 --format json --jq '.[0].verificationResult.statement.predicate' > sbom.json
```

For the digest of another image, or one without an SBOM, the command fails. [Trivy](../release/scanner/Dockerfile) makes the SBOM in a job that can only read. The job that signs first checks it with [sbom.py](../release/sbom.py): it must be of this image, and its Go modules must fit `go.mod`. If that fails, the run fails. The image is published by then, and has no SBOM.

**Checked with the daily images of [the first run with an SBOM](https://github.com/sachiachar/loopstrata/actions/runs/53103531535), on 1 Jan 2027:** the command above accepted the SBOM of all four programs, for both platforms. It refused an older image, and the digest of a whole image. Images from before that run have no SBOM, and neither has the release 0.2.0. No release image with an SBOM was checked yet.

To build an image yourself, run `docker build src/controller`, and add `--build-arg PROGRAM=reader` for the reader. For the two others, run `docker build -f src/proxy/Dockerfile src` or `docker build -f src/broker/Dockerfile src`.

**Checked with the release 0.2.0, on 28 Dec 2026:** the controller's and the reader's packages are public. That release still deleted the daily images before it. `gh attestation verify` accepted the controller's image.

**Checked with the first daily images of `agent-proxy` and the identity broker, on 29 Dec 2026:** both packages are public, and `gh attestation verify` accepted both images. [A cluster pulled each by its digest](https://github.com/sachiachar/loopstrata/issues/99#issuecomment-8171468882), without a pull secret. Each started as user 65532, and has no shell.

**Not checked yet:** these two images while they serve requests, a start on `arm64`, and their release images. The next release makes these packages for the first time. If GitHub makes one private, the catalogue says that nobody can pull it. Then a maintainer makes it public in its settings on GitHub. The clean-up of daily images was tested with stand-ins only: the first images that it may delete come 30 days after the release 0.3.0.

A change to a Dockerfile or to a base image is first built that night or in a run by hand, not in its pull request.

## Run the tests

You need the Go version in [go.mod](go.mod) or a newer one, and [uv](https://docs.astral.sh/uv/). The tests of `engine/`, `loops/` and `cmd/` also need an API server: set `KUBEBUILDER_ASSETS` to a folder with `etcd` and
`kube-apiserver`, such as [envtest's](https://book.kubebuilder.io/reference/envtest). Without it, they're skipped. In CI they fail instead.

```sh
cd src/controller
gofmt -l .            # prints nothing
go vet ./...
go test -count=1 -race -timeout 25m ./...
python3 ../../tests/fuzz.py FuzzAddressError FuzzCanonical FuzzDocument FuzzTools     # random inputs, for a minute each
go test -count=1 ./checks -run ReferencesAsPython -v -changes 5000 -seed 1  # 300 changes without the flags
```

The tests of `loops/` take about 18 minutes with `-race`, because they wait for real retries and for a Lease to expire. Go stops a package after 10 minutes, so keep `-timeout`. On GitHub, four jobs share them, each with its own API server. [split.py](../../tests/split.py) says which tests are in which job.

[Each fuzz test](../../docs/VULNERABILITIES.md#flaws-in-our-own-code) also runs every night on GitHub, for 10 minutes. `FuzzDocument` and `FuzzTools` try the reader with documents and with the answers of an MCP server.

**Keep a laptop awake while they run,** on macOS with `caffeinate -i go test …`. The loops compare saved times with the clock, and that goes on while the computer sleeps. So a test can see a try that comes too early.

**No test notices a mistake in these:**
- the looks after 10 minutes;
- how many resources a loop handles at the same time;
- the limit of 1 minute for a run, which the Deployment's 90 seconds depend on;
- the chance in the waiting times;
- that `/readyz` waits until every resource was read.

**Describe each test in a comment beside it:** say what must be true. [catalogue.py](../../tests/catalogue.py) makes [the list of the tests](../../docs/TESTS.md) from these comments. A new test file in `loops/` also needs its name in that script.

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

## Where the simulator differs

The console's [simulator](../console/simulator.py) shows the same resources. On 17 Dec 2026 we compared the two by hand, for the four kinds of step 2, on 18 variants of [examples/acme/](../../examples/acme/). Where the shared checks judge a condition, both give the same reason,
except where a row says otherwise.

| Case | Simulator | Controller | Right |
|---|---|---|---|
| All is well | `GatewaysDeployed`, `TracesReady`, `AuditReady` and `Ready` are `True` | `Unknown`. After this comparison, the gateways' loop came to judge `GatewaysDeployed`, and the Org's loop `TracesReady` | Both: the simulator shows the finished product. The controller can't judge the others yet |
| A provider is down | `NotAnswering` (Platform), `Failed` (Org), `ProviderDown` (Model) | `NoAnswer` | The controller. [The reasons](../../docs/CONTROLLER.md#the-reasons) don't have the others |
| There's no Platform | All is `True` | `False`, `NoPlatform` | The controller |
| The identity provider lacks a credential, or has the wrong driver | The Org's `IdentityReady` is `True` | `False`, with the Platform's reason | The controller |
| An Org's `defaultEgress` names a profile | `usedBy` doesn't count its Agents | Counts them | The controller |
| An Org's `defaultEgress` names a profile that isn't there | `Ready` is `False`, `NotFound` | `Unknown`, `NotChecked`, if the Org has an audit | The simulator, for a reader. The controller follows the rule that the first condition that isn't `True` decides, and says `NotFound` once later steps judge the others |
| A part that comes after version 1 | Works, or has another reason | `False`, `NotInThisVersion` | Both: the demo shows those parts |
| A Tool with an `openapi` backend, all well. Read in the simulator's code, and not compared on variants | `Published` and `Ready` are `True` | `Published` and `Ready` are `False`, `NotApproved` | Both: the simulator shows the finished product. The controller can't approve a host yet |

The simulator isn't corrected yet.

## Dependencies

[cel-go](https://github.com/cel-expr/cel-go) runs the CEL rules in the drivers' schemas, as the API server does for ours. [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime) 0.25.3 runs the loops, with
the Kubernetes modules 0.37.0, which it was tested with. Update them together.
[Substrate's own Go package](https://pkg.go.dev/go.ate.dev/substrate) 1.1.0 and gRPC call Substrate. Keep it at exactly the version that's installed. It asks for a pre-release of the Kubernetes libraries, so `replace` lines keep the release. Change these in the `go.mod` of `src/proxy/` and `src/broker/` too: [a test](../../tests/github/test_go_modules.py) compares them.
[golang.org/x/net](https://pkg.go.dev/golang.org/x/net/dns/dnsmessage) reads the answers of DNS in the reader, which must see a `CNAME`. It came with gRPC already.
The rest comes with these: 68 modules are in the program. The licences are Apache-2.0, BSD, MIT and ISC.
