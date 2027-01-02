<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The controller, version 1

**Status: mostly design.** [Steps 1 and 2a](#the-order-to-build-it-in) are built, in [src/controller/](../src/controller/README.md): the loops for Platform, Org, Model and EgressProfile. They were tested on a real API server, with stand-ins for the products.
Of step 3, [the reader](#reading-what-an-org-points-to), the loops for [Tools](#tool) and [AccessPolicies](#accesspolicy), and [the gateways' loop](#what-the-gateways-loop-does-now) are built. These were tested with a stand-in for the gateway. They also ran with a real one, [for two Orgs on a real cluster](../tests/two-customers/README.md#results).
Of step 4, [the loop for a `service` without Evals](#what-is-built-of-an-agent) is built. It gives an agent its account and its routes, and starts, releases and replaces its sandboxes. It ran with stand-ins for the products, and [on a real cluster](../tests/two-customers/README.md#results) with a test agent.
**The program has these drivers:** for Keycloak and Substrate, [what an Org needs of them](#org). Keycloak's also keeps [an agent's client](DRIVERS.md#token-requests), and Substrate's makes templates, sandboxes and egress policies. Those for [model services](#model) say whether these answer. Langfuse's checks [an Org's project and its key](#the-key-for-traces). agentgateway's renders, deploys and asks each copy which rules it uses. It [ran together with the gateways' loop](../tests/agentgateway/README.md#the-joint-run) on 25 Dec 2026, for Models only. That day, the whole controller also ran for two Orgs [on a real cluster](../tests/two-customers/README.md#results), with Keycloak, agentgateway, Langfuse and Substrate. On 27 Dec, test agents ran there too. The loops and Keycloak's driver [ran with a real Keycloak](../tests/keycloak/README.md#results) on 17 Dec 2026. Before these, the program ran in a cluster once, [on 17 Dec 2026](../tests/cluster/README.md#the-driver). What's said of Substrate was read in the docs and code of 1.0.1 on 14 Dec 2026, and again in those of 1.1.0 on 27 Dec. For controller-runtime it was 0.25.3, on 14 Dec. [The admission policies](#what-the-admission-policies-refuse) were tested on an API server too.
A throwaway cluster answered [some questions about Substrate](#answered) on 17 Dec 2026.

| To learn | Read |
|---|---|
| What the controller is, and why it exists | [What it is](#what-it-is), [Terms and abbreviations](#terms-and-abbreviations) |
| What it does and does not do in version 1 | [What version 1 covers](#what-version-1-covers) |
| How it works | [The shape](#the-shape), [What it stores](#what-it-stores), [Each kind](#each-kind), [Gateways](#gateways), [Releasing](#releasing), [Holds](#holds) |
| How it protects customers from each other | [Security](#security), [Loopholes closed](#loopholes-closed) |
| How to run it | [Operating it](#operating-it), [When something is down](#when-something-is-down), [Settings](#settings) |
| How to build it | [Where the code goes](#where-the-code-goes), [Testing it](#testing-it), [The order to build it in](#the-order-to-build-it-in) |

## What it is

The controller is the program at the centre of Loopstrata. It runs in the Kubernetes cluster. People write in git what they want: their customers, their agents and each agent's rights. The controller reads this,
and sets up the other products to match. It then continues to compare the two, and corrects each difference.

```mermaid
flowchart LR
    people(["Platform admins, security owner,<br/>agents' teams"]) -- "write resources" --> git[("git")]
    git -- "Argo CD" --> k8s[("Kubernetes API")]
    k8s -- "what is wanted" --> ctl["controller"]
    ctl -- "status: what is true" --> k8s
    ctl --> idp["identity provider"]
    ctl --> gw["model and tool gateways"]
    ctl --> kb["knowledge base"]
    ctl --> traces["trace store"]
    ctl --> sub["Substrate:<br/>agents in sandboxes"]
    users(["users"]) --> proxy["agent-proxy"] --> sub
```

**An example.** A team commits an Agent with a new image:
1. The controller makes sure that the agent has an identity, and that its rights are granted and in force.
2. It starts the new version in a sandbox, beside the version that serves.
3. It runs the tests that the Agent names.
4. If they pass, it sends users' requests to the new version. If one fails, the old version continues to serve.

### Why it exists

| Without it | With it |
|---|---|
| A new customer or agent needs a change in each product, by hand | One set of resources in git sets up all the products |
| Each product has its own copy of the rights, and the copies become different | All the gateways get their rights from one AccessPolicy. Status says when they are in force |
| A bad version of an agent can reach users | A new version serves only after its tests pass |
| To stop an agent takes a deploy | A Hold stops it at once, and the controller confirms that it stopped |
| Nobody can see the state of the whole platform | Each resource's status says what is true, what is missing and who must act |

### What it does not do

- **It handles no user's request.** Requests go through `agent-proxy`, the sandboxes and the gateways. They continue when the controller is down.
- **It checks no call.** The gateways do, with the configuration that the controller gives them.
- **It decides no rights.** The security owner does, in the AccessPolicy.
- **It doesn't make an agent good.** The agent's owner is responsible for what the agent does: [who is responsible for what](ARCHITECTURE.md#loopstrata-and-the-agents-owner).
- **It uses no model.** Fixed rules decide each step, so the same resources always give the same result.
- **It manages no users.** The Org admin does, in the identity provider.
- **It installs none of the products.** They must be there before it.

### Who uses it

| Person | Writes | Looks at |
|---|---|---|
| Cluster admin | No resource of ours. Installs the CRDs, the admission policies and the controller's rights | Whether the cluster is healthy |
| Platform admin | Platform, Org, Model. Configures and upgrades the controller | The Platform's status, metrics and alerts |
| Security owner | AccessPolicy, EgressProfile | Whether a policy is `Published` |
| Agent's team | Agent, Eval | Whether a release passed |
| [Risk owner](ARCHITECTURE.md#the-risk-owner), if there is one | No resource but a Hold. Reviews agents and Loops in git | Evals' results, refusals and approvals |
| Owner of an API or of documents | Tool, Knowledge | Whether it is `Published` |
| Security owner, Platform admin, Risk owner or agent's team | Hold | Whether it is `Stopped` |

[ARCHITECTURE.md](ARCHITECTURE.md#who-is-responsible) says who is responsible for each activity, and how [the three admins](ARCHITECTURE.md#three-admins) differ. [API.md](API.md) describes the resources. [ARCHITECTURE.md](ARCHITECTURE.md) shows how the products work together. This document says how the controller does its part.

## Terms and abbreviations

| Term | Meaning |
|---|---|
| **Accepted policy** | The AccessPolicy in force. It stays in force until a newer one is `Enforceable` |
| **Actor** | Substrate's word for a sandbox |
| **Admission policy** | A rule in the Kubernetes API server that refuses a write |
| **`agent-proxy`** | The part of Loopstrata that receives users' requests and sends them to an agent's sandbox. [More](AGENT-PROXY.md) |
| **Agent** | A worker that Loopstrata runs: an image, with an identity, grants and a sandbox. [How it differs from a harness and a Loop](API.md#agent-harness-and-loop) |
| **Archetype** | How an agent runs: `service`, `session` or `task`. Version 1 has `service` only |
| **`ateapi`** | Substrate's API. The controller uses it to make sandboxes |
| **Atespace** | Substrate's space for sandboxes that belong together. Each Org has one |
| **Candidate** | A new revision that does not serve yet |
| **Cluster admin** | Looks after the Kubernetes cluster, and can change everything in it |
| **Cold start** | The start of a sandbox from its image, without a snapshot |
| **Condition** | One line of a resource's status: `True`, `False` or `Unknown`, with a reason |
| **Deploy** | The replacement of a gateway's configuration |
| **Driver** | The code that connects one product to Loopstrata |
| **Egress** | Connections from a sandbox to other hosts |
| **Eval** | A test of an agent. One that **blocks** must pass before a revision serves |
| **Finalizer** | A mark that keeps a deleted resource until the controller has cleaned up |
| **Gate** | The Evals that block, together |
| **Generation** | The number that Kubernetes increases when a resource's `spec` changes |
| **Grant** | The rights that an AccessPolicy gives to one agent |
| **Harness** | A finished program that works on a goal with a model and tools, such as Claude Code. An Agent's image can hold one, from version 2 |
| **Hold** | A resource that stops an agent, or a whole Org, at once |
| **Identity broker** | Our service that adds the user's token to an agent's calls, outside the sandbox. [More](IDENTITY-BROKER.md) |
| **Kind** | A type of resource, such as Agent or Org |
| **Leader** | The one replica of the controller that works. It holds the **Lease** |
| **Loop** | In this document, code that compares what is wanted with what is there, for one kind. The kind **Loop**, with a capital letter, is a business process, and is not in version 1 |
| **Org** | A customer |
| **Org admin** | Looks after one customer's users and their roles, at the identity provider |
| **Owner mark** | The uid of the Org or Agent that an object was made for |
| **Platform admin** | Looks after Loopstrata and its providers, for all Orgs |
| **Platform's part** | What a template has from the Platform and the Org, such as a gateway's address, and not from the Agent |
| **Provider** | One product that the Platform uses, such as an identity provider |
| **Reader** | The process without rights that opens addresses that an Org's team wrote |
| **Revision** | One version of an Agent: its image, settings, resources and port |
| **Roll** | The replacement of a revision's sandboxes, without a new revision |
| **Sandbox** | The isolated place where an agent runs |
| **Snapshot** | A stored copy of a sandbox's memory and files |
| **`spec`, `status`** | The two parts of a resource: what people want, and what the controller found |
| **Substrate** | Agent Substrate, the open-source product that runs the sandboxes |
| **Template** | What Substrate makes a sandbox from |
| **Tunnel** | The way from a gateway outside the cluster to a Service in it |

| Abbreviation | Meaning |
|---|---|
| **A2A** | Agent2Agent, the protocol that clients use to talk to an agent |
| **API** | Application programming interface |
| **CEL** | Common Expression Language, for rules in Kubernetes resources |
| **CI** | Continuous integration: the checks that run on each pull request |
| **CRD** | CustomResourceDefinition: it adds a kind to Kubernetes |
| **DNS** | Domain Name System |
| **gRPC** | A protocol for calls between programs. `ateapi` uses it |
| **JSON** | JavaScript Object Notation, a data format |
| **MCP** | Model Context Protocol, the protocol that agents use to call tools |
| **RBAC** | Role-based access control: Kubernetes' rights |
| **uid** | The unique id that Kubernetes gives each resource. It is never used again |

## What version 1 covers

| In | Refused, with the reason in its status |
|---|---|
| Platform, Org, EgressProfile, Model, Knowledge, AccessPolicy, Hold | Memory, Loop |
| Agent with `archetype: service` | `session` and `task` |
| Tool with an `openapi` or `mcp` backend, and the Tool a Knowledge publishes | `codeSandbox` and `memory` backends |
| Eval with `cases` | Eval with `conversations` |
| Grants, sets, limits and budgets in tokens, in an AccessPolicy and an Org | `approvals`, `costPerMonth`, `warnAt` and `then` |
| A Knowledge that uses the knowledge base's own embedding model | `embeddingModel`, [for now](#a-knowledge-base-and-the-model-gateway) |
| A Knowledge's `git` sources | `bucket` sources |
| A Hold on an Agent or an Org | A Hold on a Loop |
| An Org's `audit`, with `calls` or `conversations` | – |
| An Org's own `identity`, `models`, `tools`, `knowledge`, `traces` or `audit` in `use`, with the drivers of version 1 | Its own `code`, `history` or `memory` |
| The Platform's other parts in `use` | `code`, `history`, `memory` and `state` in its `use` |

This is version 1 of the [roadmap](../ROADMAP.md), and nothing here prepares for the later ones. They start once this one is [stable](#when-version-1-is-stable).

**A refusal is never silent.** The resource is accepted by the API server, and its first condition is `False` with the reason `NotInThisVersion`. For an
AccessPolicy that condition is `Enforceable`, so the version before stays in force. Nothing is created for a refused resource.

`approvals` are refused although nothing in version 1 runs unattended, because a policy that looks enforced and isn't is worse than none.

**[examples/acme/](../examples/acme/) has only what version 1 accepts,** and a test keeps it so. [examples/demo/](../examples/demo/) adds what comes later, for the console:
the Memory, the Loop, the code sandbox, `approvals`, `embeddingModel`, and the providers they need. Version 1 refuses those.

## The shape

```mermaid
flowchart LR
    k8s[("Kubernetes API<br/>resources")] -- watch --> world["the world<br/>(a copy in memory)"]
    world --> loops["a loop for each kind"]
    world --> gwloop["a loop for each gateway"]
    loops -- status --> k8s
    gwloop -- status --> k8s
    loops --> drivers["drivers: identity,<br/>knowledge, traces"]
    loops --> ate["Substrate's API<br/>(ateapi)"]
    loops --> work["slow work<br/>(starts, Evals, ingestion)"]
    work -- "done: run the loop again" --> loops
    gwloop --> gw["gateway drivers"]
```

- **One Deployment, two replicas, one at work.** They elect a leader through a Lease. The other waits, and takes over if the leader goes.
- **Agents don't need it to answer.** `agent-proxy` and the gateways serve without it, and the proxy still refuses what's held.
- **A loop compares what's wanted with what's there,** then takes the next step. It never relies on having seen an event, so a missed one only costs time.
- **A loop never waits for something slow.** Starting a sandbox, running an Eval and ingesting documents happen beside it, at most one at a time for each resource.
  When one ends, the loop runs again.
- **The controller never opens an address that an Org's team wrote.** A second process without rights does: [the reader](#reading-what-an-org-points-to).
- **Each write says which version it read.** Kubernetes and `ateapi` both refuse a write based on an old version. The loop then reads again. This is normal, so the log doesn't show it as an error.

### What wakes a loop

| Loop for | Its own change, and a change to | Looks again after |
|---|---|---|
| Platform | Secrets its providers name (seen by looking, not by watching) | 1 min: are providers answering? While one gives no answer and nothing else is wrong, sooner: after 1 s, then later each time, up to 1 min |
| Org | Platform and its status, EgressProfiles (`defaultEgress` names them), other Orgs (two can't share a trace store) | 10 min. 1 min while `TracesReady` is `False`: the store's key often comes after the Org. Also 1 min if [only the store's address](#the-key-for-traces) keeps agents from reading |
| EgressProfile | Platform, Agents, Orgs | 10 min |
| Model | Platform and its status, Orgs | 10 min |
| Tool | Platform, Orgs. For `Published` also the Platform's status and the AccessPolicy | 10 min: has the OpenAPI document changed? For `Published`: 30 s, and 10 s during a deploy |
| Knowledge | Platform, Org, AccessPolicy, its Tool | `refresh` |
| AccessPolicy | Org, Platform, Tools, Models, Agents, EgressProfiles | 30 s, and 10 s until it's `Published`: its gateways going live wakes no loop |
| Agent | Org, AccessPolicy, EgressProfiles, Tools, Models, Evals, Holds; its gateways going live | 15 s: one list of sandboxes for each Org, shared by its Agents. Today each Agent asks for its own: every 10 s until its rights are live, then every 15 s. Gateways that go live wake no loop |
| An Org's routes for the identity broker | Org, Platform, Models, Agents, AccessPolicy | 1 min |
| Eval | Its ConfigMap, Org, Agents | 10 min |
| Hold | Agents | 5 s until `Stopped`, then 1 min |
| A gateway | Everything in its configuration, but the Secrets | 1 s in the first 30 s of a deploy, then 10 s. Else 30 s |

**In the loops that are built, a status wakes no other loop, with a few exceptions.** Each write of a status would otherwise make the controller call products again, for every Org. The exceptions are the Platform's status, and the parts of a status that the gateways' loop reads: an Org's place at its identity provider, an Agent's identity client, a Model's `Available`, and a Tool's operations. The Agents' loop and the routes' loop also read parts of a status: an Org's places, the conditions of an AccessPolicy, a Tool's operations and an Agent's audience. The loop that reads a Tool's document is woken by no status, so a deploy at a gateway doesn't have every document read again. The AccessPolicies' loop also wakes the gateways' loop, when it has written `policy-<org>`: no loop watches that ConfigMap. A later step adds the statuses that its loops read.

`ateapi` has no watch, so sandboxes are listed. A crash is noticed within 15 seconds. An agent's process that hangs or exits while its sandbox stays up isn't a crash for Substrate: [`agent-proxy` notices it](ARCHITECTURE.md#an-agent-that-hangs-or-exits).

### Why Go

Go with [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime). It replaces the earlier choice of Python and kopf, made before there was any code.

| | Go, controller-runtime | Python, [kopf](https://github.com/nolar/kopf) 1.45.2 |
|---|---|---|
| **Loops** | A queue for each kind, with retries and "look again after" | Made for handlers of events, with progress kept in annotations |
| **Two replicas** | Leader election is built in | Its docs say to run one, since two on the same objects collide. Standbys need distinct priorities |
| **Substrate** | Its generated client is a Go package, `go.ate.dev/substrate/api/ateapi/v1` | A client generated from the `.proto` |
| **The checks in `src/schema/`** | Ported, and kept in step ([below](#one-set-of-rules-in-two-languages)) | Used as they are |

The first two rows decided it. That Substrate is written in Go helps, but its API is gRPC, which any language can call.

## Where the code goes

```
src/controller/            a Go module
  cmd/controller/          the program: its settings, its drivers and its loops
  cmd/reader/              reads documents and repositories, without rights
  reader/                  what the reader does, and how the controller asks it
  api/v1alpha1/            the kinds as Go types        (generated)
  catalogue/               the drivers' descriptions, and parts of the model    (generated)
  checks/                  references, rights, a driver's settings, the revision's hash
  status/                  conditions, in their order
  follow/                  a view of the cluster that knows its age, for agent-proxy and the broker
  routes/                  the format of routes-<org>
  engine/                  what every loop runs in: leader election, waking, retries, reading, writing a status
  testcluster/             an API server for tests, with the policies and the controller's rights
  loops/                   one file for each kind, and one for the gateways: collect, render, batch, deploy, confirm
  release/                 an Agent's revisions
  evals/                   runs `cases`
  drivers/                 the parts' interfaces, a credential and its hosts
    <module>/<provider>/   what each driver does
    modelservices/         one check for all model services
src/proxy/                 agent-proxy: a program of its own
src/broker/                the identity broker: another. It takes the format of its routes and the view from the controller's code
src/requestid/             the id that the proxy seals and the broker opens
src/audit/                 the audit service: another
```

**What exists:** `cmd/controller/`, `cmd/reader/`, `reader/`, `api/`, `catalogue/`, `checks/`, `status/`, `follow/`, `routes/`, `proxies/`, `engine/`, `testcluster/`, the interfaces and [some drivers](../src/controller/README.md) in `drivers/`, and nine loops in `loops/`. Two of them are for no kind of their own: `loops/gateways.go`, and `loops/routes.go` for the identity broker. agentgateway's driver is in `drivers/gateways/`. Of the other programs, [most of `src/proxy/`](../src/proxy/README.md), [`src/broker/`](../src/broker/README.md) and `src/requestid/` exist.

- **`src/schema/model.py` stays the only source.** `generate.py` also writes the catalogue and the Go types, and `--check` fails if they're out of date.
- **Drivers are compiled in.** Version 1 has `keycloak`, `akamai-ai-api-manager`, `agentgateway`, `anthropic`, `openai-compatible`, `ragflow`, `langfuse`, `otlp` and `substrate`.
  The audit service has `s3`, which the controller doesn't use itself. A driver that's described but in neither list isn't `DriversFound`.
- **No driver is imported by a loop.** Loops know the parts' interfaces only, so nothing about a product gets into them.

### One set of rules, in two languages

CI and the console check resources in Python. The controller must reach the same verdicts in Go.

| In Python | In the controller |
|---|---|
| Schemas and CEL rules of the kinds | Not ported: the API server applies them |
| `references.py`: references, rights, operations | Ported, function by function: [references.go](../src/controller/checks/references.go) |
| `check_config` in `checks.py`: a driver's settings | Ported, over the catalogue. Rules run in cel-go |
| `revision_hash` | Ported, over [a fixed form](#the-revisions-hash) of the JSON |
| The order of conditions (`CONDITIONS`), and how `Ready` sums them up | Ported |

**A check returns findings.** In Python they are the type `Finding` in [findings.py](../src/schema/findings.py):

| Part | Is |
|---|---|
| `kind`, `org`, `name` | The resource. `org` is `null` for a cluster-wide kind, so also for an Org |
| `condition` | The condition that the finding makes `False`. `null` if it makes none `False`, such as a name in `status.unknown` |
| `reason` | The cause, for programs. [The reasons](#the-reasons) has them all |
| `message` | The cause, for people. It never repeats a value from a `config`. It shows only the scheme, host and port of an address, since the rest can hold a secret. It doesn't name another Org |

CI and the console show a finding as a sentence. The sentence does not name the Org, so a program uses the parts.

**Shared cases keep the two languages in step.** They are in [tests/fixtures/cases/](../tests/fixtures/cases/):

| File | Holds |
|---|---|
| `base.json` | Complete resources, with their defaults. Also the drivers that only the tests have (`drivers`) |
| `hashes.json` | Agents' specs, and [the hash](#the-revisions-hash) of each |
| Each other file | One case: what it adds, replaces (`put`) and removes in `base.json`, and the findings. Some take a feature from a driver (`withoutFeature`) |

- **Nobody writes these files by hand.** [cases.py](../tests/schema/cases.py) makes them from the cases in [test_model.py](../tests/schema/test_model.py). A test fails if they are out of date.
- **Both languages must run every case.** The findings must be the same, in any order. Only the words of a `ConfigInvalid` can differ.
- **Random changes look for what the cases miss.** [A test](../src/controller/checks/cases_test.go) changes `base.json` and the cases at random, and compares what the two languages find.
- **Go refuses a little more.** [The README](../src/controller/README.md#where-it-differs-from-python) has the few inputs where it does.
- **The order of the resources doesn't matter.** A cache has no fixed order. Both languages' tests run each case in two orders.
- **The message of a `ConfigInvalid` names the field, and never its value.** A person could have put a secret there by mistake.
- **A new rule needs a case for what it refuses.** A test fails without one.
- **A stand-in driver tests what no driver of the catalogue does.** `one-issuer` gives all Orgs one issuer, as a driver made elsewhere can. [test_model.py](../tests/schema/test_model.py) describes it, and the controller's loops don't know it.

These checks came last, or are in one language only:

| Check | Refused with the reason | In Python and in Go |
|---|---|---|
| A `service` or `session` agent that's granted an operation which acts as the agent, and which no role may use ([why](#agent)) | `NoRole` | Yes |
| An `internal` EgressProfile's host that isn't a Service in the agent's own Org ([why](#egressprofile)) | `HostNotAllowed` | Yes |
| An Org's `limits.agents`: the newest Agents over the limit ([how](#the-limit-of-agents)) | `OverLimit` | Yes |
| A grant for an Agent or Tool with another uid than the accepted policy recorded ([why](#accesspolicy)) | `NewOwner` | Never: files in git have no uid, so only the controller can check it |

#### The limit of Agents

An Agent over `limits.agents` is not `Granted`. Those over it are the newest, by `metadata.creationTimestamp`. Two with the same time are in the order of their names.

**Files in git have no such time.** The order of the files or commits says nothing certain about it. So the check says only what is true:

| The resources come from | Finding |
|---|---|
| An API server: each Agent of the Org has its time | One for each Agent over the limit, which makes `Granted` `False` |
| Git: one Agent or more has no time | One for the Org, with the number of its Agents and the limit. It names no Agent, and has no condition. CI fails |

An Agent that is being deleted counts until it's gone, since its sandboxes can still run.

### The reasons

Every reason of a condition that isn't `True`. `Both` are the shared checks' reasons. `Controller` are those that only the running controller can know.

**Given now,** on a Platform, an Org, a Model, an EgressProfile, a Tool, an AccessPolicy and an Agent only: what the shared checks find for these kinds, and `KeyCanRead`, `NoAnswer`, `NotApproved`, `NotChecked`, `NotInThisVersion`, `NotOurs`, `Refused` and `Waiting`. The Platform's `GatewaysDeployed`, and `Published` of a Tool and an AccessPolicy, also give `Deploying`, `NotLive`, `WrongPart` and a gateway driver's own reasons. `Published` also gives `DeployFailed`, `KeysMissing` and `TooLarge`. A Tool gives `NewOwner`, and its `OperationsFound` gives `UnsafeDocument` and `TooLarge`. `Enforceable` of an AccessPolicy gives `TooLarge`. `Granted` of an Agent gives `NewOwner`, and its `GatewaysReady` gives what `Published` gives. Its `RevisionReady` gives `ConnectionsOpen`, `Crashing`, `EgressNotApplied`, `RollFailed`, `StartFailed` and what Substrate's driver says. `Ready` gives `Held`. The first condition of an AccessPolicy, an Agent, an Org and a Tool that's being deleted gives `Deleting` and `DeletionBlocked`. An Org's also gives `NamespaceInUse`. Nothing gives the other reasons of the controller yet.

| Reason | Means | Given by |
|---|---|---|
| `CannotSignIn` | The model gateway of an Org has no way to sign in to the Model's provider | Both |
| `ConfigInvalid` | A `config` doesn't pass its driver's schema | Both |
| `CredentialMissing` | A provider names no Secret, and its driver needs one. In the controller, also a Secret that isn't there or lacks a key, or [one that isn't for the Org of the Tool or the Agent](#who-puts-a-key-where) | Both |
| `DriverNotFound` | No driver has that name | Both |
| `HostNotAllowed` | An address that the platform doesn't open ([a Tool's or a source's](#reading-what-an-org-points-to), [an `internal` profile's](#egressprofile)). In the controller, also a host that [a Secret doesn't name](#where-a-secret-may-be-sent) | Both |
| `InputMissing` | A Loop doesn't give a stage's Agent an input that it takes | Both |
| `NameTaken` | A Tool that somebody wrote has the name of the Tool that a Knowledge or a Memory publishes | Both |
| `NeedsUser` | A run that nobody asks for needs an operation that acts as the user | Both |
| `NoApprover` | A run that nobody asks for needs an `irreversible` operation, and `approvals` don't say who approves it | Both |
| `NoPlatform` | There is no Platform named `default`. Nothing else is checked | Both |
| `NoPrice` | A budget or a limit is in money, and a Model has no `price` | Both |
| `NoProvider` | Neither the Platform nor the Org uses a provider for a part that this needs | Both |
| `NoRole` | The agent is granted an operation that acts as the agent, and [no role may use it](#agent) | Both |
| `NoStarter` | People start a Loop, and the AccessPolicy's `loops` don't say who may | Both |
| `NotAnOrg` | The namespace isn't an Org's. Nothing is made for the resource, so its first condition is `False` | Both |
| `NotFound` | It names something that isn't there, such as a provider, an EgressProfile, a Model or a role | Both |
| `NotGranted` | The AccessPolicy doesn't grant an agent or a service what it needs | Both |
| `NotRepeatable` | `attempts` is more than 1, and a second run could repeat a change | Both |
| `NotSupported` | The driver can't do what's asked | Both |
| `OverLimit` | The Org has more Agents than [its limit](#the-limit-of-agents) | Both |
| `SameAudience` | Two providers get [the same audience](#the-audience-of-a-gateway), so a token for one would work at the other | Both |
| `SameModel` | An Eval is judged by a Model that the agent uses itself | Both |
| `SharedProvider` | Two things that must be apart share a provider or a store: Orgs' traces, or the audit record and the history | Both |
| `TokensNotAccepted` | The Org's tokens have an issuer of their own, and a shared gateway or sandbox accepts only one | Both |
| `UrlMissing` | A provider has no `url`, and its driver needs one | Both |
| `UserNotAllowed` | The role of an Eval's user may not use the agent | Both |
| `Withheld` | A set names an `irreversible` operation, and a set never grants those. It's in `status.withheld` | Both |
| `WrongAgent` | A Loop's stage isn't a `task` Agent of the Org without a `schedule` | Both |
| `WrongModel` | The Model is of another kind or format than this needs | Both |
| `WrongOperation` | A Loop's target isn't a `read` operation that acts as the agent | Both |
| `WrongPart` | The provider's driver can't be used for that part | Both |
| `ConnectionsOpen` | A host or a credential was taken away, and [a sandbox that could use it](#connections-that-stay-open) still runs. The condition is `Unknown` | Controller |
| `Crashing` | The revision's sandbox [crashed three times](#when-the-platforms-part-changes) in 10 minutes | Controller |
| `Deleting` | It's being deleted, and [the controller cleans up](#deleting-and-cleaning-up). The condition is `Unknown` | Controller |
| `DeletionBlocked` | [The deletion](#deleting-and-cleaning-up) can't go on, such as when a provider is down. The message names it | Controller |
| `Deploying` | A gateway's [deploy](#gateways) is under way, or waits for others to share it. The condition is `Unknown` | Controller |
| `DeployFailed` | This change alone makes [a gateway's deploy](#gateways) fail | Controller |
| `EgressNotApplied` | A running sandbox has an [older egress policy](#when-a-right-is-taken-away) | Controller |
| `GateFailed` | A blocking Eval failed on the revision that serves, after [a new right](#agent) | Controller |
| `Held` | [A Hold](#hold) stops it. Only `Ready` has this reason | Controller |
| `KeyCanRead` | The trace store's key [can read traces](#the-key-for-traces), or the store doesn't show that it can't. And its address doesn't refuse all but new traces | Controller |
| `KeysMissing` | A gateway doesn't have the keys of the Org's issuer yet, so it [refuses each of the Org's tokens](#a-tool-that-doesnt-go-live). If it lasts, look if the gateway can reach the issuer | Controller |
| `NamespaceInUse` | The Org is being deleted, and [its namespace](#deleting-and-cleaning-up) has a customer's own objects | Controller |
| `NoAnswer` | A provider is down, slow or busy. The controller tries again | Controller |
| `NewOwner` | The grant was for [an earlier Agent or Tool](#accesspolicy) of that name | Controller |
| `NoSearch` | The [search service](#knowledge) isn't there | Controller |
| `NotApproved` | The security owner hasn't approved [the Tool, its host or one of its operations](#tool) | Controller |
| `NotATestUser` | An Eval's user doesn't have [the mark of a test user](#eval) | Controller |
| `NotInThisVersion` | [Version 1](#what-version-1-covers) doesn't have it | Controller |
| `NotLive` | A gateway's [deploy](#gateways) isn't live on every copy 15 minutes after it was sent. The controller sends it again, later and later | Controller |
| `NotOurs` | The object has [another owner mark, or none](#the-owner-mark) | Controller |
| `Refused` | A provider, or the API server, said no. An example is a credential that isn't accepted. A person must act | Controller |
| `RollFailed` | The new sandboxes of [a roll](#when-the-platforms-part-changes) don't start | Controller |
| `StartFailed` | The candidate's sandbox [doesn't start](#sandboxes-of-a-service) | Controller |
| `TooLarge` | The AccessPolicy, or the rules that come from it, don't fit in [the records](#what-it-stores). Or the trimmed copy of a Tool's OpenAPI document doesn't fit in [a ConfigMap](#the-trimmed-copy) | Controller |
| `UnsafeDocument` | No gateway can serve [a Tool's OpenAPI document](#the-trimmed-copy) safely. The message says which rule it breaks. Also for [an MCP server that offers two tools with one name](#the-tools-of-an-mcp-server) | Controller |
| `NotChecked` | No loop has judged this condition yet, so it's `Unknown` | Controller |
| `Waiting` | A condition before this one isn't `True` ([Status](#status)). On an AccessPolicy's `Enforceable`: [it waits for the document of a Tool](#waiting-for-a-document) | Controller |

`NotInThisVersion` is not in the shared checks. [examples/demo/](../examples/demo/) and the console have the parts that come after version 1, and the checks in Python accept those.

### The revision's hash

The hash says whether a revision is new. If the same Agent gave another hash after an upgrade, the controller would release every agent again. So the hash has a fixed form with a number, such as `1-53a6050add252555`.

Form 1 is the first 16 characters of the SHA-256 of this JSON:
- `image`, `settings`, `resources` and `port`, with their defaults;
- keys in order, no spaces, and text as it is. Go changes `<`, `>` and `&` unless told not to;
- a whole number without a fraction: `1.0` is `1`;
- an integer of more than 64 bits as the nearest double, which is how the API server keeps it.

| When | Then |
|---|---|
| The form must change | The new form gets the number 2. The controller compares a revision in the form that its stored hash has, and uses form 2 for new ones |
| A default of one of the four fields must change | Not in the same version of the API. It would change each Agent that uses the default |

[A test](../tests/schema/test_model.py) has a fixed Agent and its hash, and fails if the hash changes. `hashes.json` in [the shared cases](#one-set-of-rules-in-two-languages) has more, for both languages.
A test also sends each to a real API server, and gets the same hash for what comes back.

## What it stores

There's no database. What's wanted is in git, and the rest is in these places:

| Where | What |
|---|---|
| Each resource's status | Conditions, revisions, Evals' results, ids given by providers |
| Substrate | Templates and sandboxes |
| The Secret `traces`, in the Org's namespace | [The trace store's key](#the-key-for-traces), added outside the sandbox |
| The Secret `egress`, in the Org's namespace | Copies of [the keys of EgressProfiles](#the-key-of-an-egressprofile) that the Org's agents use, added outside the sandbox |
| The Secrets `<org>--<agent>` and the ConfigMaps `routes-<org>`, in the namespace `loopstrata-broker` | [What the identity broker needs](#what-the-controller-does-for-the-identity-broker) |
| ConfigMap `policy-<org>`, in the controller's namespace | The AccessPolicy last accepted, in full, and its hash. Also the uids of the Org, and of [each Agent and Tool it names](#accesspolicy), each Tool's kind of backend, host, server and `actsAs`, and [what each of its operations does](#tool). [Its format](AGENT-PROXY.md#who-may-use-an-agent) |
| ConfigMap `signin-<org>`, in the controller's namespace | [How `agent-proxy` checks a token](AGENT-PROXY.md#what-the-controller-gives-it) for that Org's agents, and the Org's uid |
| ConfigMap `live-<org>--<provider>`, in the controller's namespace | For one Org at one gateway, in each part: the rules that are live, and those being deployed, with the hash of the configuration that first gave them and the hash of their policy record. Each policy record once, two at most. Also a change of the Org's that [the gateway refused](#gateways), whether its change is a suspect, and `replaced`: whether a copy can still have rights of the Org's that were taken away |
| ConfigMap `live--<provider>`, in the controller's namespace | For one gateway, in each part: where the last deploy went, as the driver and its settings. Also the hash that's live, and the deploy under way, with its start. Both also name [the Orgs whose rules stayed as they were](#what-it-stores), as `kept`. In the part `models`, both have each Model's uid and a hash of it. Also `replaced`, if a copy can have [a deploy that was replaced](#a-right-thats-taken-away-at-a-gateway). Also the tries after a failure, and when the next one is |
| ConfigMap `openapi-<uid>-<hash>`, in the controller's namespace | [The trimmed copy](#the-trimmed-copy) of a Tool's OpenAPI document, with the Tool's uid and the copy's hash in the name |

**Why the ConfigMaps for policies and gateways.** An AccessPolicy that can't be enforced leaves the version before in force, but the cluster holds only the new one, and status only a hash.
And a deploy takes minutes: after a restart in the middle of one, the controller must still know what the live configuration allows.

**They have a limit.** A ConfigMap holds at most 1 MiB. So an AccessPolicy of more than 400 KiB isn't `Enforceable`, with the reason `TooLarge`.
That leaves room for two policy records in `live-<org>--<provider>`. The record holds each policy record once, by its hash, and holds two at most:
- those that a part deploys. A part deploys a new policy only if the other part deploys the same one, or none. Otherwise it waits: it takes away what the new policy takes away, and gives nothing new.
- the newest that went live. The parts' live rules can come from two policies while a third is deployed. Then the older live one keeps only its hash.

The rules aren't in that budget. A record holds the rules up to four times: live and being deployed, in each part. They can be larger than the policy, since each agent's rules list the operations of its sets.
So the AccessPolicy's loop estimates the size of an Org's record at a gateway before it accepts a version. More than 960 KiB is `TooLarge` too. So a policy of less than 400 KiB can be refused, if its sets are long and many agents have them.
**It's an estimate, at that time.** What an Org's team writes can grow later, such as a Tool's address. So the gateways' loop measures the record before each deploy, and 992 KiB is the most. If an Org's new rules don't fit:
- The Org gets only its live rules, less what the new ones take away. If those don't fit either, it gets no rights at that gateway.
- The AccessPolicy is `Published` `False`, with `TooLarge`.
- The other Orgs' changes go live.

The name of `live-…` has the Org first, with `--` after it. An Org's name can't contain `--`, so two pairs of Org and provider never share a record.
An Org's name can't be empty either, so no Org's record is called `live--<provider>`.

**How they're kept:**
- Each record has the label `loopstrata.org/gateway`, with the provider's name. An Org's record also has [the owner mark](#the-owner-mark). The controller doesn't use or change a record with another mark, or none.
- The records are written before each deploy: the Orgs' records first, and then the gateway's. So after a restart, the controller knows that a deploy is under way. A deploy that replaces another one first writes `replaced` in the gateway's record.
- **A deploy writes only the records of the Orgs that it changes.** The gateway's record names each other Org in `kept`, with the hash in that Org's record. An Org's rules are in a configuration only if they have its hash, or if `kept` names the Org with theirs. So a new controller never takes rules for live that nothing names.
- `kept` names 2,000 Orgs at most, so that the gateway's record fits in a ConfigMap. The records of any others are written at each deploy.
- Each write gives the version that was read. A write that another one overtook fails, and the loop runs again.
- The record of an Org that left the gateway is deleted only when a configuration without it is live.

**Their format.** The key `record` holds JSON, with `format: 1`. A record with another format or another owner is not used. The format can still change: the types are [provisional](../src/controller/drivers/gateway.go).

```yaml
# live-<org>--<provider>
format: 1
orgUid: <the Org's uid>
provider: <the provider's name>
policies:                       # each record of policy-<org> that a part names, by its hash. Two at most
  <hash>: <the record of policy-<org>>
newest: <the hash of the policy that went live last>
parts:
  tools:                        # or models
    live:                       # also deploying, with the same fields
      hash: <the hash of the configuration that first gave these rules>
      policy: <the hash of the policy that these rules come from>   # an older live one can be missing in policies
      full: true                # false or left out: only what the new rules take away
      rules:
        org: { name: acme, uid: <uid> }
        token: { issuer: <iss>, keys: <JWKS address>, audience: <aud>, agent: azp, roles: realm_access.roles }
        needs: [rate-limits]
        tokensPerDay: 50000000   # only in models: the Org's limit. Left out if none
        agents: [{ name: helper, uid: <uid>, client: <identity client>, models: [], operations: [orders.get_order],
          limits: { userRequestsPerMinute: 20, userTokensPerDay: 1000000, tokensPerDay: 10000000 } }]   # limits: only in models, and only those that are set
        roles: { orders.get_order: [customer] }
        tools: [{ name: orders, uid: <uid>, backend: openapi, url: <address>, actsAs: user, credential: true, operations: { get_order: get_order },
          description: <the Tool's>, descriptions: { get_order: <the operation's, if it has one> },
          api: { hash: <the document's hash>, server: <address>, calls: { get_order: { method: GET, path: "/orders/{id}" } } } }]   # never the document's text
      left: [{ what: Tool acme/orders, reason: NotSupported }]   # which of these rules the driver left out
      down: [{ what: Tool acme/stock, reason: NotLive }]   # only in live: which of these Tools and Models don't go live, so nobody can use them. A Model is `Model <org>/<model>`
    refused: { inputs: <hash of the Org's rules in full>, policy: <the hash of their policy record>, reason: TooLarge, message: <text with the driver's reason> }   # reason: only if the loop refused them itself
    suspect: true
    replaced: true              # a copy can still have rights of the Org's that were taken away
---
# live--<provider>
format: 1
provider: <the provider's name>
parts:
  tools:
    target: { driver: agentgateway, url: <url>, credential: <the Secret's name>, config: <with the driver's defaults> }   # where the last deploy went
    live: { hash: <hash>, kept: { <an Org's uid>: <the hash in its record> }, guess: true, models: { <model>: <uid and hash> } }   # kept: the Orgs whose rules it has as they were. guess: the driver couldn't tell. models: only in the part models
    deploying: { hash: <hash>, kept: { <an Org's uid>: <the hash in its record> }, since: <time>, trying: <org>, sent: true, models: { <model>: <uid and hash> } }
    replaced: true              # a copy can have a deploy that was given up, so the hash in live isn't what each copy has
    deployed: [<hash>, <hash>]   # the last 10 configurations that were deployed, the newest first. A copy with one of them is only behind
    attempts: 2
    next: <time of the next try>
    failed: { input: <hash>, reason: <reason>, message: <text> }
```

An empty field is left out. A Credential gives only its Secret's name and hosts, never a value. A test fixes these names.

They hold no secret. Whoever can write in the controller's namespace can change them, as they could its Secrets: nobody else may.

| If this is lost | Then |
|---|---|
| An Agent's status | **The agent doesn't answer until its Evals pass again,** since nothing says which revision may serve. The controller finds the revisions in Substrate's templates: the names have the number, the environment has the hash. It takes a running sandbox of the wanted revision as the candidate, so there's no cold start. To prevent this, include status when you [back up](#backup-and-restore) |
| `policy-<org>` | `agent-proxy` refuses that Org's requests until it's back. The AccessPolicy's loop [makes it again](#a-lost-record) from `live-<org>--<provider>`, and then judges the present AccessPolicy. Other Orgs' deploys go on |
| `signin-<org>` | `agent-proxy` refuses that Org's requests until it's back. The controller makes it again from the Platform and the identity driver |
| `live-<org>--<provider>` | Agents aren't `GatewaysReady` until the next deploy confirms. Those serving go on |
| `live--<provider>` | The controller deploys what's accepted again, after [the batch window](#gateways). Those serving go on |
| `policy-<org>` and `live-…` | The present AccessPolicy is judged as if new. If it can't be enforced, that Org has no rights until one can. Other Orgs' deploys go on |

## Status

- **The order is `CONDITIONS` in [model.py](../src/schema/model.py).** The first that isn't `True` stops the rest, which are `Unknown` with the reason `Waiting`.
- **`False`** means someone must act, or something is down. **`Unknown`** means it's under way.
- **`message`** is for people: what's missing, and whose turn it is. It never holds a secret or a provider's raw error. It's cut at 32,768 bytes, so that the status always fits.
- **What nobody judged isn't `True`.** It's `Unknown` with the reason `NotChecked`. That holds for `Ready` too, since some findings are about `Ready` only.
- **An Agent that isn't `Ready` may well be serving.** A new revision that fails leaves the old one answering. `status.revisions.current` says what serves.
- **`lastTransitionTime`** changes only when a condition's `status` does.
- **An unchanged status isn't written.** Otherwise each write would wake the loops again.

## Each kind

What makes each condition true. What deletion undoes is in [DATA-MODEL.md](DATA-MODEL.md#changes-and-deletion): every kind has a finalizer, and a deletion that fails is tried
again. [Deleting and cleaning up](#deleting-and-cleaning-up) has the steps, and says which kinds have it so far.

### The owner mark

A name can be used again, and an Org or an Agent with the same name can be another one. Kubernetes gives each resource a uid that is never used again. So the controller writes the owner's uid on each object that
it makes. This is the **owner mark**.

| Object | Owner | Where the mark is |
|---|---|---|
| An Org's namespace | Org | The label `loopstrata.org/owner` |
| A Secret that the controller makes | Org or Agent | The label `loopstrata.org/owner` |
| [The copy of a Tool's OpenAPI document](#keeping-the-copy) | Tool | The label `loopstrata.org/owner`, and in its name |
| An atespace | Org | In its name |
| The Org's place at the identity provider and the trace store, and its datasets | Org | The driver decides |
| An agent's identity client | Org and Agent | The driver decides |

The controller reads the mark before it uses, changes or deletes an object:

| The mark is | The controller |
|---|---|
| The owner's | Continues |
| Missing, or another Org's | Changes nothing and deletes nothing. The condition is `False` with the reason `NotOurs`, and the message gives the uid that it expects |
| This Org's, on the client of an earlier Agent with the same name | Deletes that client, and makes one with a new id and a new credential. It never enables the old one. Before this, it reads the Agent from the API server: an old copy would delete the newer Agent's client |

- **To use a place that exists already,** a person writes the Org's uid there as the mark. An example is an identity organization that has users. The controller never does this by itself. It can also need rights over that place: the driver's skill says which, such as [Keycloak's](../.claude/skills/driver-keycloak/SKILL.md#watch-out-for).
- **If a product can't keep a mark,** the driver puts the first 8 characters of the uid in the object's name. If it can't do that either, the product can't be used for that part.
- **After a restore from a backup, each resource has a new uid.** A person must then confirm each Org's place again. This takes time, but it keeps one customer's users from another customer.

### Platform

| Condition | True when |
|---|---|
| `DriversFound` | Every provider's driver is in this image, and serves the part `use` gives it |
| `ConfigValid` | Every `config` passes its driver's schema, and every Secret has the keys its driver asks for and [names the hosts](#where-a-secret-may-be-sent) it's used for |
| `Reachable` | Every provider answers and accepts the credential. For a model service the gateway signs in to, only [its address](#model) is checked |
| `GatewaysDeployed` | Each gateway reports the hash of the configuration last wanted |

**[The gateways' loop](#gateways) judges `GatewaysDeployed`,** and writes only that condition. The Platform's loop keeps what it said for the same generation. The gateways' loop writes only once the Platform's loop has seen that generation. Each loop can overwrite the other's write, and then runs again: that's normal.

| `GatewaysDeployed` | When |
|---|---|
| `True` | Each gateway's live hash is that of what's accepted now. A deploy taken as live [after the wait for `unknown`](#gateways) is `True` too, and the message says it's a guess. If a Tool or a Model [doesn't go live](#a-tool-that-doesnt-go-live), the message says how many |
| `Unknown`, `Deploying` | A deploy is under way, or a change waits for the batch window. Or the provider got other settings, and the rights are taken away at the first place |
| `Unknown`, `NotChecked` | The Platform's loop hasn't asked the gateway's provider yet |
| `Unknown`, `NoAnswer` | Nothing is being deployed, but not each copy says that it has the live configuration. A copy that starts can do that, or one that still has an earlier one |
| `False`, `NotLive` | A deploy isn't live 15 minutes after it was started |
| `False`, `WrongPart` | The provider's driver in this program can't deploy a gateway. Or this program has no driver of the last deploy, so it can't take the rights away there |
| `False`, `NoAnswer` | The provider isn't ready in `status.providers`. Or for 15 minutes, not each copy has said that it has the live configuration |
| `False`, the driver's reason | A deploy failed, and no Org's change was the cause. It's tried again later and later. While the driver says "try again", the same deploy is sent again sooner |

With several gateways, `False` comes before `Unknown`, and `Unknown` before `True`. Each message starts with the provider and the part. The loop's own words never name an Org. A driver's words can: only a Platform admin reads them.

**One bad provider stops only those that use it.** An Org's loops look at the providers it uses, never at the Platform's `Ready`.

- **The controller asks all providers at the same time,** and waits 10 seconds at most for each. `status.providers` has the answer of each one.
- **An Org's loop doesn't call a provider that isn't ready in `status.providers`.** It waits until that changes. Otherwise, the Orgs at a provider that hangs would hold up all others: the loop handles four Orgs at a time.
  This can still happen for a short time: until the Platform's loop notices, and while a provider passes its check but hangs on other calls. Each step of an Org ends after 15 seconds.
- **While `DriversFound` or `ConfigValid` is `False`, the controller looks once a minute only,** also if a provider gives no answer.
- **The Secret of a model service must also name the host of the Platform's model gateway.** If not, `ConfigValid` is `False`. An Org's own model gateway counts for [the Model](#model) instead.
- **An `audit` provider needs its driver in the controller too, for now.** The audit service isn't built, so nothing else could check that provider.

### Org

| Condition | True when |
|---|---|
| `NamespaceReady` | The namespace exists, is labelled `loopstrata.org/org: <org>`, has the Org's [mark](#the-owner-mark) and has the controller's RoleBinding |
| `IdentityReady` | The identity provider has its organization, with its mark, and its roles. The record [`signin-<org>`](#how-a-users-token-is-checked) is written |
| `SandboxesReady` | It has an atespace, and that may read the namespace's labelled Secrets |
| `TracesReady` | The trace store has [the Org's project](#the-key-for-traces), agents can only send traces with its key, and that key is in the Secret `traces`. True at once without a trace store |
| `AuditReady` | The [audit service](ARCHITECTURE.md#the-audit-record) has the Org's settings, and has written and read back a test record. Without an `audit`, it's `True` once those before it are. While it isn't `True`, `agent-proxy` refuses the requests of an Org with an `audit` |

- **The security owner approves each change to an Org's `use`, `traces`, `defaultEgress` and `audit`,** as for the Platform. `use` and `traces` decide where the Org's data goes.
  `defaultEgress` gives profiles to all its agents without a grant in the AccessPolicy. A new Org needs this approval too.
- **A namespace that's already there without the label and the Org's mark is refused,** so nobody takes over another's by naming an Org after it.
- **Names that begin with `loopstrata-` or `kube-` are reserved,** and so is `default`. Otherwise an Org could take one of the platform's own namespaces before it's made.
- **The Org's `roles` decide which roles the identity provider has.** The controller makes the missing ones. It removes a role that somebody added there by hand: to keep it, add it to the Org, in git. A role with a new name is a new role: its users must get it again.
- **No person of an Org may have the right to change the mark at the identity provider.** [Keycloak's skill](../.claude/skills/driver-keycloak/SKILL.md) says which rights those are there, and who can take them over.
- **The RoleBinding's name is `loopstrata`.** If one with that name gives other rights, or gives them to others, the controller leaves it as it is. `NamespaceReady` is then `False` with the reason `NotOurs`.
- **`status.scopes` keeps a name while a provider is down,** since the Org's sandboxes must be found to stop them. So a name there doesn't show that all is well: its condition does.
  The controller removes a name only if the place isn't the Org's any more. A trace store's name also goes with its key.
- **The atespace is `<org>-<first 8 characters of the Org's uid>`,** and `status.scopes.sandboxes` has it. Substrate warns
  [never to use an atespace's name again](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/guides/authorization.md#known-limitations): a call allowed for the old one
  could reach the new one. An Org that's deleted and made again gets another.
- **Reading Secrets.** Substrate's credential provider has a list of which atespace may read which namespace. The controller adds the Org's, for Secrets labelled
  `loopstrata.org/credential: "true"` only. The provider reads a changed list again within about a minute, but doesn't tell the controller. So the controller restarts it, and then knows which list is in force. Orgs added within a minute share a
  restart. If more come one after the other, it waits a little longer. **Meanwhile token requests can fail, with an error that can be retried, for agents of every Org.** Until the restart, the new Org's `SandboxesReady` is `False` with the reason `NoAnswer`. An Org that was ready stays so,
  except while the provider restarts. That took 3 to 6 seconds on a cluster.
- **If somebody else changes the list,** the provider may have read it in between. The controller sees the change when an Org's loop next runs, within about 10 minutes. It then restarts the provider once more. An Org whose loop runs before that has ended isn't `SandboxesReady`. The others keep their last status.
  The controller can't see a change that was also taken back before it looked.
- **Only the Org's own atespace may be on that list for its namespace.** An entry of an earlier Org with that name would let the old sandboxes read the new Org's Secrets.
  The new Org then gets `NotOurs`, until a person removes the entry.

#### How a user's token is checked

The identity driver says how to check a token, as data. The controller writes it to the ConfigMap `signin-<org>`, for [`agent-proxy`](AGENT-PROXY.md#what-the-controller-gives-it). Whoever fits the record can sign in, so the controller is strict with it:

| What happens | The record |
|---|---|
| The identity provider gives no answer | Stays. The Org's users go on |
| The Org or the Platform names another provider, or the provider gets another address | Goes at once, before all other steps. The new one comes when the new provider has the Org's place |
| The place at the provider isn't the Org's: `NotOurs` | Goes. If the API server doesn't remove it, `IdentityReady` is `NoAnswer`, and the controller tries again soon |
| It's lost, or somebody changed it | Is made again when the Org's loop next runs, within about 10 minutes |
| A ConfigMap of that name has another mark, or none | Stays as it is. `IdentityReady` is `NotOurs` |

The last row also holds for an Org that's made again under its name, if somebody removed the earlier one's finalizer. A person then removes the earlier Org's record.

#### The key for traces

```mermaid
flowchart LR
    person(["Platform admin"]) -- "makes the project<br/>and its key,<br/>or runs a script" --> store["trace store"]
    person -- "puts the key in place,<br/>or the script does" --> provider["the Secret that the Org's<br/>traces.credential names"]
    provider --> ctl["controller"]
    ctl -- "whose project? can the key read?<br/>if it can: is all else refused?" --> address["the address<br/>that agents use"]
    address -- "only new traces, and<br/>whose project it is" --> store
    ctl -- "only if all is right" --> traces["Secret traces,<br/>in the Org's namespace"]
```

- **The store is in the Org's `traces`,** and never on the Platform. Its Secret is in the controller's namespace. What's wrong with either is in the Org's `TracesReady`.
- **The driver says whose project it is, and whether the key can read.** It tries to read, as [issue 37](https://github.com/sachiachar/loopstrata/issues/37) agreed. If it can't tell, the key counts as one that can.
- **A key that can read needs an address that lets only two calls through:** new traces, and whose project the key opens. The driver must prove that ([decision 0023](decisions/0023-one-address-for-a-trace-store.md)). Without the proof, the key goes to no Org: `TracesReady` is `False` with the reason `KeyCanRead`.
- **`langfuse` asks everything at the store's `url`,** where agents send their traces too. There it asks whose project it is, and tries to read. If the key can read, or the driver can't tell, it sends an empty trace, which must be accepted. It then tries [other calls](../src/controller/drivers/traces/langfuse/langfuse.go), such as reads, writes in an older way, paths with dots, and another name in the `Host` header. Each must get 403, 404, 405 or 421. Any other answer counts as open, and so does a refusal that Langfuse's MCP address gave itself. No answer is `NoAnswer`, unless another call is open. If only the reads give no answer and the rest of Langfuse is open, that's `NoAnswer` too: its database can be down.
- **An agent can read the details of its own Org's project,** if somebody tricks it: the id, the name, `metadata`, and for how long traces are kept. Also the id and the name of the organization in Langfuse. So put nothing secret there.
- **The proof is a sample.** It can't try each path. So let only the two calls through, and don't list what to refuse.
- **Somebody can open that address later.** So the controller tries again each minute, and not each 10 minutes. If a call gets through, it removes the Secret. Until then, agents could read for about a minute.
- **[A script](../src/controller/drivers/traces/langfuse/new-key.sh) makes such a key for Langfuse,** and puts it in both Secrets. Nobody sees or copies it. [How to use it](../.claude/skills/driver-langfuse/SKILL.md#set-it-up-for-an-org).
- **The Secret has a key for each header,** with the header's whole value. The key's name is `<header>.<hash of the store's host>`. It has the Org's mark, and the label that lets the Org's sandboxes use it. The annotation `loopstrata.org/hosts` has the store's host. `loopstrata.org/source` has the driver, the store's Secret and its host. `loopstrata.org/address` says where the agents send traces.
- **A key that's taken away goes first.** An Org's loop removes the Secret before its other steps, if the Org uses no store, or another one than `source` says. So this waits for no other provider.
- **The Secret stays only while its store gives no answer.** With any other fault, such as a credential that's gone, `KeyCanRead` or `NotOurs`, the controller removes it.
- **If another Org names the same store,** both are `SharedProvider`. [What counts as the same](API.md#traces). The first keeps its key, since its project was found to be its own. The other gets none.
- **A Secret `traces` that an Org's team made stays as it is.** `TracesReady` is then `False` with the reason `NotOurs`, if the Org uses a trace store.
- **To replace the key,** make a Secret with a new name, and change `credential` in the Org's `traces`. The controller writes the new key in the Secret `traces` at its next run.
- **A store that's down shows late.** The controller asks a store only when it looks at the Org: every 10 minutes if all is well. It then tries again after 1 second, and later each time, up to 5 minutes. Agents keep running, and the key stays.
- **The controller can't delete the project,** with the driver `langfuse`. Once the Org is gone, a person deletes its project.

**A new store's key never goes to the earlier store.** A running sandbox can still have the rule for the earlier store's host for a moment. The rule names a key in the Secret, and that name has the host's hash. The Secret has no such key any more, so nothing is added.

### EgressProfile

`Valid` when it passes [the checks on a profile](ARCHITECTURE.md#from-egress-profile-to-egress-policy). Those that depend on the agent, such as its Secret, are reported by the Agent.

**The schema refuses an IP address, and a name inside the cluster or its network,** unless the profile is `internal`. So the controller doesn't check the hosts again.
CI doesn't find them yet.

`usedBy` counts the Agents that name the profile. It also counts those that name none, if the profile is in their Org's `defaultEgress`.

**An `internal` profile reaches only the agent's own Org.** `internal: true` allows names in the cluster, and the security owner marks it. A profile is
cluster-wide, though, so one host could be another Org's Service, or the platform's. So the controller checks each internal host with
[`address_error`](../src/schema/references.py), for the Org of each agent that uses the profile. A host that isn't a Service in that Org's namespace is
refused. The Agent is then not `Granted`, with the reason `HostNotAllowed`.

### Model

`Available` when its provider is in the Platform, serves models, answers, and can be signed in to by the model gateway of each Org granted it.

- **For now, the model gateway of every Org counts,** with a grant or without. The Model's loop doesn't read the policy in force yet.
- **The provider's Secret must name the host of each of these gateways.** The message says how many aren't named, and not whose: everyone can see a Model.
- **The Platform's loop asks the provider, and the Model's loop reads the answer** in the Platform's `status.providers`. So many Models don't ask one provider many times, and a slow provider holds up no other Model.
  If that status is about an older version of the Platform, `Available` is `Unknown`.
- **"Answers" means that the address answers, and nothing more.** The controller has no key there, so it can't know that the key works, that the path in the `url` is right, or that the model exists.

The driver sends one GET to the address, without a credential. This is what it makes of the answer:

| The service | `Available` |
|---|---|
| Answers with a status below 500 | `True`. Without a key, 401, 403 and 404 are normal. 429 is a limit on the controller, and not on the gateway |
| Answers with a redirect | `True`. The controller doesn't follow it |
| Answers with 500 or more | `False`, `NoAnswer` |
| Gives no answer, or has a certificate that the controller doesn't trust | `False`, `NoAnswer`. The Platform's `status.providers` says which, in the driver's own words |

### Tool

| Condition | True when |
|---|---|
| `OperationsFound` | The OpenAPI document or the MCP server's list was read, and has every operation in `operations` |
| `Published` | The live configuration of the Org's tool gateway carries it as it is now |

**An Org's team wrote the address,** so [the reader](#reading-what-an-org-points-to) opens it, and not the controller. The reader sends no credential and follows no reference to another document. An error says
only that the document could not be read: a status code would show what answers there. If a document can't be read later, [the Tool stays live](#a-document-that-cant-be-read-any-more). If its address or a server in it is refused
later, or the document itself, the Tool is removed from the next deploy.

**A Tool with an `mcp` backend** goes the same way. The reader asks the server [which tools it offers](#the-tools-of-an-mcp-server), and there's no copy to keep. "The document" below is then the server's list. The rows about a copy don't apply.

**What the loop gives now:**

| Case | `OperationsFound` | `status.found` |
|---|---|---|
| The document has every operation in `operations`, by `backendName` where it has one | `True` | The Tool's names for them |
| It lacks one or more | `False`, `NotFound`, with their names | Those that it has |
| The document can't be read, or the reader gives no answer. Or its copy is missing, or fails [the controller's own check](#keeping-the-copy) | `False`, `NoAnswer`. The loop tries again | As before, if the Tool's spec is the same as when they were found. Empty if the spec changed, such as its address: nobody read the new one |
| A ConfigMap with the copy's name has another [owner mark](#the-owner-mark), or none | `False`, `NotOurs` | Empty |
| The address, or a server in the document, is refused | `False`, `HostNotAllowed` | Empty |
| No gateway can serve the document safely, such as with a header that a model could set ([the rules](#the-trimmed-copy)). Or an MCP server offers two tools with one name that the Tool has | `False`, `UnsafeDocument`. The message names the rule, and the operation if one breaks it | Empty |
| The trimmed copy of the document has more than 960 KiB | `False`, `TooLarge` | Empty |
| A `codeSandbox` or `memory` backend | `False`, `NotInThisVersion` | Empty |
| A `knowledge` backend | `Unknown`, `NotChecked`: the loop for Knowledge isn't built | As before |

**`Published` has a loop of its own,** since what it reads changes more often than the document. It reads the policy in force and the `live-…` records. It writes only this condition, and only for an `openapi` or `mcp` backend. The other loop asks the reader every 10 minutes, sooner after a fault, and when the spec of the Tool, an Org or the Platform changes. A status, such as `GatewaysDeployed`, is no reason to ask.

| `Published` | When |
|---|---|
| `True` | The live configuration has the Tool as it is now: its uid, its address and the operations found. The driver left nothing of it out |
| `False`, `NotApproved` | No policy is in force, or it doesn't have this Tool. Or the Tool has another kind of backend, host, server or `actsAs` than the one approved. Or an operation has another effect, name at the backend, method or path, or wasn't there: the message names it |
| `False`, `NewOwner` | The policy in force has an earlier Tool of this name |
| `Unknown`, `Deploying` | It's approved, and the live configuration doesn't have it yet |
| `False`, `DeployFailed` | The gateway refused the Org's change, with the policy in force |
| `False`, the driver's reason | The driver [left the Tool out](#what-the-gateways-loop-does-now) |
| `False`, another reason | The gateway can't take it, for the same reasons as for [an AccessPolicy](#accesspolicy) |

**With agentgateway,** a Tool can be `Published` only if the provider's `config` has `openapi` ([how to set it up](../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools)). Without it, the reason is `NotSupported`. The tests of this loop use a stand-in for the gateway. On 26 Dec 2026, it also ran [with a real one](../tests/two-customers/README.md#results).

The reader accepts OpenAPI 3 only. A document of Swagger 2.0 can't be read.

**The security owner approves a Tool's backend host.** A Tool's owner writes its `url`, and the gateway sends users' calls there. So the accepted policy
records each Tool's [uid](#the-owner-mark) and backend host, in `policy-<org>`. A Tool with another host isn't `Published`, with the reason
`NotApproved`. One with another uid has `NewOwner`. In both cases, the gateways' loop takes the Tool out in its next deploy. The security owner approves the Tool as it is now by changing the AccessPolicy,
and the next accepted version records it.
A backend that gets an address, or loses one, is held to the record too.

**The security owner approves the kind of backend too.** With a change on the same host, such as from `openapi` to `mcp`, nobody gets the Tool's operations until the AccessPolicy changes.

**Of an MCP server, the security owner approves the whole address,** and not only the host. One host can have several MCP servers, each at a path of its own. So the accepted policy records the address as the Tool has it. With another scheme, port, path or query, nobody gets any operation of the Tool. The messages show only the scheme, the host and the port, because the rest can hold a token.
- **A record from before this check grants no `mcp` Tool.** Change the AccessPolicy once after the upgrade.
- **A tool that the server adds later reaches nobody.** The Tool must name it, and the AccessPolicy must change.
- **If the Tool names a tool that the server doesn't offer yet,** nobody gets any operation of that Tool. When the server offers it, all count without a new approval: the policy approved the name and the address.
- **What a tool does behind its name isn't checked.** A server can change it, and nothing here sees that. So approve only a server whose owner you trust.

**Which words an agent reads.** An agent's model chooses a tool by its description. A backend's words are text that somebody else wrote, and could try to steer the agent. So agentgateway's driver puts the Tool's own words in their place:

| The agent's client gets | From |
|---|---|
| The servers' instructions, for the whole conversation | Always the `description` of each Tool that the agent was granted, after the Tool's name |
| An operation's description | The operation's `description` in the Tool. If it has none, the backend's |
| Titles, the text in a schema, and results | The backend. Nothing here changes them |

- **Give each operation a `description`** if somebody else can change the MCP server. Even then, a result can try to steer an agent: what an agent can do must stay limited by its grants and the user's role.
- **A change of these words needs no approval.** They give nobody a right.
- **An agent's client must speak a form of MCP that the server has.** agentgateway 1.8.1 doesn't translate between the form of 2026-07-28 and the earlier ones. A client that can do both reaches either, but not both kinds at once: an Org's Tools have one address. If one of an agent's servers has only an earlier form, the client falls back to that form for all of them. It then doesn't get the Tools of a server that has only the form of 2026-07-28. So give an Org MCP servers with a form in common.

**The security owner approves what each operation does too.** A Tool's owner writes `effect`, and [a set never grants what's `irreversible`](API.md#sets). So the owner could widen a grant with a change from `irreversible` to `read`.
The owner writes `backendName` too. So a `read` operation could be made to call a refund at the backend.
To prevent both, the accepted policy records each operation's effect and its name at the backend. If one of these changes, nobody gets that operation until the AccessPolicy changes. The same holds for an operation that's added later. The gateway keeps the Tool's other operations.

**The security owner approves the server, the method and the path of each call.** The OpenAPI document says where a call goes. An Org's team can change it at any time, so an approved `read` could become a `DELETE`.
The accepted policy therefore records them, as [the kept copy](#keeping-the-copy) has them:

| Recorded | Compared | If it changes |
|---|---|---|
| The document's one server, or the MCP server | The whole address: scheme, host, port and path | Nobody gets any operation of the Tool |
| Each operation's method and path | The method, and the path as the document has it, such as `/orders/{id}` | Nobody gets that operation |

This lasts until the AccessPolicy changes, or the document is again as it was. The Tool isn't `Published` meanwhile, with `NotApproved`. Only an `openapi` backend has a method and a path. For an `openapi` backend:
- **Without a copy, nobody gets an operation.** The same holds for a copy that isn't as the controller writes it. Nobody then knows what a call does.
- **Only the present copy counts.** A copy that's kept because a gateway may still use it doesn't ([Keeping the copy](#keeping-the-copy)).
- **A record from before this check grants no operation of an `openapi` Tool.** Change the AccessPolicy once after the upgrade.
- **A message shows the method and the path.** The path is in quotes, and has 100 characters at most, since an Org's team wrote it. Of the server, it shows the scheme, the host and the port only, because its path can hold a token.
- **No status shows the method and the path of an operation that's approved.** So the security owner must read the document before the policy changes.

**The security owner approves `actsAs` too.** It decides whose data a call reaches: the user's, or what one key reaches for all users. So the accepted policy records each Tool's `actsAs`.
If the owner changes it, nobody gets any of the Tool's operations until the AccessPolicy changes. The Tool isn't `Published`, with `NotApproved`, and the message names both values. If the host changed too, the message names that as well. The gateways' loop takes the Tool out in its next deploy.
A record without a Tool's `actsAs` grants none of its operations.

**A Tool's owner can change the rest without approval:** the address of an OpenAPI document on the same host, and the backend's `credential`. So the owner can change the Secret, and with it the key that the gateway sends. No status names that change. A test shows that a new `credential` needs no approval.
The document's other parts can change too, such as an operation's parameters, its body or its description. What an operation does at the backend can also change, and nothing here sees that.

A Tool that a Knowledge publishes is the controller's own, and needs no approval.

#### A document that can't be read any more

**This holds for the list of an MCP server too:** the Tool stays live, and there's no copy that could go.

**The Tool stays live, for as long as its last checked copy is there.** The gateway serves from [that copy](#keeping-the-copy), and the policy approved the calls in it. So a fault of the reader, or of the server with the document, stops no call. There's no time limit.

| Then | What happens |
|---|---|
| The Tool's status | `OperationsFound` is `False`, `NoAnswer`, so the fault shows. `Published` is `Unknown`, `Waiting`, as after each condition that isn't `True`. It doesn't say that the Tool stopped |
| The AccessPolicy's status | `Published` stays as it is |
| The policy changes | It's deployed. It can approve only what the kept copy has |
| The document can be read again | If it's the same, nothing is deployed |

These still take the Tool, or an operation of it, away at once:
- a policy that takes the right away, or a Tool that's deleted;
- another spec of the Tool, because nobody read the document for it;
- a refused address, server or document;
- a document that was read, and lacks one of the operations. If it can't be read after that, the Tool stays away;
- a copy that's gone.

**What this means for people:**
- **A team can't take a Tool away by turning off the server with its document.** It deletes the Tool, or the security owner changes the policy.
- **A change of the document isn't seen while it can't be read.** The gateway goes on with the old copy.

**Tested** on a real API server, with stand-ins for the reader and the gateway: each row, and each point of the first list. Not tried with real products.

### Knowledge

| Condition | True when |
|---|---|
| `DatasetReady` | The dataset exists, with these settings and this embedding model |
| `Ingested` | The documents are those of the sources' newest revision |
| `ToolPublished` | The Tool `knowledge-<name>` is `Published` |

- [The reader](#reading-what-an-org-points-to) reads the sources every `refresh`, into a temporary folder with a size limit.
- A source that can't be read changes nothing: documents are removed only after a complete listing.
- The controller owns the Tool. It overwrites a change to it, and refuses to take over one it didn't make.
- **A search reaches one dataset only.** RAGFlow's key reaches every dataset of the platform, and its own search takes the datasets from the call. So the
  Tool's route goes to a small search service of ours, which holds the key. It takes the dataset from its own address, never from the call. **Version 1
  needs it:** without it, no Knowledge is `ToolPublished`, and the reason is `NoSearch`.
- **New documents reach users without a gate.** What's ingested is in the model's context at the next search, and anyone who can write to the source
  can put text there. So after each ingestion that changes documents, the blocking Evals of each Agent granted the search run again. They run against
  the revision that serves, and only report. Where a gate must hold, set `ref` to a tag or a commit, and change it in a reviewed commit.

### AccessPolicy

| Condition | True when |
|---|---|
| `Enforceable` | The gateways' drivers can do all it asks. It's then kept in `policy-<org>`, and is the one in force from there on |
| `Published` | Each gateway of the Org reports a configuration with this version in it |

What it names but isn't found goes in `status.unknown`, and the rest is published.

**A grant is for one owner, not one name.** When a version becomes `Enforceable`, `policy-<org>` records the [uid](#the-owner-mark) of each Agent and
Tool it names, and each Tool's kind of backend, host, server and [`actsAs`](#tool). It also records the [effect, the backend's name, the method and the path](#tool) of each operation of those Tools. Then:
- **An Agent or a Tool with that name and another uid gets nothing.** It's not `Granted`, or not `Published`, with the reason `NewOwner`.
- **A name in `status.unknown` gets nothing** when an object of that name appears later. But `status.unknown` comes from the controller's copy in memory.
  For a moment, it can name an Agent or a Tool that the record has. The record, and the message of `Enforceable`, say what's granted.
- **Nobody gets an operation whose effect, backend's name, method or path isn't the recorded one,** through a set or listed under an agent. The same holds for one that isn't in the record.
- **Nobody gets any operation of a Tool whose kind of backend, host, server or `actsAs` isn't the recorded one.**
- **In all these cases, the security owner grants it by changing the AccessPolicy.** The next accepted version records what's there then. So write the Agent
  first, and its grant after.

Without this, any team in the Org could take another's rights, by using its name after it's deleted, or before it's made.

**What the loop does now.** It was tested on an API server, with a stand-in for the gateway.

```mermaid
flowchart TD
    A[AccessPolicy changes] --> B{can the gateways enforce all of it,<br/>and does it fit?}
    B -- no --> C[Enforceable False.<br/>policy-org stays as it is]
    B -- yes --> D{is its spec the one in policy-org?}
    D -- yes --> F[nothing is written there]
    D -- no --> G{are its Tools' documents read,<br/>or did it wait a minute?}
    G -- no --> H[Enforceable Unknown, Waiting.<br/>policy-org stays as it is]
    H -- 2 s --> B
    G -- yes --> E[write policy-org: the spec, the uids,<br/>the Tools' backends, hosts, servers,<br/>actsAs and operations]
    E --> P{do its gateways have it live?}
    F --> P
    P -- yes --> T[Published True]
    P -- no --> U[Published Unknown or False]
```

- **Only a new `spec` makes a new version.** The loop never changes `policy-<org>` because an Agent or a Tool changed. To approve the same names again, the security owner changes something in the spec, such as the order of a list. A proper way will get an issue of its own.
- **With `kubectl`, apply the Agents and Tools first, and then the policy.** The loop doesn't wait for names that are missing. They get nothing until the policy changes. It waits only for [a document](#waiting-for-a-document). [With Argo CD](#with-argo-cd), put the policy in a later sync wave than its Agents and Tools.
- **The uids come from the API server,** and not from the controller's copy in memory. So a uid is never that of an object that's gone. And a name that only that copy lacks, since it's a moment old, is still recorded. A test holds back the copy's news of Agents and Tools, and shows this.
- **A record without a Tool's `operations` grants none of them.** A Memory's and a Knowledge's operations need no record: they're fixed.
- **An Agent is recorded even without an identity client.** It gets rights at a gateway only when it has one.
- **A Tool without an address is recorded with an empty host.** An example is a Tool that a Knowledge publishes.
- **A record with another Org's uid or mark, or with none, stays as it is.** `Enforceable` is then `False`, with `NotOurs`.
- **Deleting an AccessPolicy takes every right away.** It stays until [no gateway has one any more](#deleting-and-cleaning-up).

#### Waiting for a document

A new version can name a Tool whose document the controller hasn't read yet, such as when both are applied together. Without the document, nobody knows what the Tool's operations call. So the version waits:

- **It waits a minute at most.** `Enforceable` is `Unknown` meanwhile, with the reason `Waiting`, and the message names the Tools. The version before stays in force, also its rights that the new one takes away.
- **When the documents are read, it's accepted** with what they say. The loop looks every 2 seconds.
- **After the minute, it's accepted without them.** Nobody gets the operations of those Tools until the policy changes. Everything else in it counts.
- **Another change of the policy or of a Tool begins no new minute.** The time counts from when the status began to say `Waiting`. So a Tool's owner can't hold back a change for longer.
- **It doesn't wait for a document that was refused,** or one that has none of the operations.
- **It doesn't wait for an MCP server.** The record needs nothing that the server says.

A document whose address changed counts as not read, until the Tool's loop has read the new one.

**Tested** on a real API server, with stand-ins for the reader and the gateway: each change of a server, a method and a path, two copies, no copy, and the wait. Not tested with a real reader.

#### What the messages say

`Enforceable` is `False` with the reason of [the shared checks](#one-set-of-rules-in-two-languages), or with `TooLarge`, `NotAnOrg` or `NotOurs`. The message says whether a version stays in force, and gives its hash.

**The message also names what the version in force names and doesn't grant:**
- each Agent, Tool and operation that wasn't there when the version was accepted. It stays in the message after it appears, when `status.unknown` doesn't have it any more;
- each Agent and Tool that was made again, and each Tool with another kind of backend, host, server or `actsAs`, with both values of the kind, the server and `actsAs`;
- each operation whose effect, name at the backend, method or path changed, with both values;
- each operation that no kept copy has, or that had none when the version was accepted.

A message has 32 KiB at most, and a longer one is cut.

| Status field | Describes |
|---|---|
| `hash`, `agents`, `withheld` | The version in force. `agents` has only those with the uid that was recorded, and only operations whose Tool and operation are as they were recorded. `withheld` has what was `irreversible` then, and what is now |
| `unenforceable`, `unknown` | The present spec. `unenforceable` has only what a driver can't do. Other causes are in the message |

A list in the status has 256 entries at most. The message or the last entry says when more were left out.

| `Published` | When |
|---|---|
| `True` | Each gateway of the Org has the record live and in full, for both parts, its driver left nothing out, and each Tool and Model went live. If a driver can't tell what's live, the message says that it's a guess |
| `Unknown`, `Deploying` | A gateway doesn't have it yet. Or the Org has no place at its identity provider |
| `Unknown`, `Waiting` | This version isn't `Enforceable`. The version in force can still be live |
| `False`, `DeployFailed` | A gateway refused the change. The message has only the driver's reason, since its words can name another Org |
| `False`, `TooLarge` | The rules grew since the policy was accepted, and [don't fit in the gateway's record](#what-it-stores) |
| `False`, the driver's reason | The configuration is live, but the driver [left out](#what-the-gateways-loop-does-now) a part of what the policy grants. Or one of its Tools or Models [doesn't go live](#a-tool-that-doesnt-go-live). The message names it, and the controller's log has the driver's words |
| `False`, `NotLive` | A deploy isn't live after 15 minutes |
| `False`, `WrongPart`, `DriverNotFound`, `NotFound` or `NotSupported` | No deploy can come: the provider isn't there, its driver isn't a gateway's, or the identity driver gives no `Token` |
| `False`, another reason | The provider doesn't answer, or the gateway takes no configuration. The Platform's `GatewaysDeployed` says why |

#### A lost record

If `policy-<org>` is gone, the loop makes it again before it judges the present AccessPolicy. It takes the policy record from `live-<org>--<provider>`, byte for byte with its uids, hosts, servers, `actsAs` and operations, and only from a record with the Org's mark:
1. One with the present spec, also if it's still being deployed. Its uids then stay. The same spec can have been accepted twice, with other uids, hosts, servers, `actsAs` or operations.
   If the records with the present spec differ, the loop can't tell which was accepted last. It then takes none, since the older one could give back a right.
2. Otherwise, the one that went live last. If the Org uses two gateways, and different policies went live last there, the loop can't tell which is newer. It then takes none, since the older one could give back a right that was taken away.

If there's none, the present AccessPolicy is judged as if new. **Tested only while the gateways' loop was stopped.** If that loop runs, it can deploy the Org without rights before the record is back.

### Agent

| Condition | True when |
|---|---|
| `IdentityReady` | It has a client, whose id and audience are in status and whose credential is in the broker's namespace |
| `Granted` | Every need and egress profile is granted, and the Org's limit isn't passed |
| `Recoverable` | Always, for a `service` |
| `GatewaysReady` | The **live** configurations allow all its `needs`, and its `fallback`. A newer deploy under way doesn't matter |
| `RevisionReady` | The wanted revision has a sandbox that answers `/readyz` |
| `GatePassed` | The blocking Evals passed, or there are none, or it's a revision that [returns](API.md#going-back) |

The steps from `RevisionReady` on are in [Releasing](#releasing).

- **What an agent does for a user, a role must allow.** Some tools act as the agent also when a user asked, such as a Knowledge's search or a vendor's API
  behind one key. If no role may use such an operation, no user can ask for it. The agent could then call it only with its own token, as if nobody had
  asked. So a `service` or `session` agent that's granted one isn't `Granted`, with the reason `NoRole`, and the gateways' configuration leaves that operation out.
- **A new right is tested after it's granted.** A grant doesn't change the revision, so the gate doesn't run before it. When an Agent gets a tool or a
  model, its blocking Evals run against the revision that serves ([not during a Hold](#holds)). If one fails, the Agent isn't `Ready`, with the reason `GateFailed`, and it goes on
  serving. To stop it, use a Hold.
- **The [identity broker](IDENTITY-BROKER.md) adds the user's token,** and the agent never gets one. A `service` is shared, so the agent must still pass on
  [the request's id](AGENT-GUIDE.md#what-every-agent-does). If it mixes up two requests, one user's call is made as the other user.
- **The identity provider limits what an agent's client may exchange a token for:** the audiences of its Org's gateways only. Only the broker uses
  that client, and asks for nothing else. This second limit holds if somebody gets the credential.

#### What is built of an Agent

The Agents' loop goes as far as `Ready`, for a `service` without an Eval that blocks. **It was tested on a real API server, with stand-ins for the products.** On 27 Dec 2026 it also [started test agents on a real cluster](../tests/two-customers/README.md#results).

| Step | What the loop does |
|---|---|
| The archetype | Only a `service` goes on. Another one gets `NotInThisVersion`, and nothing is made for it |
| `IdentityReady` | It keeps the client at the identity provider, and writes its credential in [the broker's namespace](#what-the-controller-does-for-the-identity-broker). The client's id and audience go in the status |
| `Granted` | It compares the needs with the policy **in force**, and not only with the AccessPolicy as it's written. `status.missingGrants` has what's missing |
| `GatewaysReady` | It reads the live record of each gateway, and the broker's routes. Both must have all that the Agent needs |
| What a sandbox may reach | It applies this to each of the Agent's sandboxes, before all other steps: [the rule](#when-a-right-is-taken-away) |
| `RevisionReady` | It [releases a revision](#releasing), and keeps its sandboxes: [release.go](../src/controller/loops/release.go). It needs the conditions before this one, and the Org's `TracesReady` |
| `GatePassed` | `True` for a revision that serves. A revision with an Eval that blocks isn't started: `RevisionReady` is `False`, with `NotInThisVersion` |

- **An Agent that was made again gets nothing** of what the earlier one was granted. `Granted` is `False`, with the reason `NewOwner`, until the security owner changes the AccessPolicy.
- **A new version of the AccessPolicy that isn't judged yet** gives `Waiting`, and not `NotGranted`.
- **The identity provider is asked again every 10 minutes,** and at once if something that the client depends on changes. A person can change a client there.
- **If the identity provider fails,** the id and the audience stay in the status. The Agent may still serve with them. Only `NotOurs` removes both.
- **If a condition isn't `True` any more,** the revision that serves goes on, and its crashed sandboxes are made again. Nothing new is released.
- **If [the platform's part](#when-the-platforms-part-changes) changes, the revision that serves rolls** to a new template. The old sandboxes serve until all the new ones answer.
- **With fewer `replicas`,** the sandboxes that are too many leave the list first. They're deleted when no request can be under way there.
- **An agent that [hangs or ends](ARCHITECTURE.md#an-agent-that-hangs-or-exits) counts as a crash.** Its sandbox is made again when every replica of `agent-proxy` with a fresh view says that it doesn't answer. If one replica gives the controller no answer, nothing is replaced. During a Hold nobody asks the sandboxes, so nothing is replaced either.
- **If Substrate's router is down, every agent looks as if it hangs.** The controller then makes sandboxes again without need. [The limit for all starts](#who-goes-first) and the next rule slow this down.
- **A sandbox that crashed three times in 10 minutes** is tried again only every 5 minutes: `Crashing`.
- **After something was taken away, [new sandboxes](#connections-that-stay-open) take the place of those that run.** `status.revisions.current.replacing` names those that must go.
- **While [a Hold](#holds) is there, the loop starts nothing,** and `Ready` is `False`. It doesn't suspend the sandboxes that run, except those in `replacing` after 15 minutes. `agent-proxy` refuses their requests.
- **What an earlier Agent left goes by itself,** [within about 20 minutes](#deleting-and-cleaning-up). It's there only if a person removed the finalizer. The new Agent begins with a higher number.
- **A Secret that an earlier Agent left is `NotOurs`** for a new Agent of that name. It goes with the earlier Agent's client, within about 10 minutes. If that client is gone already, a person deletes the Secret.

**Not built of a release:**
- Evals, and so the gate.
- [The turns of the Orgs](#who-goes-first). There's only the limit for all starts.

#### When a right is taken away

The agent continues to serve, without that right. Nothing new is released until it is `Granted` again. To stop the agent itself, use a Hold.

| Taken away | Who stops it | When |
|---|---|---|
| A tool or a model | The gateways | New calls: when the deploy is live. Open streams: not known, [to try first](#to-try-first) |
| A role that may use the agent | `agent-proxy` | When the policy is `Enforceable` |
| An EgressProfile | The controller, on each running sandbox | New calls: at the next run of the loop, and [up to 14 seconds](#the-old-policy-lasts-a-little-longer) more. It waits for no gateway and no release. Open connections: 15 minutes later at most, if the controller, the API server and `ateapi` work. [If they don't](#connections-that-stay-open), it takes longer |

**A sandbox's egress policy has only the profiles that are `Valid` now, and granted now or in the Org's `defaultEgress`.** The controller makes it from the policy in force, never from what the Agent asks for:
- A profile can lose its grant, be deleted or stop being `Valid`. The controller then removes its hosts and its credential from each running sandbox.
- If two profiles now give one host different credentials, the controller removes that host.
- It does this first, before all other steps for that Agent, and also when the Agent is not `Granted`.
- If `ateapi` does not answer, the sandbox keeps the old policy. `RevisionReady` is then `False` with the reason `EgressNotApplied`.

An AccessPolicy that isn't `Enforceable` takes nothing away, since the version before stays in force. When it can't wait, use a Hold.

##### Connections that stay open

**A new egress policy stops new calls, and not those under way.** We [saw this on a cluster](../tests/cluster/README.md#results): in the one try that we made, the first new call was refused. Two open streams went on to their normal end.
So an agent could keep a connection to a host for a long time after it was taken away. The controller therefore applies the new policy at once, and then replaces the sandboxes:

1. Write the names of the sandboxes that must go in `current.replacing`, each with the time.
2. Apply the new policy to all of them.
3. Wait [15 seconds](#the-old-policy-lasts-a-little-longer). Then make new sandboxes with the new policy, beside the old ones. The template is the same, so each takes the lowest number that's free.
4. Put each on `current.sandboxes` when it answers `/readyz`. When all do, take the old ones off, in one write. They get no new requests.
5. Do step 8 of [a release](#releasing). Compare the sandboxes' names, since the template doesn't change. Then delete the old ones, and take their names off `replacing`.

**This is built,** and [ran on a cluster](../tests/two-customers/README.md#results) on 27 Dec 2026: the new sandbox took over, and the open connection ended with the old one. What follows after 15 minutes was tested with stand-ins only.

**After 15 minutes it waits no longer.** New sandboxes may not start, or a replica of the proxy may not answer. Without a limit, the connections would stay open for as long as that lasts. So 15 minutes after step 1:
- If the new sandboxes serve, it deletes the old ones.
- If they don't, it takes the old ones off the list one by one, suspends each, resumes it and puts it back. The next one waits for that, but for 2 minutes at most. The new ones that are too many then go.
- If the status can't be written, it suspends none, and tries again. This isn't as for [a Hold](#holds): it would send requests to a suspended sandbox.
- If a suspend or a resume fails, it deletes that sandbox. It then makes it again, as after a crash.

This cuts off requests under way. With one replica, the agent is away for that moment. Substrate closes a sandbox's connections before it suspends it: read in the code and the guide of 1.1.0, and [seen once on a cluster](../tests/cluster/README.md#what-a-suspend-ends).

###### The old policy lasts a little longer

**For 15 seconds after the change, the controller starts and resumes no sandbox of this Agent.** The time begins when no sandbox has the old policy: each has the new one, or is deleted.

Substrate's egress gateway keeps a policy for 10 seconds, under the sandbox's name and not its uid. A fetch that's under way can add 4 seconds. So a sandbox that's made again under its old name could open a connection with the old policy. Nobody would look for that connection.

- **A name stays in `replacing` for these 15 seconds at least,** also after a crash or a Hold. After a restart, the controller applies the policy again and begins to count again.
- **A longer `--egress-policy-cache-ttl` at the gateway needs a longer wait.** 10 seconds is its default.
- The limit was read in the code of 1.1.0. On a cluster, [6.9 seconds](../tests/cluster/README.md#what-a-suspend-ends) was the longest of five tries.

###### What counts, and what can go wrong

**The platform's own addresses don't count.** If the broker's or the traces' address changes, a [roll](#when-the-platforms-part-changes) follows.

**What counts as taken away.** The controller compares the policy that a sandbox has with the new one. A host or a port that's missing counts, and so does a credential that's missing or has changed. A policy that only adds something is applied, and replaces no sandbox.

**What status says.** While `replacing` has a name, `RevisionReady` is `Unknown` with the reason `ConnectionsOpen`. Often the Agent still asks for the profile, so it isn't `Granted`, and `RevisionReady` is only `Waiting`. So the message of `Granted` then says it too. The same holds for `EgressNotApplied`.

| If | Then |
|---|---|
| The Agent has one replica | The new sandbox starts beside the old one, so the agent isn't away |
| A release or a roll is under way | A sandbox that gets no users' requests yet doesn't get the new policy: it's deleted, and made again with it after the 15 seconds. A candidate's Evals start again. Those that step 8 waits for are in `replacing` too, and go after 15 minutes at the latest. If the template changes too, one roll does both |
| Something more is taken away meanwhile | The new sandboxes must go too, and their names are added. Each name keeps its first time |
| The Agent is held, or a Hold comes meanwhile | The Hold suspends the sandboxes, and that ends their connections. The new policy is applied to them. Their names leave `replacing` once they're suspended and the 15 seconds are over. Only then can they be resumed. New ones that aren't on the list yet are deleted |
| A sandbox crashes | Its connections are gone. The gateway can still have the old policy for its name. So it's made again only when the 15 seconds are over, also if it crashed just before the change |
| The controller stops | The next one finds the names and the times in `replacing`, applies the policy again and goes on |
| The status can't be written | The policy is applied all the same, and the write of the names is tried again. If the controller also stops before that, nobody knows of the open connections. Use a Hold to be sure |
| `ateapi` is down | Nothing changes at the sandboxes: `EgressNotApplied`. The 15 minutes can then pass, and the controller acts when `ateapi` is back |
| The API server is down | The controller can't see that something was taken away. If it goes down later, the controller loses its lease and stops. The 15 minutes can then pass, and the next one goes on |

- **Who can't wait uses a Hold.** It suspends the sandboxes at once.
- **Version 2 needs another way.** The sandbox of a session or a run holds its state, so a new one can't take its place. To suspend and resume it could do. That isn't designed.
- **A model or a tool that's taken away replaces no sandbox.** Nobody tried what a gateway does with an open stream when a deploy takes the right away. [We need to know](#to-try-first) if it cuts the stream or lets it end, and how long a stream can last.

### Eval

`SourceReady` when its ConfigMap has `golden.yaml`, `redteam.yaml` or both, and every case names one of its `users`. `Granted` when each user's role is the Org's,
and each user is a test user. `Granted` doesn't depend on the password: a wrong one makes the run `Errored`.

**Each user must be a test user.** An Eval acts with real tools, and what its users spend counts against `eval-runner`'s budget, not the agent's. So a
real person in an Eval would have their data changed, and would escape the agent's budget and limits. The identity driver says how the provider marks a
test user, for example a group. A user without the mark makes the Eval not `Granted`, with the reason `NotATestUser`. Never give the mark to a person.

**[An Org admin](ARCHITECTURE.md#three-admins) may give the mark** ([issue 39](https://github.com/sachiachar/loopstrata/issues/39)). This admin makes the Org's users and gives them roles already. Two rules limit it:
- **Neither a test user nor the agent's team may be able to give the mark.** The team writes the Eval, so it could otherwise name a real person.
- **The controller checks the mark before each run.** If it can't check, nothing runs.

None of this is built.

**The gate checks quality. It isn't a security control.** The agent's team writes `spec.evals` and can remove `blocks`. Its image can also see that a
test user is asking, and answer differently. What protects users is the grants, the gateways and Holds. Two things help:
- Put the attacks in an Eval of their own, with `redteam.yaml` in a ConfigMap of its own, and let only the security owner change both in git.
- A gate that the security owner requires, and the team can't remove, needs a new field. It's a [proposal](#proposals-to-settle).

### Hold

`InForce` when every running `agent-proxy` replica says it refuses, ready or not. `Stopped` when two lists, 15 seconds apart, show that nothing it holds is running. [More below](#holds).

## Deleting and cleaning up

**An AccessPolicy, an Agent, a Tool and an Org are built,** and tested on an API server with stand-ins for the products. On 2 January 2027 they also [ran on a real cluster](../tests/cluster/README.md#deleting-an-agent-and-an-org), except for a Tool and for a product that's down. The rest comes in [step 9](#the-order-to-build-it-in) ([issue 396](https://github.com/sachiachar/loopstrata/issues/396)).

```mermaid
flowchart TD
    D[somebody deletes it] --> F[the finalizer keeps it.<br/>The loop makes nothing new]
    F --> S[take the next step]
    S --> Q{is all of it gone?}
    Q -- not yet --> W[first condition Unknown, Deleting]
    W --> S
    Q -- a person must help --> B[first condition False,<br/>DeletionBlocked or NamespaceInUse]
    B --> S
    Q -- yes --> G[remove the finalizer.<br/>The resource goes]
```

- **Each AccessPolicy, Agent, Tool and Org gets the finalizer `loopstrata.org/cleanup`** before its loop makes anything. One from before an upgrade gets it when the new controller starts.
- **Delete the Platform last.** Without it, a deletion waits while something is left at a provider.
- **An Org waits for all that it holds,** and its message names these resources. It doesn't delete them: a person does, before the Org or after it.
- **Until an Org is gone, it still counts.** For example, another Org can't take over a trace store that only one Org may use.
- **The controller must run.** If you remove it first, these resources stay until a person removes their finalizer. The same holds after you go back to a version without this.
- **An object with another [owner mark](#the-owner-mark) stays,** and doesn't hold the deletion.

**The other kinds have no finalizer yet,** so a deleted one is gone at once. If something else holds it, no loop runs for it. So the controller makes nothing new for it.

**To delete an Org deletes its users.** Its place at the identity provider goes, with all accounts in it, and the controller can't bring them back. So all that can hold the deletion comes before that.

**What stays after an Org is gone.** Delete these by hand:

| What stays | Why |
|---|---|
| [Its project in the trace store](#the-key-for-traces), with its traces | A person made it |
| [Its keys](#who-puts-a-key-where) in the controller's namespace | A person put them there |
| Its place at an identity provider that it used before | The status names only the provider of now |

[DATA-MODEL.md](DATA-MODEL.md#changes-and-deletion) says what holds a deletion, and what each one undoes. Each step below can be done twice, so after a crash the controller starts again from the first.

| Deleting | Steps, in order |
|---|---|
| **An AccessPolicy** | 1. Put a version in `policy-<org>` that grants nothing. `agent-proxy` and the broker's routes follow it at once.<br/>2. Wait until no gateway's record gives an Agent of the Org anything. Gateways that the Org used before count too.<br/>3. Delete `policy-<org>` |
| **An Agent** | `agent-proxy` refuses at once, since it sees the deletion too. The broker's routes and the gateways' next deploy leave it out. Two halves don't wait for each other:<br/>- the sandboxes go, then their templates, also those that an earlier Agent of this name left;<br/>- the client goes, then its Secret at the broker, and [the copies of its keys](#the-key-of-an-egressprofile) |
| **An Org** | 1. Wait until the Org holds none of our resources, and its namespace none of the customer's own.<br/>2. Wait until no gateway's record has the Org. Gateways that it used before count too.<br/>3. Delete the sandboxes and the templates that were left. Then delete its atespace, and its entry in the credential provider's list.<br/>4. Delete `signin-<org>`, and then its place at the identity provider.<br/>5. Look for the customer's own objects again. Delete its namespace, and wait until it's gone.<br/>6. Delete `policy-<org>`, its `live-…` records and its `routes-<org>` |
| **A Tool** | 1. The gateways' next deploy leaves it out. A new version of the policy doesn't wait for it.<br/>2. Wait until no gateway's record has it. Gateways that the Org used before count too.<br/>3. Delete [the copies of its document](#the-trimmed-copy) |
| **A Knowledge** | Delete its Tool as above. Then delete the dataset, so no search meets a missing dataset |

- **An Org's namespace can hold a customer's own Services,** such as the API behind a Tool. The controller never deletes these without a person's decision. While there's a Pod, a Service or a PersistentVolumeClaim, the Org
  stays, and `NamespaceReady` is `False` with the reason `NamespaceInUse`. The message names up to ten of them. All else in the namespace goes with it, such as a customer's own ConfigMaps and Secrets.
- **The credential provider doesn't restart when an Org goes.** Until the next restart it still has the Org's entry. No sandbox can use that: the atespace is gone, and [its name](#the-owner-mark) is never used again.
- **If a provider is down,** the resource stays with the reason `DeletionBlocked`, and the message names the provider. The controller tries again. An AccessPolicy, a Tool or an Org says so too when a gateway still has it after 15 minutes. So does an Org whose namespace isn't gone after that time.
- **If a provider is gone for ever,** a person removes the finalizer. What's left at that provider keeps its [owner mark](#the-owner-mark), so no later Org or Agent gets it.
  A gateway that nobody can reach can keep the old rights. `policy-<org>` then still grants nothing, so a new AccessPolicy doesn't [bring them back](#a-lost-record).

**What else it removes.** Things can be left if a person removed an Agent's finalizer, or if an Agent's history forgot an old version. Every 10 minutes, [the Org's loop](../src/controller/loops/leftover.go) searches the Org's places for them:

| Left over | Removed |
|---|---|
| A sandbox of an Agent that isn't there, or with a lower number than all in its Agent's status | At the second search in a row that finds it |
| A template of such an Agent, or with such a number | The same, once no sandbox uses it |
| A client with the Org's mark, for an Agent that isn't there or has another uid | At once, and first its Secret at the broker |
| A dataset whose Knowledge isn't there | Not built: no loop has that kind yet |

- **Two searches are further apart than the longest request.** So no request is cut off that began before the first.
- **The Agents come from the API server,** and not from the copy in memory. They're read after the product's list. So an Agent that's just being made loses nothing.
- **If an Agent has lost its status,** all its sandboxes and templates stay. One with a higher number than the status has stays too: somebody can have put an old status back.
- **A name that isn't `<agent>--v<number>-<hash>` stays.** The controller didn't make it.
- **If a product fails,** the Org stays `Ready`. The log says why, and the next search tries again.
- **Not found:** a Secret at the broker whose client is gone already. The controller may not list the Secrets there. A person deletes it.

An Agent's own loop removes [the templates that its newer versions don't need](#agent).

On a real cluster, the search [removed two templates](../tests/cluster/README.md#deleting-an-agent-and-an-org). All the rest was tested with stand-ins only, such as a sandbox or a client that was left.

## Gateways

One gateway usually serves several Orgs, has one configuration, and takes minutes to deploy. So it has a loop of its own.

```mermaid
sequenceDiagram
    participant W as the world
    participant G as gateway's loop
    participant R as live-… records
    participant D as gateway driver
    W->>G: something in its configuration changed
    G->>D: render, from the accepted policies, Tools, Models and Agents
    D-->>G: configuration and its hash
    alt the live gateway reports this hash
        G->>R: what's live
    else another
        G->>G: a right is taken away: go on. Else wait for the rest of the batch window
        G->>R: what's being deployed
        G->>D: deploy
        loop every second, and every 10 s after half a minute
            G->>D: which hash is live?
        end
        G->>R: what's live
        G->>W: run the loops that waited for it
    end
```

- **It renders only what was accepted:** the policy in `policy-<org>`, Tools whose operations were found, and Agents that have an identity client. So one Org's mistake never blocks another's
  change, and never reaches the gateway.
- **The same input gives the same configuration, byte for byte.** The hash covers it, and the version of each Secret it uses, but no secret: the hash is public, in an answer of the gateway.
- **One deploy at a time.** What changes meanwhile goes into the next.
- **A right that's taken away waits for nothing.** It's deployed at once, and [replaces a deploy that isn't live yet](#a-right-thats-taken-away-at-a-gateway).
- **`Published` and `GatewaysReady` come from the live gateway,** never from a deploy that was accepted. A gateway can have many nodes, and a deploy reaches them one after the other. The hash is live only when
  **each node** has it. One answer with the new hash doesn't show that: a node with the old configuration can still allow a call that was taken away. The driver says how it knows.
  [agentgateway's](../.claude/skills/driver-agentgateway/SKILL.md) asks each copy at its own address, and never Kubernetes' status.
- **A copy that stops counts until it takes no new call.** It can then finish its open calls for minutes, [as it must](../.claude/skills/driver-agentgateway/SKILL.md#copies-that-come-and-go), and holds no deploy back.
- **A deploy that isn't live after 15 minutes** makes `GatewaysDeployed` false, and is tried again after a growing delay.
- **One Org's change never holds back another's.** Accepted input can still make a deploy fail, for example when it makes the configuration too large.
  The controller then deploys again, without the newest change of one Org at a time. The Org whose change fails alone stays out: its AccessPolicy or Tool
  isn't `Published`, with the reason `DeployFailed`. The other Orgs' changes go live.
- **Rights taken away are never left out.** When the controller leaves out an Org's change, it still takes away the rights that the change removes.
- **A hash it doesn't know** means someone else deployed. It deploys its own again, and says so.
- **A copy with an earlier hash of its own is behind.** The controller waits for it, as for a copy that gives no answer, and starts no deploy. `GatewaysDeployed` isn't `True` meanwhile, and names the copy.
  But someone can also have put that configuration back. So the controller sends the live one again after 30 s, and then later and later. If the gateway's objects are right already, agentgateway's driver writes nothing.

**Taking a right away takes a whole deploy,** which begins at once. Until it's live the gateway still allows the call. When it can't wait, create a [Hold](API.md#hold).

### What the gateways' loop does now

[The loop](../src/controller/loops/gateways.go) runs on the Platform `default`. It was tested on an API server, with a stand-in for the gateway. It also ran [with a real agentgateway and a real Keycloak](../tests/agentgateway/README.md#the-joint-run), for Models only. [On a real cluster with two Orgs' users](../tests/two-customers/README.md#results), it ran with OpenAPI Tools too.

**A gateway is a provider and a part,** `models` or `tools`. The Platform's `use` names it, and an Org's own `use` replaces that for the Org. A gateway that still has a configuration from before is handled too, so that its rights can go.

**Its times** are fixed in the code. They aren't [settings](#settings):

| What | Time |
|---|---|
| The batch window: a change that only adds rights waits for others, from the first that the loop sees | 30 s |
| The least time between two deploys of one part, also for a right that's taken away | 2 s |
| A look while nothing is deployed. This is how it sees a new value in a Secret, which wakes no loop | 30 s |
| A look while a deploy is under way | 1 s in its first 30 s, then 10 s |
| The wait for the copies' answers in one run. Later answers count in the next run | 0.5 s |
| A deploy that isn't live after this is `NotLive` | 15 min |
| The wait before a try again, after a failure or `NotLive`, or while [a Tool or a Model doesn't go live](#a-tool-that-doesnt-go-live) or a copy is behind. It doubles each time | 30 s, up to 10 min |

A new controller starts the batch window again, and the 15 minutes for copies that don't answer.

#### A right that's taken away at a gateway

A change that takes a right away is deployed at once. If another deploy isn't live yet, this one replaces it.

```mermaid
flowchart TD
    A[what is accepted changes] --> B{does it take away what<br/>the last deploy gives?}
    B -- no --> C[wait for the batch window,<br/>and for the deploy under way]
    B -- yes --> D{2 s since the last deploy?}
    D -- no --> E[wait for the rest of it] --> F
    D -- yes --> F{is a deploy under way?}
    F -- no --> H[deploy what is accepted now]
    F -- yes --> G[write replaced: true<br/>in live--provider] --> H
    H --> I[live at each copy:<br/>remove the mark]
```

- **These count as taking a right away:** an operation, a Model, a role or an agent less, one more feature that the policy needs, another token, and an Org that left. Also a Tool with another address, an operation whose method, path or server is another in its document, and a Model with another service, address or key.
- **A product that gives no answer takes nothing away at once.** If a Model's service doesn't answer, the Model goes with the next batch. So a short fault doesn't take it out at once, and back only 30 s later. If a Tool's document can't be read, [the Tool stays](#a-document-that-cant-be-read-any-more).
- **Changes that wait go with it.** The deploy has everything that's accepted by then. If the gateway refuses it, the loop finds whose change that is, as below.
- **A replaced deploy can be at some copies.** `replaced` in `live--<provider>` says so, from before the next deploy until one is live. Meanwhile the loop always deploys, even if the configuration is the one that was live before.
- **`Published` waits for that too.** An example is a policy that goes back to the version that's live. A copy can still have the version in between, so `Published` is `Unknown` until each copy has lost it. The mark in the Org's own record is also `replaced`.
- **One Org can't hold back the others.** Without the 2 s, an Org that changes its policy without end would replace each deploy before it's live.
- **A copy that doesn't answer holds nothing back.** The question goes on beside the loop.

What still takes longer:
- A copy that's cut off from agentgateway's controller keeps the old rules until it's back. To replace it, the controller needs more rights: [issue 55](https://github.com/sachiachar/loopstrata/issues/55).
- A new policy that [waits for a document](#waiting-for-a-document) can wait a minute, also with what it takes away.
- When a Tool's document changes at its address, the reader sees that after 10 minutes at most.
- If another gateway or the API server answers slowly, the loop waits for it: it handles one gateway after the other.
- A call that's open already runs to its end.

Each replacement also begins the 15 minutes until `NotLive` again. So while rights are taken away again and again, `GatewaysDeployed` can stay `Unknown` for longer, although a copy is cut off.

#### A Tool that doesn't go live

A driver can serve each Tool with a process of its own. One that doesn't start, such as for a document that the product can't use, must not hold up every Org. So Live can say `all`, and name that Tool in `Left`, with a reason. agentgateway's driver does that for `openapi` Tools ([how](../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools)).

**A Model can also not go live.** A gateway needs the keys of an Org's issuer to check its tokens. Until it has them, it refuses each token, for the Org's Models and Tools. An issuer that can't be reached must not hold up another Org. So Live can name `Model <org>/<model>` in `Left` too. agentgateway's driver gives the reason `KeysMissing` for these Models, and for each of the Org's Tools. Everything below holds for such a Model as for a Tool, but a Model has no `Published`: only the AccessPolicy says it.

```mermaid
flowchart TD
    A[Live says all,<br/>and names a Tool in Left] --> B{is the Tool in<br/>this deploy?}
    B -- no --> C[the deploy isn't live:<br/>it may be a removal that didn't happen]
    B -- yes --> D[everything else is live.<br/>The record names the Tool in down]
    D --> E[look again every 10 s]
    E -- it went live --> F[the Tool is Published,<br/>without another deploy]
    E -- not yet --> G[from time to time:<br/>the same deploy again]
    G --> E
```

- **It gives nobody a right.** The driver may name a Tool only once nobody reaches more of it than this deploy gives, also not through an earlier document. That document may not be approved any more. A process that runs and is silent can still answer agents, but then only with what this deploy gives. Until then, Live says `some`. The loop can't check this: it's [the driver's duty](DRIVERS.md#what-a-driver-must-do).
- **Neither the Tool nor its AccessPolicy is `Published`.** Both have the driver's reason. The driver's words go to the log only.
- **A removal is never left out.** `Left` can name only a Tool or a Model that the deploy has for that Org. If it names anything else, the loop takes the deploy as not live, and `GatewaysDeployed` says what was named.
- **A Tool that was live can stop too.** The loop sees that at its next look, and says it in the same way.
- **The loop sends the same deploy again,** since a process that somebody deleted doesn't come back by waiting. The first time is after 30 seconds, and each wait is twice as long as the last, up to 10 minutes. Another Tool or Model that stops starts the waits again. This doesn't bring an issuer's keys: the gateway fetches those itself. No record changes, so what's `Published` stays so. If the gateway doesn't take it, only the log says so.

#### What an Org gets at a gateway

Each piece must be there and be the Org's own. If one isn't, the Org gets less, and never more:

| Piece | Comes from | If it's missing or wrong |
|---|---|---|
| How the gateway knows its tokens | The Org's identity driver, with the Org's `status.scopes.identity` as the place. The driver needs `Token` ([DRIVERS.md](DRIVERS.md#adding-one)) | No rights. While the driver says "try again", the live token stays. Without `Token`, the message of `GatewaysDeployed` names the identity provider, with `NotSupported` |
| The policy | `policy-<org>`, with format 1, the Org's uid and its [owner mark](#the-owner-mark). [The AccessPolicy's loop](#accesspolicy) writes it | No rights |
| Agents | Those in the policy's `agents`, with the uid that the record has, and an identity client in status | The Agent is left out |
| Tools | Those with an `openapi` or `mcp` backend, the uid, kind, host and server that the record has, and all their operations found: `OperationsFound` is `True`, or [the document can't be read now](#a-document-that-cant-be-read-any-more). Only the operations in `status.found`, with [the effect, the backend's name, the method and the path](#tool) that the record has | The Tool or the operation is left out, and no agent gets it |
| Each such Tool's document | Its [present copy](#keeping-the-copy). For what stays live, the copy that's live | The Tool is left out until its document is read again. The rest is deployed |
| Tools' keys | The Secret that the Tool's `credential` names, if it's [for the Tool's Org](#the-key-of-a-tool). Its version is in the hash | The driver leaves the Tool out |
| Models | Each Model granted to an agent, if it's `Available`. Its service's address comes from [that service's driver](DRIVERS.md#what-a-driver-must-do). The version of the service's Secret is in the hash | The Model is left out |
| Roles, and the features that the policy needs | The policy, and the Org's limits | — |

Everything is put in order first, so the same input gives the same bytes.

##### The audience of a gateway

A token's audience says which gateway the token is for. The gateways' loop makes the name from the provider in the Platform, and gives it to the identity driver's `Token`:

| The provider | Models | Tools |
|---|---|---|
| `agw`, without `audience` | `agw-models` | `agw-tools` |
| `agw`, with `audience: shop` | `shop-models` | `shop-tools` |

- **The part is always in the name,** also if the provider serves only one of them. So a token for the model gateway doesn't work at the tool gateway.
- **A code sandbox that's reached directly** has its provider's `audience`, or its name, as it is.
- **No two providers may get the same one.** If two do, the Platform's `ConfigValid` is `False`, with `SameAudience`, and the message names both. Until that's corrected, a gateway that already has an Org's rules with that audience continues to follow the Org's policy, also with what the policy takes away. At any other gateway with that audience, the Org gets no rights.
- **A change of `audience` is deployed at once,** like [a right that's taken away](#a-right-thats-taken-away-at-a-gateway). Tokens for the old name are refused when the deploy is live. So calls fail until the callers ask for the new name.
- **The identity broker must ask for the same name.** It takes the name from [`routes-<org>`](IDENTITY-BROKER.md#what-the-controller-gives-it), where the controller writes the same name as in the gateway's rules.

**Full, or removals only.** In each deploy, an Org gets either its accepted rules in full, or only its live rules less what the new ones take away. The second gives nothing new. A lower limit takes away, so it goes in at once. A higher limit waits, and so does the removal of a limit.

```mermaid
flowchart TD
    A[deploy: each Org in full] --> B{Render and Deploy}
    B -- ok --> L[wait until live]
    B -- no Org adds anything --> R[False. Try the same again later and later]
    B -- one Org adds something --> O[that Org is refused: removals only, until its rules change]
    B -- several add something --> S[each is a suspect]
    S --> T[deploy the live rules and one suspect's change, in name order]
    T -- ok --> L
    T -- fails --> O
    O --> A
```

- A Deploy error that says "try again" is not a failure. The same deploy is sent again.
- Only an Org whose rules add something can be blamed. A change that only takes rights away is never left out.
- A change of the Org's token, such as to another realm, takes the live token's trust away. Until that change is deployed, the Org gets no rights.
- A refused Org's change is recorded in its `live-…` record. The record has only the driver's reason. The driver's words are about the whole configuration, and can name another Org's objects. The Platform's condition and the controller's log have them.
- The wait after a failure grows only while the input is the same. Another input is tried at once.
- **What the driver leaves out is recorded.** It can take a configuration and still leave out what it can't enforce, such as a Tool with a backend that it doesn't serve. The Org's record has the name and the reason of each piece of its own. A Model can be left out for each Org that uses it, as `Model <model>`, or for one Org only, as `Model <org>/<model>`. The driver's words go to the log only. So neither the AccessPolicy nor that Tool is `Published`.
- New rules can give the configuration that's live already. The record then names the new rules, and nothing is deployed.
- An Org's rules that [don't fit in its record](#what-it-stores) are refused as if the gateway did, with `TooLarge`. The loop judges that again at each look.
- Live can say `unknown`. The loop then takes the deploy as live after the driver's wait, and the message says it's a guess. agentgateway's driver never says it.
- When a deploy is under way after a restart, the loop waits for it. It doesn't send a second one, unless a right was taken away.
- A deploy that was sent is waited for, when what's accepted has only more rights since. But the loop never sends a configuration that its records don't name. If the deploy is late, and the input changed, the loop deploys what's accepted now.
- An Org that left the gateway during a deploy has its rules in that deploy, so another deploy replaces it. The Org's record is deleted when a deploy without the Org is live.
- A gateway that no Org uses any more gets a configuration without rights. When that's live, its record goes.
- An Org that moves to another gateway gets its rights there. Its first gateway gets a configuration without them. The Org's record there goes when that's live.
- A gateway keeps its configuration when the Platform no longer uses it, or when its provider gets another driver or other settings. The loop continues to deploy to that gateway until a configuration without rights is live there. Then its records go:

  | The Platform's provider | What the loop does |
  |---|---|
  | Still there, with the same driver and settings | It deploys a configuration without rights |
  | Still there, with another driver or other settings | It deploys a configuration without rights, with the driver and settings of the last deploy. `live--<provider>` has them in each part, as `target`. The Secret is the one that `target` names. Only then does it deploy at the new place. Meanwhile, an Org that uses the provider gets no rights at the new place, and `GatewaysDeployed` isn't `True`. With a driver that isn't a gateway's, it's `False`, with `WrongPart`. If the Platform's own check refuses that driver for the part, it's `Unknown`, with `Waiting` |
  | Gone, or this program has no driver of the last deploy, or the settings of the last deploy don't work any more | `GatewaysDeployed` stays `False`. The message says that the last configuration can still be live, with its rights. Put the provider back, or correct what the message says, until a configuration without them is live |

  If the settings are changed back meanwhile, the deploy without rights goes on. Then the Orgs get their rights again. Until that, `Published` is `Unknown`, with `Deploying`.

  The settings are the driver, the `url`, the Secret's name and the `config`, with the driver's defaults. The `audience` isn't one of them. So a change of agentgateway's `namespace` or `gateway` makes the loop take the rights away from the first Gateway. A change of the Secret's name does so too.

- A Platform's `spec.services` grants aren't rendered: the gateway gets no service's rules yet.
- An Org's new policy waits in one part while the other part deploys an older one. Meanwhile, that part takes away what the new policy takes away. So `live-<org>--<provider>` holds two policies at most ([what it stores](#what-it-stores)).

**Not built or not checked:**
- Nothing stops the Platform from taking out a provider that still has rights. The loop says so in `GatewaysDeployed`, as above.
- While a condition before `GatewaysDeployed` is `False`, `GatewaysDeployed` is `Unknown`, with `Waiting`. Its message then doesn't say that a gateway can still have rights.
- An MCP server that somebody else wrote. On 26 Dec 2026, `mcp` Tools ran [with a real gateway](../tests/two-customers/README.md#results), and with a stand-in for the MCP server.
- [examples/acme](../examples/acme/) as a whole, with real products. Its gateway is agentgateway, with [a shared counter](decisions/0016-shared-counter-for-limits.md). But its Platform also names `ragflow` and `s3`, and this program doesn't have these drivers. So the example's `DriversFound` is `False`, and `GatewaysDeployed` waits. In the console's demo, Acme has gateways of its own, with the driver `akamai-ai-api-manager`. This program doesn't have that one either.
- The Platform's `status.providers[].deployedHash`.
- A Model of `anthropic` with no `url` ran through this loop on 29 Dec 2026, on LKE with agentgateway 1.8.1 and Anthropic's API. One agent of one Org asked one question. Streaming and a change of the key weren't tried.
- Not tested: a change of an Org's token, the live token kept while the driver says "try again", and a part of `live--<provider>` without `target`. The loop then takes the settings as unchanged. With a driver that isn't a gateway's, it's `False`.
- **How fast a right is taken away** was measured with Models only, on kind and on LKE: with healthy copies, the last call allowed began 0.2 to 0.4 s after the change, in five rounds each. With one copy cut off and a deploy open, the healthy copy refused another right after 0.2 s. For Tools, only a stand-in was tried. Not tried: many Orgs, whose routes take longer to ask, and a copy that gives no answer at all.
- [The run with a real agentgateway](../tests/agentgateway/README.md#the-joint-run) had no Tools, limits or roles, and two copies on one node. [The run on LKE](../tests/two-customers/README.md) had no limits either. It had Tools, roles, and a copy on each of two nodes. Limits ran in [a run of their own](../tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies), with Models only.

## Releasing

A release moves one step at a time, and status says which. **Each number is written before anything is made with it,** so a crash never leaves a sandbox nobody knows of.

```mermaid
sequenceDiagram
    participant S as Agent's status
    participant C as controller
    participant A as ateapi
    participant P as agent-proxy
    C->>S: 1. candidate: number 2, its hash and template, gate Pending
    C->>A: 2. template for v2
    C->>A: 3. sandbox my-agent--v2-a1b2c3, and its egress policy
    C->>A: 4. resume, which returns once /readyz answers
    C->>S: 5. gate Running
    C->>P: blocking Evals, against v2
    alt all pass
        C->>A: 6. the other replicas
        C->>S: 7. current: v2 with its sandboxes, history: v1
        S-->>P: sends new requests to v2
        C->>P: 8. where do you send requests?
        P-->>C: each replica: to v2
        Note over C: waits for v1's requests to finish
        C->>A: deletes v1's sandboxes, keeps its template
    else one fails or errors
        C->>S: gate Failed or Errored
        C->>A: deletes v2's sandboxes
        Note over P: v1 never stopped serving
    end
```

**Step 7 is the switch:** one write, which either happened or didn't. `agent-proxy` follows `status.revisions.current`, so there's no moment with no revision serving.

**`current.sandboxes` and `candidate.sandboxes` have the names of the sandboxes that have started,** for a `service`. `port` beside them is where that revision listens: `spec.port` can already be the next one's. The controller adds a name when the sandbox answers `/readyz`. It takes the name off before it suspends, deletes or makes that sandbox again. The proxy sends nothing to a sandbox that isn't there,
since [any request would start it](AGENT-PROXY.md#choosing-a-sandbox).

**Step 8 waits for the proxy, and not only for a time.** A replica of the proxy can see the switch later than another. So the controller asks each running replica where it sends that agent's requests. Only when all say
v2 does it wait for the longest request, and then delete v1's sandboxes. If a replica doesn't answer, v1's sandboxes stay and the status says why. This costs capacity, but cuts off no request.

| The controller dies after | The next one finds | And |
|---|---|---|
| 1 | A candidate, no template | Makes it |
| 2, 3 | A template, perhaps a sandbox without a policy | Makes what's missing. Until it has a policy, a sandbox reaches nothing |
| 4 | A sandbox that's running | Goes on to the Evals |
| 5 | `Running`, and no result | Runs them again from the start |
| 6 | `Passed`, not `current` | Checks the replicas, then switches |
| 7, 8 | v1's sandboxes, and v1 not `current` | Asks the proxy again, waits the full time again, then deletes them |
| `Failed` or `Errored` | A candidate that didn't pass, and its sandboxes | Deletes them |

More rules:

- **The spec changes during a release:** the candidate is given up, and its sandboxes deleted. It stays in `history` with the gate it had, so its number isn't used for another.
- **The next number** is one above the highest in status and in the templates.
- **It doesn't start:** `RevisionReady` is false with the reason `StartFailed`, and it's tried again after a growing delay, up to 5 minutes.
- **`Failed` is final** until the Agent changes. **`Errored` is tried again,** after a growing delay up to an hour, since the fault is the Eval's or the platform's.
- **Going back:** if the wanted hash is in `history`, passed and served, steps 5 and 6 need no Evals. Only the newest one that served still has its template. Another's is made again,
  under its old number. **This also skips an Eval that was added, or whose cases changed, after that revision passed.** It runs once the revision serves, and only reports. If it must block, change the Agent, which makes a new revision.

### Sandboxes of a `service`

**They start cold, for now.** Substrate can make a warm snapshot for each template, by starting a first sandbox and waiting for its wake-up probe. That first sandbox has no egress
policy unless a preview feature, `GoldenEgressPolicy`, is on. An agent that needs the network to start, for example to list its tools, would fail there. The controller therefore
turns these snapshots off (`GOLDEN_SNAPSHOT_MODE_DISABLED`). `/readyz` itself needs no network, so most agents could start warm, and [our test agent did](#answered). But its warm start wasn't faster than its cold one: half took about 0.6 s warm, and about 0.5 s cold. A large image can differ, which wasn't tried.

**A template** can't be changed once it's made. It has:

| In it | From |
|---|---|
| Image, port, CPU, memory, `AGENT_SETTINGS` | The Agent: what makes it a revision |
| The wake-up probe, `/readyz` | The [contract](AGENT-GUIDE.md#the-contract) |
| `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT=NO_CONTENT` | Fixed, so that traces [leave out what was said](AGENT-GUIDE.md#traces) |
| `MODEL_URL`, `MCP_URL` | The identity broker's address, with a path for each |
| The traces' address | The Org's `traces` |
| The certificates of Substrate's egress gateway | Without them the agent can't make an https connection |
| `LOOPSTRATA_REVISION` | The revision's hash, to find it again if the status is lost |

#### What the controller does for the identity broker

[IDENTITY-BROKER.md](IDENTITY-BROKER.md) has its design. The controller gives it, in the namespace `loopstrata-broker`:

| | What |
|---|---|
| A Secret `<org>--<agent>` for each Agent | Its client credential, with [the owner mark](#the-owner-mark) |
| A ConfigMap `routes-<org>` for each Org | The addresses and audiences of its gateways, and the two token requests. Also the Org's uid, issuer and atespace, and each Agent's uid and audience, to compare with [the request's id](AGENT-PROXY.md#the-requests-id). [The format](IDENTITY-BROKER.md#what-the-controller-gives-it). Later also the Tools with `route: direct` |

**Both are built.** No broker has used them in a cluster yet.
- **If one part can't be made, only that part is left out:** one Model, or the whole of one gateway. The Agents that need it get `GatewaysReady` `False`, with the reason. One bad address must not stop the Org's other agents.
- **If nothing can be said of the Org, the record is removed.** This is so if it has no place at its identity provider, or no space for sandboxes. The broker then refuses all its calls.
- **The record has only Models that the policy in force grants** to an agent that's there.

**It also puts the broker's address in each sandbox's egress policy,** with the rule that adds the proof. A sandbox gets no address of a gateway or of the identity provider.

#### When the platform's part changes

The traces' address can change, for example. The revision is then the same, but its template isn't. So the template's name is `<agent>--v<number>-<6 characters of the hash of the platform's part>`. A sandbox has the
name of its template, and `-<n>` from the second replica. After [a replacement](#connections-that-stay-open) the numbers can be others. `status.revisions.current.template` has the name that serves.

The controller does a **roll**. It is like a release, without Evals and without a new number:
1. Make the new template and all its sandboxes, beside those that serve.
2. When all answer `/readyz`, write the new names in `current.template` and `current.sandboxes`, in one write. This is the switch.
3. Do step 8 of a release.

- **A roll needs the same conditions as a release,** and waits while there's a Hold. The Agent's Evals don't run.
- **No agent is away during a roll,** also with one replica. If the new sandboxes don't start, the old ones continue to serve, and `RevisionReady` is `False` with the reason `RollFailed`.
- **The old sandboxes lose the old address at once,** since [what a sandbox may reach](#when-a-right-is-taken-away) follows the platform's settings. If the broker's address changes, the agent's calls to models and tools fail until the switch. If the traces' address changes, traces are lost until then. So keep the broker's address if you can.
- **A roll needs up to twice the sandboxes** for a short time. [The limits on starts](#who-goes-first) spread the rolls of many agents.
- **The hash covers the values only,** such as the addresses. A new version of the controller with the same values starts no roll.
- **If a candidate is being tested,** it's made again from the new template, and its Evals start again.

**Applied in place:** `replicas`, and the egress policy. For fewer `replicas`, the controller first takes the names off `current.sandboxes`. It does step 8 of a release before it deletes a sandbox, so that no request is cut off. It compares the sandboxes' names, since the template doesn't change. Those that serve now stay, the lowest numbers first. A new policy replaces the old one on every sandbox. Substrate uses it for a running one [within 14 seconds](#the-old-policy-lasts-a-little-longer). If the policy takes something away, the controller [replaces the sandboxes](#connections-that-stay-open) too.

**When one crashes,** its name leaves `current.sandboxes`. It's deleted and made again under the same name, and gets back on the list when it answers. From then on, only [failures that began later](AGENT-PROXY.md#the-address-for-the-controller) count. After a restart, the controller counts only those that began after its start. That holds for crashes too. After three crashes of one sandbox in 10 minutes `RevisionReady` is false with the reason `Crashing`, also if another one serves. It's tried again
every 5 minutes. A start that fails isn't a crash: that's `StartFailed`. **The controller never goes back to an older revision by itself:** a person [does that](API.md#going-back).

### Who goes first

Starts, Evals and reads have limits for the whole installation. Without a rule, one Org's large release could delay another Org's crashed agent. So each kind of work has a queue for each Org, and the Orgs take turns.

| Order for starts | |
|---|---|
| 1 | A sandbox that replaces a crashed one, or one that a Hold stopped. One that was suspended [to end its connections](#connections-that-stay-open). Two places are kept for these |
| 2 | The first sandbox of an agent that has none |
| 3 | A sandbox that replaces one [after something was taken away](#connections-that-stay-open) |
| 4 | Releases |
| 5 | Rolls |

While another Org waits, one Org has at most half of the places. A release's own steps don't change: if it waits for a place, its status says so.

## Running `cases`

1. Check that the case's user has [the mark](#eval). Then the identity driver signs in as this user, with the password in the Secret its `credential` names. The token lives for a short time, and is for this agent's audience only.
2. Send the question to `agent-proxy`, at [the controller's port](AGENT-PROXY.md#an-evals-way-in), with that token. Name the revision to test. `NotReady` means that the agent didn't get the message, so send it again, for a minute at most.
3. Check the answer in code, against the case.
4. Write the result to the Agent's status: state, pass rate, and the ids that failed. Never the answers, which may hold a test user's data.

- **Any error makes the run `Errored`:** a sign-in, a timeout, an answer that isn't A2A. A refusal by a gateway isn't an error, but part of the answer.
- **What the agent uses counts against `eval-runner`'s budget,** [not its own](ARCHITECTURE.md#an-eval-doesnt-spend-the-agents-budget). The controller reads the test user's id from the token that it gets in step 1. The gateway's
  configuration has these ids. The first run with a new test user waits until it's live. If the budget is spent, the run is `Errored`.
- **One run at a time for each Agent,** so two can't disturb each other's test data.
- **The gate tests each model the agent can end up on:** its own, each `fallback`, and the `then` of its budget. A run asks the gateway to use the
  other model for its calls. If the gateway can't do that, a fallback model is untested, and API.md says so ([to try first](#to-try-first)).
- **A run that's interrupted starts again.** The tools really act, so its users must own only test data.
- **An Org has one run at a time while another Org waits.** [The same turns](#who-goes-first) hold for Evals as for starts.
- **While an Agent is held, only its candidate's Evals run.** An Eval of the revision that serves waits until no Hold is left, whether a grant, an ingestion or `cron` started it. The proxy refuses it too.
- **`cron`** runs against the revision serving. Times missed while the controller was down count as one.

## Holds

1. `agent-proxy` watches Holds itself. It refuses at once, and [ends the requests under way](AGENT-PROXY.md#holds).
2. The controller asks each running replica of the proxy which Holds it refuses for. It also asks those that aren't ready, since they can still serve on open connections. Once all have this one, or say that they refuse everything (`refusesAll`): `InForce`, and `status.since`.
3. It takes the sandboxes' names off `current.sandboxes`, and suspends them, returning only once the snapshot is stored. If the status can't be written, it suspends them all the same.
4. **It looks again.** Substrate's router [can still wake one](AGENT-PROXY.md#holds) for some seconds, for a request that the proxy has ended. A sandbox that runs or starts is suspended again. After `InForce`, two lists at least 15 seconds apart must show none. Then `Stopped`, and `status.sandboxes`.
   Each later list checks this too, as long as the Hold is there. On a cluster, a sandbox [woke 19 seconds after the proxy had closed its request](AGENT-PROXY.md#holds). So `Stopped` can be true and then `False` again, until the sandbox is suspended once more.
5. At `until`, it deletes the Hold.
6. Once no Hold is left, it resumes them, and puts each on the list when it answers. The proxy then sends it requests again.

- **A crashed sandbox counts as stopped,** and isn't made again while it's held. More `replicas`, a roll and [a replacement](#connections-that-stay-open) also wait until no Hold is left.
- **A Hold on an Agent doesn't stop its next release,** whose candidate runs for its Evals. If that becomes `current`, its sandboxes are then suspended too.
- **A Hold on the Org** also stops candidates and Evals under way.
- **A replica of the proxy that doesn't answer** keeps `InForce` at `Unknown`. The controller suspends without waiting for it. `Stopped` can then still be true, from the lists alone.
- **The team that's held can't end another's Hold.** Only the person in `by`, a security owner, or the controller at `until` may delete it.
  [An admission policy](#what-the-admission-policies-refuse) sets this, since a right to delete in RBAC is for every Hold in the namespace.

## What it needs from `agent-proxy`

[AGENT-PROXY.md](AGENT-PROXY.md) has its design. This is what the two agree on:

| The proxy | So that |
|---|---|
| Sends requests and health checks only to the sandboxes in `status.revisions.current.sandboxes`. An Eval's go to the list of the revision that it tests. An Agent without a `current` gets no user's request | One write is the switch, for a release and for a roll. Only the controller starts a sandbox |
| Says where it sends each agent's requests, at [the address](AGENT-PROXY.md#the-address-for-the-controller) where it says its Holds | Step 8 of a release cuts nothing off |
| Sends to another sandbox if one doesn't answer [before the message is sent](AGENT-PROXY.md#choosing-a-sandbox), and never sends a message twice | A crash of one isn't an outage, and no tool acts twice |
| Takes who may use an agent from `policy-<org>`, not from the AccessPolicy, and only for the Agent's uid that's recorded there | It and the gateways enforce the same version, and [a name that's used again](#accesspolicy) gets nobody in |
| Refuses an Org's requests if it has no `policy-<org>` | A lost record gives nobody a right |
| Accepts a token only if it's from the Org in the address: its issuer, and the organization it names. A token that an agent's client got for itself is refused | No Org reaches another's agents, and no agent calls another as itself |
| Lets only the controller name a revision, at [a port of its own](AGENT-PROXY.md#an-evals-way-in). Through a Hold on an Agent, that's the candidate only | Nobody else reaches a candidate, and no Eval wakes what's held |
| Says which Holds it refuses for, at an address only the controller may reach. Each proves who it is: the proxy by its certificate, the controller by its service account token | `InForce` is true |
| **Refuses every request,** and isn't ready, until it has read all Holds and policies once, and again when it has had no contact with the API server for 30 seconds. It checks the contact every 10 seconds. It looks at this, and at Holds and the policy, again [just before it sends a message](AGENT-PROXY.md#the-last-look) | It never serves long on an old Hold or policy. To be not ready isn't enough: open connections stay open |
| Gives each request a trace's id. For an Org with an `audit`, sends each request to [the audit service](ARCHITECTURE.md#the-audit-record) first, and refuses it if that fails | No agent acts without a record |
| Seals each user's token for [the identity broker](IDENTITY-BROKER.md), and takes it off the message | No token enters a sandbox |
| Asks `/healthz` of each sandbox it sends requests to, and says which don't answer, and for how long | The controller replaces [an agent that hangs](ARCHITECTURE.md#an-agent-that-hangs-or-exits), once every replica with a fresh view says so |
| Serves each agent's A2A card, from its `card` | A change of the card needs no new sandbox |
| Writes its refusals to [the decision log](DRIVERS.md#the-decision-log) | A security owner sees who was refused, and why |
| Ends every request within [the longest request](#settings), the same setting that the controller waits for at step 8 | None is cut off by a release |

In version 1 it needs **no rights at `ateapi`**: the controller makes every sandbox, and the proxy reaches them through Substrate's router.

## Security

The controller has more rights than any other part of the platform. [API.md](API.md#credentials-the-controller-holds) lists its credentials. These are its rights in the whole of version 1.
[policies/controller-rights.yaml](../policies/controller-rights.yaml) has only those that the built loops need, and each step adds its own:

| Where | It may |
|---|---|
| The API server's checks | Ask who a token belongs to, and whether that account may read [the metrics](#who-may-read-the-metrics). Neither question changes anything |
| Our kinds, everywhere | Read them, write their status and finalizers; create, change and delete Tools; delete Holds |
| Namespaces | Read, create, label and delete |
| RoleBindings | Read them, and create them for the ClusterRole `loopstrata-org` only. For that it has the right `bind` on this one role, and can't change it |
| An Org's namespace, through that role | Create Secrets; get, change and delete the Secrets [`traces`](#the-key-for-traces) and [`egress`](#the-key-of-an-egressprofile), and those of later steps; read ConfigMaps; list Pods, Services and PersistentVolumeClaims; create Events |
| Its own namespace | Get, create, change and delete Secrets; read and write its ConfigMaps and its Lease; create Events, which the election of a leader writes |
| The namespace `loopstrata-broker` | Get, create, change and delete Secrets and ConfigMaps. No list or watch of Secrets ([identity-broker-rights.yaml](../policies/identity-broker-rights.yaml)) |
| The namespace `loopstrata-audit` | Create and change ConfigMaps: each Org's `retain` and `readers`. No Secrets, so it can't read a record |
| `agent-proxy`'s namespace, `loopstrata-proxy` | List the proxy's pods ([agent-proxy-rights.yaml](../policies/agent-proxy-rights.yaml)) |
| The namespace `default` | Create Events. Kubernetes keeps the Events of cluster-wide resources there |
| agentgateway's namespace, `loopstrata-gateways` by default | Read the Gateway. Get, list, create, change and delete routes, agentgateway's policies and backends. Get any Secret there by name. Create Secrets, and change and delete only those it made ([admission policy](#what-the-admission-policies-refuse)). No list or watch of Secrets. List pods ([controller-agentgateway.yaml](../policies/controller-agentgateway.yaml)). **Keep other Secrets out of this namespace,** such as the Gateway's certificates: the controller can read them |
| The small gateways' namespace, `loopstrata-gateways-openapi` by default | Get, list, create, change and delete NetworkPolicies and Deployments. Get, list, create and delete ConfigMaps and Services. List pods. No right on Secrets ([controller-openapi.yaml](../policies/controller-openapi.yaml)). Install it only for [`openapi` Tools at agentgateway](../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools) |
| `ate-system` | Change the credential provider's list, and restart the provider: those two objects, by name ([controller-substrate.yaml](../policies/controller-substrate.yaml)). **The list is powerful:** an entry lets an atespace use Secrets of any namespace, through the provider. No admission policy limits what the controller writes there |
| `ateapi` | Owner, since only an owner creates atespaces |

### What the admission policies refuse

RBAC can't set all the limits. [policies/controller.yaml](../policies/controller.yaml), [controller-substrate.yaml](../policies/controller-substrate.yaml), [controller-openapi.yaml](../policies/controller-openapi.yaml), [git.yaml](../policies/git.yaml) and [holds.yaml](../policies/holds.yaml) set the others. Install them before the controller.
[Their tests](../tests/schema/test_apiserver.py), and [those of the small gateways' policies](../src/controller/drivers/gateways/agentgateway/cluster/small_test.go), pass on a real API server, version 1.37.0.

| Object | Refused | Because |
|---|---|---|
| **Status** of our kinds | A write by anyone but the controller | `revisions.current` decides which revision serves. `revisions.history` decides which one returns without its Evals |
| **Our kinds,** except Hold | A create, change or delete by anyone but Argo CD | Each review in git, such as the security owner's, protects only if nobody can write these directly |
| | A change by the controller, except to finalizers and to the Tools that a Knowledge or a Memory publishes | It decides no rights |
| **Holds** | A create in another's name | `by` says who stopped it |
| | A delete by anyone but the person in `by` and those with the right `release` | A team that's held could end the Hold |
| **Namespaces** | The labels `loopstrata.org/org` and `loopstrata.org/owner`, from anyone but the controller, or at any time but creation. Also in a write to `namespaces/status` or `namespaces/finalize` | The label gives the controller rights in that namespace. On `kube-system` it would give away the cluster |
| | A change by the controller to a namespace without the label | That namespace is not an Org's |
| **RoleBindings** | One by the controller outside an Org's namespace, for another role, or for another subject | It must give rights to itself only |
| **Secrets** | A change by the controller to a Secret that it did not make | A team's Secret can have the name `traces` or `egress` |
| | The label `loopstrata.org/owner` from anyone else | It shows which Secrets the controller made |
| | A change of the annotation `loopstrata.org/hosts`, except by the controller on its own | It says [where the value may be sent](#where-a-secret-may-be-sent) |
| | A change of the annotation `loopstrata.org/org`, except by the controller | It says [which Org may use the key](#who-puts-a-key-where) |
| **Deployments** | Any change by the controller but to one annotation, which restarts the pods ([controller-substrate.yaml](../policies/controller-substrate.yaml)). The small gateways' namespace has its own rules, below | Substrate's credential provider can read every Secret in the cluster. Another image there would have that right too |

**In the small gateways' namespace,** [controller-openapi.yaml](../policies/controller-openapi.yaml) refuses these too. All but the last are only for the controller:

| Object | Refused | Because |
|---|---|---|
| **Each part of a small gateway** | One without its name and its owner in its labels. A change to anything else there | The NetworkPolicy `closed` must stay: without it, a pod with no policy of its own could reach everything |
| **Deployments** | Another image than agentgateway's, or one without a digest. Another command or argument. A second container, a variable, a service account's token. A volume that isn't its own ConfigMap | Who may make a Deployment may run any program |
| **NetworkPolicies** | One for other pods. A way in that doesn't name the port, the pods and their namespace. A way out to an address, to every namespace, or to a namespace `kube-*` or `loopstrata-*`. Only DNS is allowed there | A small gateway needs one API, and nothing of the platform |
| **Services** | One with an address outside the cluster, or for other pods | Only the first gateway calls a small gateway |
| **ConfigMaps** | One that can be changed later | A small gateway's name is made of its files |
| **Secrets** | A new one, by anybody | No pod there needs one |

**These policies don't check two things.** They can't tell whether a way out leads to the right Org's namespace, and they don't count the small gateways. The driver does the first, and a quota limits the second.
Pod Security, at the level `restricted`, refuses a pod there that's root, or that uses the node's network or files.

**What to set at installation:**
- **Argo CD's service account,** in `git.yaml`. The default is `argocd-application-controller` in `argocd`. Argo CD's own web page uses another account, so nobody can delete one of our resources there.
- **The controller's service account,** in `controller.yaml`, `controller-substrate.yaml`, `controller-openapi.yaml` and `git.yaml`, if it has another name.
- **The controller as an owner at Substrate:** add `spiffe://cluster.local/ns/loopstrata-system/sa/controller` to `ateapi.authz.bootstrapOwners`. **A value there replaces the default owner.** So list your admins too, or `system:serviceaccount:ate-system:ate-client`, with commas between. Install Substrate first, with its credential provider for Kubernetes. Without Substrate, the controller's pods wait for their certificate.
- **The right `release` on `holds`,** in a Role for each Org's security owner, and in the controller's. It's a verb of ours, and `holds.yaml` asks for it. Never give a team the verb `*`, since that has it too.

**Two exceptions,** for our kinds and for Holds where they apply:
- **Kubernetes empties a namespace that's being deleted.** So anyone with the right in RBAC may delete what's in it.
- **A person may remove a finalizer** from a resource that's already being deleted, if [a provider is gone for ever](#deleting-and-cleaning-up). They can't change its `spec`.

A cluster admin can change these policies. Nothing here protects against that person. So [a Platform admin must not be one](ARCHITECTURE.md#three-admins) with the same account.

### Secrets

- **The controller reads a Secret only when it needs it.** It never lists or watches Secrets, and keeps none in the copy in memory. controller-runtime does that by default, so it's turned off. The controller has no right to list them either.
- **Give no person the right to read Secrets in the namespace `loopstrata-broker` or in an Org's.** Whoever reads an agent's credential can act as that agent, and whoever reads `traces` can write in the Org's traces. `egress` has the keys for other hosts.
- **To put a Secret in place, a person needs `create` only.** Never add `update`, `patch` or `delete`: the API server's answer can hold the whole Secret. We saw this on version 1.37.0, with a server-side apply and with
  a delete that has `propagationPolicy: Foreground`. [policies/platform-admin.yaml](../policies/platform-admin.yaml) has the rights of a Platform admin, and tests show that they can't see a value.
- **To replace a provider's credential or an Org's key,** make a Secret with a new name, and change `credential` in git. A cluster admin then deletes the old one. Nothing waits for that.
- **To replace an agent's credential, a cluster admin deletes its Secret.** The controller gets a new credential, and the old one stops. Token requests of that agent can fail for a moment. Replacement on a schedule is not designed.

**Substrate adds a credential for a whole host.** Its rules match a name and a port, never a path. It adds the credential to each request that carries the header. Thus an agent can use the trace store's key at
each endpoint of that store. So the key must
only write, or the store's address must accept new traces only. **Otherwise,** an agent can read every trace of its Org, with other users' conversations. So [the driver tries both](#the-key-for-traces), and a key that agents could read with goes to no Org.

#### Who puts a key where

**A Platform admin puts each key in the controller's namespace, and a resource in git names it.** The controller makes all other Secrets itself. Nobody gives it a right for a key. [Decision 0022](decisions/0022-one-place-for-all-keys.md) says why.

| A key for | Named by | Its Secret also names the Org | Built |
|---|---|---|---|
| A provider, such as the identity provider or a model service | The Platform | No | Yes |
| An Org's trace store | The Org | No | Yes |
| [A Tool's backend](#the-key-of-a-tool) | The Tool | Yes | Yes |
| A Knowledge's or an Eval's git repository, a Knowledge's bucket | The Knowledge, the Eval | Yes | No |
| An Eval's test user | The Eval | Yes | No |
| [A host in an EgressProfile](#the-key-of-an-egressprofile) | The EgressProfile | Yes | Yes |

- **The annotation `loopstrata.org/org` names one Org.** An Org's team can write a Tool, so it could name any Secret. Without its Org's name there, the controller doesn't use the Secret. The status is the same as for a Secret that isn't there, so nobody can find out which Secrets exist.
- **The Platform and the Orgs need no such name.** Only Platform admins write them, and the security owner approves.
- **Each Secret also names [the hosts](#where-a-secret-may-be-sent) that may get it.** Neither annotation can be changed later.
- **Start a key's name with its Org's,** such as `acme-search-1`. All Orgs' keys are in one namespace.
- **When an Org is deleted, its keys stay.** Ask a cluster admin to delete them. Otherwise, a new Org of the same name could use them.

#### The key of a Tool

A Tool's backend can take [a key](API.md#tool) in place of the user's token.

```mermaid
flowchart LR
    admin(["Platform admin"]) -- "makes" --> secret["Secret acme-search-1,<br/>in the controller's namespace,<br/>for the Org acme"]
    team(["Org's team"]) -- "names the Secret,<br/>in git" --> tool["Tool"]
    tool --> ctl["controller"]
    secret -- "reads" --> ctl
    ctl -- "a copy, for the gateway only" --> copy["Secret in the<br/>gateway's namespace"]
    copy --> gw["tool gateway"] -- "the call, with the key" --> backend["the Tool's backend"]
```

1. Put the key in a file, `token`, without a new line at its end.
2. Make the Secret. Name the Org, and the hosts of the backend and of the tool gateway:

```sh
kubectl -n loopstrata-system create secret generic acme-search-1 --from-file=token --dry-run=client -o yaml \
  | kubectl annotate --local -f - loopstrata.org/org=acme loopstrata.org/hosts=mcp.example.com,tools.example.net -o yaml | kubectl create -f -
```

3. Name the Secret in the Tool's `credential`.

- **If the controller can't use the key, the Tool leaves the gateway.** The Tool's `Published` is `False`, with `CredentialMissing` or `HostNotAllowed`. The Org's other Tools stay.
- **To replace a key,** make a Secret with a new name first, and then change the Tool. Without the Secret, the Tool leaves the gateway. The policy needs no new approval. A cluster admin then deletes the old Secret.
- **To stop a key at once, revoke it at the vendor.** If you take it out of the Tool or delete the Secret, the gateway still sends it for about a minute: the loop looks each 30 seconds, and then waits up to 30 more for other changes.
- **The gateway never gets the user's token for such a Tool.** The key takes its place.
- **The reader has no key.** It lists an MCP server's tools without one. If a server wants a key for its list, `OperationsFound` is `False`, with `NoAnswer`.

**Tested** on an API server. On 1 Jan 2027, it ran [with a real gateway and a server outside the cluster](../tests/agentgateway/README.md#a-tool-with-a-key), while the Secret was still in the Org's namespace. That day, an agent also used a real vendor's MCP server this way, through the identity broker. Later that day, that agent's key moved to the controller's namespace, and its search worked as before. A change of the Secret's Org was refused. Which headers the vendor got wasn't seen.

#### The key of an EgressProfile

A profile's rule can add a key to the calls to its hosts. The agent never gets the key.

```mermaid
flowchart LR
    admin(["Platform admin"]) -- "makes" --> secret["Secret helper-github,<br/>in the controller's namespace,<br/>for the Org acme"]
    owner(["Security owner"]) -- "names the Secret,<br/>in git" --> profile["EgressProfile"]
    profile --> ctl["controller"]
    secret -- "reads" --> ctl
    ctl -- "a copy" --> copy["Secret egress, in the<br/>Org's namespace"]
    copy --> gw["Substrate's<br/>egress gateway"] -- "the call, with the key" --> host["the host"]
    agent["sandbox"] -- "the call" --> gw
```

Make the Secret as for [a Tool](#the-key-of-a-tool), and name each host of the rule in `loopstrata.org/hosts`. `{agent}` in the name is the name of the Agent that uses the profile. A profile is for all Orgs, but a Secret is for one. So if two Orgs use the same profile, give their agents different names and use `{agent}`, or make a profile for each Org.

- **If a key can't be used, the sandboxes don't reach that host.** `RevisionReady` of the Agent is `False`, with `CredentialMissing` or `HostNotAllowed`, and nothing new is released. What serves goes on without that host. The Agent's other hosts stay.
- **Each Agent has its own copies.** The name of a copy has the Agent's name, and a hash of the Secret's name, its key and the host. So a rule for an earlier host never gets a later key.
- **A key that's taken away leaves the copy first,** and then the sandboxes get the new rules. The controller then [replaces the sandboxes](#connections-that-stay-open), as for each host that's taken away.
- **When an Agent is deleted,** another Agent's loop takes its copies away. If it was the Org's last one, the Org's loop does that, within about 10 minutes.
- **A Secret `egress` that an Org's team made stays as it is.** An Agent that needs a key is then not `RevisionReady`, with the reason `NotOurs`.
- **To replace a key,** make a Secret with a new name first, and then change the profile. The controller replaces the sandboxes. If the name has `{agent}`, its new name needs it too.
- **If a cluster admin makes the same Secret again with a new value,** no rule changes and no sandbox is replaced. The controller copies the value when the Agent's loop next runs. Substrate's provider then reads it within 10 seconds: read in the code of 1.1.0. In [a run on a cluster](../tests/cluster/README.md#the-key-of-an-egressprofile), the first call with the new value came after 14 seconds. If the loop runs while there's no Secret, the sandboxes lose the host.
- **All copies of an Org fit in one Secret of 1 MiB.** With more, the API server refuses the change, and the Agents whose keys don't fit say so.

**Tested** on an API server, with a stand-in for Substrate. On 1 January 2027 it also [ran on a real cluster](../tests/cluster/README.md#the-key-of-an-egressprofile), with Substrate 1.1.0 and one agent. After the Secret was deleted, calls still carried the key for 14 seconds.

#### Where a Secret may be sent

Whoever can change a provider's `url` could change it to their own server. The controller would then send the credential there. So each Secret that a person makes names its hosts:

```sh
kubectl -n loopstrata-system create secret generic login --from-file=client-id --from-file=client-secret --dry-run=client -o yaml \
  | kubectl annotate --local -f - loopstrata.org/hosts=auth.example.net -o yaml | kubectl create -f -
```

The annotation is a list of host names with commas between them, and no wildcards. It can't be changed later, and only someone who knows the value can make the Secret again with other hosts.

| A credential for | Names |
|---|---|
| A provider, or an Org's trace store | The host of its `url`, and of `tokenUrl` if it has one |
| A service that serves models | The same, and each model gateway that signs in to it. The controller copies the value there. For `anthropic`, which has no `url`: `api.anthropic.com` |
| A Tool's backend, a git repository or a bucket | Its host. For a Tool, also the tool gateway's |
| An EgressProfile | Each host of the rule that adds it |
| An Eval's test user | The identity provider's host |

- **The controller compares the hosts each time before it uses the value.** It does this also before it gives an address to [the reader](#reading-what-an-org-points-to) or a rule to Substrate.
- **If a host isn't named, or the annotation is missing,** it sends nothing. The condition that needs the Secret is `False` with the reason `HostNotAllowed`, and the message names the host. What's live at a gateway stays.
- **An address that's fixed in a driver's code needs an entry too,** if the driver or a gateway sends the credential there. The program checks each request in the same way, and has no exception.
- **The controller sets the annotation on the Secrets that it makes,** and changes it when the provider's address changes.

**The hosts are not enough alone.** Another project at the same host can belong to somebody else, and `config` names the project. So [the security owner approves each change of the Platform](ARCHITECTURE.md#what-a-platform-admin-cant-do-alone).

### Reading what an Org points to

A Tool's OpenAPI document, a git repository and a bucket are at addresses that an Org's team wrote. The team could write the address of another Org's Service, or of the platform's own.
So the controller does not open these addresses. A second process does, the **reader**.

```mermaid
flowchart LR
    ctl["controller<br/>all credentials"] -- "one address,<br/>and its credential if it has one" --> reader["reader<br/>no rights, no credential of its own"]
    reader -- "a document or files" --> ctl
    reader --> own["Services in the<br/>Org's namespace"]
    reader --> public["public addresses"]
    reader -. "refused" .-> other["other Orgs, the platform,<br/>the API server, ateapi"]
```

1. **The controller checks the name.** The same check runs in CI: [`address_error`](../src/schema/references.py). It accepts a Service in the Org's own namespace, or a public name over `https`. It refuses an IP
   address, a name of one label, and the names in the cluster that end in `svc`, `local`, `localhost` or `internal`. **Not refused yet:** a name of two labels over `https`, such as `orders.birch`.
   A pod's DNS search list can complete it to another Org's Service.
2. **The reader finds the IP address once, and connects to that one.** It looks up the full name only, without the cluster's search list. For a public name, it refuses a private, loopback or link-local address,
   and each address of the cluster. For a Service, it refuses an alias (`ExternalName`). DNS answers with a `CNAME` for an alias, so the reader asks DNS itself, and doesn't read `/etc/hosts`.
3. **The reader follows no redirect,** runs no git hook, and reads no submodule and no symbolic link. It sends a credential only to the host in the address. It stops at 10 seconds and 5 MiB for a document, and at
   the limits in [Settings](#settings) for a source.
4. **The reader keeps nothing** from one read to the next.
5. **A NetworkPolicy stops the rest.** The reader can reach DNS, the Orgs' namespaces and public addresses. Only the controller can call it. It has no service account token.

**The servers in an OpenAPI document get the same check.** The document can name another server than its own address. If one is refused, the Tool is not `OperationsFound`. The check covers the servers of the
document, of each path and of each operation, and each value that a server's variables may take. A server whose address can't be read, or has a variable that the server doesn't define, is refused too. A document with more than 64 addresses of servers isn't read.

**What's built:** the reader for OpenAPI documents and for [the tools of an MCP server](#the-tools-of-an-mcp-server), in [src/controller/reader/](../src/controller/reader/), and its program, `cmd/reader`. [deployment.yaml](../src/controller/deployment.yaml) runs it, with its NetworkPolicy.

| Part | Is |
|---|---|
| The question | The controller sends the address, the Org and the backend's names of the Tool's operations. No credential. `/openapi` is for a document, and `/mcp` for an MCP server |
| The answer | The operations of the question that the document has, with [the trimmed copy](#the-trimmed-copy), its hash and its server. Or a refusal and why, or "not read". A refusal names only the rule, an operation that the Tool named, and a header of a fixed list. "Not read" says nothing of what answered. For an MCP server, [only the names](#the-tools-of-an-mcp-server) |
| Addresses that a public name may not lead to | Each range that IANA's special-purpose registries say isn't globally reachable: private, loopback, link-local, multicast, documentation and others. Also IPv6 ranges that carry an IPv4 address, and the ranges of `--also-refuse`. Checked against the registries on 18 Dec 2026 |
| Addresses that a Service may not lead to | Loopback, link-local and multicast, and the metadata addresses of AWS, Alibaba Cloud and Oracle Cloud. Those were checked in their docs on 18 Dec 2026. Other clouds' metadata addresses aren't checked |
| Tested | With a name server and servers of the tests' own: each way in [Testing it](#testing-it) to reach another Org's Service, the API server, `ateapi` and a metadata address, in Go. The NetworkPolicy [was tried on a kind cluster](../tests/reader/README.md#results) on 18 Dec 2026: the reader's pod can't reach the API server, the node, a metadata address or a namespace that isn't an Org's |

**Not built yet:** documents and sources for a Knowledge. The question and the answer have no TLS and no proof of who asks. Only the NetworkPolicy keeps others out, and no credential crosses.

**The gateway connects to the backend itself,** so the reader's check can't protect that connection. The gateway's way into the cluster, such as a tunnel, must reach only the Services that published Tools name.
This is in [the driver contract](DRIVERS.md#what-a-driver-must-do). [agentgateway's driver](../.claude/skills/driver-agentgateway/SKILL.md) takes only a Service in the Org's own namespace as a Tool's backend.
It can't check what a public name resolves to, and it sends the backend the user's token. It doesn't refuse an `ExternalName` Service.

**What stays open:** a person who may create Services or EndpointSlices in an Org's namespace can point one at another Org's pods. Do not give Orgs' teams that right. Also, each business API must check the token's
issuer and audience.

#### The trimmed copy

A gateway needs the OpenAPI document of a Tool, not only the names of its operations. So the reader gives back a trimmed copy with the operations that it found. This is step 1 of [issue 84](https://github.com/sachiachar/loopstrata/issues/84).

| Part | Is |
|---|---|
| The copy | JSON that the reader writes again, never the bytes that it read. It has the operations that the controller asked for and the document has. It also has their path's parameters, one server and the components that they reference. It has the title and the version of `info`. Each operation loses its `servers`, `security` and `callbacks`: the gateway sets the server and the credential itself |
| The same document | Gives the same bytes, in JSON or in YAML, in any order of its keys. Numbers are written again in a short form: `1.50` becomes `1.5`, and `1e3` becomes `1000` |
| Its hash | The copy's sha256, in hex. The controller checks it against the copy |
| Its server | The address of the one server, with each variable's default. The reader checked it, as each server in the document. It has nothing of the query in the document's own address, which can be a token |

**Why the copy is safe to give back:** it has only the operations that the Tool names, and the components that they reference. Each operation is whole, except its servers, security and callbacks. So the copy can still hold descriptions, examples and `x-` extensions that the Org's team wrote. It goes only to the controller, and to [a ConfigMap](#keeping-the-copy) in the controller's namespace. A [Platform admin](ARCHITECTURE.md#three-admins) can read it there. So could [`agent-proxy`](AGENT-PROXY.md#rights), once it's built.

**The reader refuses a document that no gateway can serve safely.** The Tool's `OperationsFound` is then `False`:

| The document has | Reason | Why |
|---|---|---|
| A path item that is a `$ref`, also inside the document | `UnsafeDocument` | It could hold an operation that nothing checks |
| Two operations with an `operationId` that the Tool names | `UnsafeDocument` | Nobody could tell which one was approved. Two operations with an id that the Tool doesn't name are allowed: neither is copied. Only the exact key counts, as at a gateway: `operationid` is another key |
| More than one host, or more than one address with the variables' defaults, in the servers of the Tool's operations | `UnsafeDocument` | A gateway sends a Tool's calls to one server. An operation's own servers come first, then its path's, then the document's. A host is the scheme, the name and the port. Each value of a variable counts |
| A `$ref` that isn't to `#/components/…` of the same document, that leads to nothing, or that leads into a loop of `$ref`s | `UnsafeDocument` | The reader follows no reference to another document. It follows each JSON pointer to its end. It copies each component that the copy references, and each that those reference. The values of a discriminator's `mapping` count as references too |
| Where a parameter goes, a `$ref` that isn't to `#/components/parameters/<name>`, such as one to a part of a component | `UnsafeDocument` | The reader can then check each parameter that a gateway could reach |
| A header parameter named `Authorization`, `Cookie`, `Host` or `Forwarded`, one that starts with `X-Forwarded-`, or a hop-by-hop header. Also through a `$ref`, or beside one | `UnsafeDocument` | A model could set it. Hop-by-hop headers are `Connection`, `Keep-Alive`, `Proxy-Authenticate`, `Proxy-Authorization`, `Proxy-Connection`, `TE`, `Trailer`, `Transfer-Encoding` and `Upgrade`. Case doesn't matter. OpenAPI ignores the keys beside a `$ref`, but a gateway might not |
| A trimmed copy of more than 960 KiB | `TooLarge` | A ConfigMap holds 1 MiB at most. 64 KiB is left for its names and labels. The reader still reads documents of up to 5 MiB |

Only the operations that the Tool names are checked for the `$ref` and header rules. If a document breaks more than one rule, the refusal names the first in the order of the table. The two rules for parameters are checked together, one parameter after the other. The message names the rule, and the operation if one breaks it. For a header, it names the header of the list. For each header that starts with `X-Forwarded-`, it says `x-forwarded-*`. So a refusal never repeats a name that the document wrote, and "not read" says nothing of what answered.

**Who uses the copy:** [the gateways' loop](#what-the-gateways-loop-does-now) gives it to the driver. Its lists show each time which copies are there, but it reads each one only once, since a copy never changes. agentgateway's driver takes out what isn't approved, and gives the rest to [a small gateway](../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools). It refuses what agentgateway can't load, such as OpenAPI 3.1. **Not tried:** a copy that the reader made, at a real gateway. The reader's new answer hasn't been tried on a kind cluster.

**Tested** in Go: each rule with a document that must be refused, and one close to it that must not. For headers, also through a long chain of `$ref`s, beside a `$ref`, and through a pointer to a part of a component. Also the order of the refusals, the copy itself, its bytes from JSON and from YAML, and the limit. **Known limits:** a `$ref` in an example value counts as a `$ref` too. The reader decodes the operations and the components that it copies before it checks the size. A large document thus takes more of the reader's memory.

#### The tools of an MCP server

The reader can ask an MCP server which tools it offers. [The Tool's loop](#tool) uses this for each Tool with an `mcp` backend.

```mermaid
flowchart TD
    check["check the address,<br/>find one IP address"] --> new["tools/list,<br/>form of 2026-07-28"]
    new -- "a list" --> pages["the other pages"]
    new -- "an error that isn't<br/>of the new form" --> init["initialize, and the<br/>notification"]
    init --> old["tools/list,<br/>old form"]
    old --> pages
    pages --> found["only names that<br/>were asked for"]
```

| Part | Is |
|---|---|
| The protocol | Streamable HTTP, in the version 2026-07-28 and in 2025-11-25, 2025-06-18 and 2025-03-26. The new form needs one request. The old one starts with `initialize`, and can have a session. The reader tries the new form first, and falls back [as the specification says](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http#backward-compatibility). Read there on 26 Dec 2026 |
| The address | Has the same rules as a document's. All requests of a read go to the one IP address that was checked. The reader follows no redirect, uses no proxy and sends no credential |
| The limits | 10 seconds, 5 MiB and 64 pages for the whole read, not for each request. An MCP server's list takes one of the reader's [five places](#settings), as a document does |
| The answer | Only the names that the Tool asked for and the server offers. No description, no schema and no error message of the server goes further. The controller checks that each name was asked for |
| Refused | An address, as for a document. Also a server that offers two tools with a name that the Tool asked for (`UnsafeDocument`): nobody could tell which one was approved |
| "Not read" | All else, such as a redirect, pages without an end, or an answer to another request. The reason is `NoAnswer` |
| A request from the server | The reader doesn't answer it. It waits for its own answer until the time is up |
| A session | The reader ends it, also after a fault. It waits 1 second at most for that |

**Known limits:**
- **A server that wants a sign-in before it lists its tools can't be read.** The reader has no credential.
- A server can show other tools to a signed-in user than to the reader.
- The list says nothing of what a tool does. A server can change that behind the same name.
- In version 2025-11-25, a server may end a stream early and have the client come back for the answer. The reader doesn't come back. The transport of version 2024-11-05 (HTTP with SSE) isn't supported.

**Tested** in Go, with stand-in servers of each version, with JSON and with events, and with one page and three. Also each limit, each refusal, and what counts as "not read". On 26 Dec 2026, it also ran [on a cluster](../tests/two-customers/README.md#results), with a stand-in server of each form. **Not tried:** an MCP server that somebody else wrote.

##### Keeping the copy

**The controller checks the copy again.** The reader opens what an Org's team wrote, so it's the part that's most open to attack. Somebody who takes it over can answer anything, with a hash that fits. So the controller applies the same rules to the copy, and must get the same bytes back. It also checks the server's address by its name, as CI does. If the copy fails, or there's none, the Tool gets `NoAnswer`.

**What this can't find:** a copy that keeps to the rules, but isn't what the Org's document says. Only the reader saw that document. [The approval of the server, and of each operation's method and path](#tool), limits this: a call can't go elsewhere than the security owner approved. But the other parts of a copy could still be false, such as a parameter. And a copy that's false when the policy is accepted is what gets approved.

**The Tool loop keeps it in a ConfigMap,** `openapi-<uid>-<hash>`, in the controller's namespace. An Org's team can't write there.

| Part | Is |
|---|---|
| Its name | Has the Tool's uid and the copy's whole hash. So two Tools never share one, and a changed document gets a new one |
| Its data | The key `openapi.json`. The ConfigMap is `immutable`: Kubernetes refuses a change of its data |
| Its labels | [The owner mark](#the-owner-mark), with the Tool's uid, `loopstrata.org/org` with the Org's name, and `loopstrata.org/document: openapi-1`. The controller doesn't use or delete one with another mark, or none. A copy without the Org's name is made again |
| Its annotation `loopstrata.org/present` | A number, on the present copy. If two have one, the higher number is the present copy. So one write is enough to change it. A copy without it is only there for a gateway |
| When it's written | Before the status. So each operation that a read adds to `status.found` has a copy behind it |

| When | Then |
|---|---|
| The document changes | The new copy is kept, and is the present one. An old copy that no gateway uses is deleted |
| A gateway may still use an old copy: a `live-…` record names its hash, as live or as being deployed | The copy stays, and counts for nothing else. It's deleted when the document is read again after that, within about 10 minutes |
| The document is again as it was before | Its copy is the present one again |
| The document can't be read later, and the Tool's spec is the same | The copy stays, as `status.found` does |
| `status.found` becomes empty, such as after a refusal. Or the backend isn't `openapi` any more | No copy is the present one. Each is deleted, once no gateway uses it |
| Somebody deletes the copy | [Nobody gets the Tool's operations](#tool). The loop makes it again when it next reads the document, within about 10 minutes |
| The controller stops between two of these steps | Two copies can stay until the document is read again. The one with the higher number counts |
| The Tool is deleted | [Its copies are deleted](#deleting-and-cleaning-up) once no gateway uses them, and then the Tool goes. If a person removed its finalizer, that can take about 10 minutes, and needs a Platform. A Tool that's made again under the same name has another uid, and gets nothing of the first one's |

**Tested** on a real API server, with a stand-in for the reader:
- each row of the second table, but not a change to a `knowledge` backend, nor a cluster without a Platform;
- a copy of almost 960 KiB, and a ConfigMap with another mark;
- a controller that's killed after each write, and an API server that takes no copy.

The check itself is tested in Go. Each copy that the reader's tests make passes it. Copies with one fault each don't.

### Network and logs

- **The controller listens for health checks and metrics only.** A NetworkPolicy closes the rest. Metrics need [a token with the right to read them](#who-may-read-the-metrics), since they name Orgs and Agents.
- **The controller connects only to** the API server, the Platform's providers, `ateapi`, `agent-proxy` and the reader.
- **No answer from a provider is logged whole.** A log has the resource, the step and the kind of error.

### Before an upgrade

A new version accepts resources that this one refuses. An AccessPolicy that was refused for months would then come into force without a new review. So **before each upgrade, list the resources with the reason
`NotInThisVersion`, and review or remove each one.**

## When something is down

| Down | Goes on | Status says |
|---|---|---|
| The controller | Agents, rights, Holds at the proxy | Nothing new: conditions are as it left them |
| The Kubernetes API | Nothing after 30 seconds: `agent-proxy` refuses, since it can't see a new Hold | Nothing new |
| The reader | Agents, with the Tools and documents found before | Tools aren't `OperationsFound`, with `NoAnswer`, and new Knowledges wait at `Ingested` |
| `agent-proxy` | No user reaches an agent. Evals are `Errored` | Holds not `InForce`. **The controller still suspends what they hold** |
| Substrate's router | The same. When one replica of it is replaced, [long requests are cut](AGENT-PROXY.md#replacing-it) | Agents as they were, and Evals `Errored` |
| The identity broker | Nothing that calls a model or a tool. Messages still arrive, and the agent can say that it can't answer | Platform not `Reachable` |
| One replica of the broker, suddenly | New calls, at the other replica. Calls through the dead one [can hang without an error](IDENTITY-BROKER.md#when-a-replica-ends) | Nothing |
| Identity provider | Agents, as long as the tokens that the broker keeps are valid, and [for an hour at most](AGENT-PROXY.md#keys-and-their-rotation). A replica of `agent-proxy` that starts meanwhile has no keys, and refuses | Platform not `Reachable`. New Agents wait at `IdentityReady`; those that have a client keep it true |
| A gateway | Nothing that uses it | Platform not `Reachable` |
| A gateway's deploys | The live configuration | Platform not `GatewaysDeployed`; policies not `Published` |
| `ateapi` | Sandboxes that run, with the egress policy that they have | Agents' `RevisionReady` unchanged, with a message. If something was taken away: `EgressNotApplied`. **A Hold refuses, but isn't `Stopped`** |
| Knowledge base | Agents, without its answers | Knowledge not `DatasetReady` |
| A source of documents | The documents ingested before | Knowledge not `Ingested` |
| Trace store | Agents | That Org not `TracesReady`, [up to 10 minutes later](#the-key-for-traces) |
| The audit service, or its bucket | Agents of Orgs without an `audit`. The others are refused | Those Orgs not `AuditReady` |

Every retry waits longer than the last, from 1 second up to 5 minutes, with some chance in it so they don't all come at once. The Platform's loop waits 1 minute at most. Otherwise, one provider that's down would hide for longer what happens to the others.

## Operating it

### What to watch

Status is for the people who wrote a resource. Metrics are for the Platform admins, over all resources.

| Metric | Says | Alert when |
|---|---|---|
| Leader | Which replica works | There's none for 2 minutes |
| Conditions, by kind, Org, name and condition | How many aren't `True` | The Platform's `Reachable` or `GatewaysDeployed` is `False` for 15 minutes |
| A Hold that isn't `Stopped` | An emergency stop that doesn't work | It's older than 1 minute |
| How late each loop is, for the resource for which it's latest | A loop that's stuck, or that fails again and again | It's more than 10 minutes |
| How long work waits, by kind of work and Org | Too few places | A crashed sandbox waits for more than 1 minute |
| Cold start, deploy and Eval times | What the defaults in [Settings](#settings) should be | — |
| The identity broker: calls refused by reason, calls under way, time added to a call | A fault that hits all agents | No replica answers, or refusals without a proof rise |
| Sandboxes that don't answer `/healthz`, by Agent | An agent that hangs | One doesn't answer for 2 minutes |
| Sandboxes with an older egress policy (`EgressNotApplied`) | A right that was taken away, and still works | There's one for 1 minute |
| Names in `replacing` (`ConnectionsOpen`) | Connections that can still be open to what was taken away | There's one for 20 minutes |
| `NotOurs` | A name that was used before, or somebody else's object | There's one |
| An AccessPolicy that isn't `Enforceable` | The version before is in force, with rights that the new one removes | For 10 minutes |
| `DeployFailed`, `NewOwner`, `NotApproved` | A change that's left out, and waits for a person | There's one for 10 minutes |
| A hash at a gateway that the controller doesn't know | Someone else deployed | There's one |

controller-runtime has metrics for its queues and errors. The others are ours to write. **These are built:**

| Metric | Name |
|---|---|
| Leader | `leader_election_master_status`, from controller-runtime |
| Conditions that aren't `True`, with their status and reason. So an alert on a reason, such as `NotOurs`, needs no metric of its own | `loopstrata_controller_condition_not_true` |
| The age of each Hold that isn't `Stopped`. **No loop for Holds exists yet, so each Hold is here** | `loopstrata_controller_hold_not_stopped_seconds` |
| How late each loop is. A run that fails, or doesn't end, makes the loop late from then on | `loopstrata_controller_loop_late_seconds` |
| The identity broker's | [In the broker itself](IDENTITY-BROKER.md#metrics) |

- **Only the leader has the three metrics of its own.** So nothing is counted twice. Without a leader, they're missing.
- **A resource that no loop has judged has no conditions,** so it isn't in the metrics.
- A condition's message isn't there: it's for people, and changes often.
- Nothing collects the metrics yet, and no alert exists: [the hosted platform](https://github.com/sachiachar/loopstrata-platform/issues/21) has to add them.
- **Not built:** the other rows of the first table.

#### Events

An Event is a short note on a resource. `kubectl describe` shows it. Kubernetes deletes it after a while, by default after an hour. The controller writes these on an Agent:

| Reason | When |
|---|---|
| `ReleaseStarted` | A new version starts |
| `VersionSwitched` | Another version serves now |
| `SandboxReplaced` | A sandbox stopped, or its agent didn't answer: a warning. Or it could still have [a connection to what was taken away](#connections-that-stay-open), or the platform's part changed |

- **A retry makes no new Event.** They follow from what changed in the Agent's status, once that is written.
- **An Event can be lost,** such as when the controller stops just after it wrote the status. The status is what counts.
- The controller may only create Events in an Org's namespace. It can't change or delete one there.

#### The log of changes

**A log line for each change at a provider** says what changed, for which resource and generation. The drivers for Keycloak, Substrate and agentgateway write it. The others only read.

| Message | Means |
|---|---|
| `changed a provider` | The provider did what was asked. `change` says what, such as `make realm acme` |
| `perhaps changed a provider: it gave no clear answer` | The answer was lost, or was a fault. The next try can find the change done, and then writes no line |

- A request that was refused changed nothing, so it has no line here. The status says why.
- The line has no secret, and nothing of a provider's answer but an id.
- What the controller writes for itself in the cluster, such as its records, isn't in this log.
- **Keep these logs:** they're the record of what the controller did with its rights. Nothing keeps them yet.

#### To find a fault in a driver

Each line of a run has the same `reconcileID`, and also the loop (`controller`), the resource and its `generation`. Find one line about the fault, then search for its `reconcileID`. That shows the whole run in order.

| Message | Means | Shown |
|---|---|---|
| `a driver's step failed` | What a loop asked of a driver wasn't done. `step` says what, `reason` and `message` say why, and `again` says if the controller tries again by itself | Always |
| `a driver crashed` | A fault in the driver's code. `stack` says where | Always |
| `a driver did its step` | The step went well | With `--debug` |
| `a driver's step isn't ready yet` | The step waits for something, such as new pods. Nothing failed | With `--debug` |
| `called a provider` | One call to a product, or to the API server for a driver. `call` says which, and `answer` is its status or code | With `--debug` |
| `the run ended well` | `again` says when the loop runs again by itself | With `--debug` |

- `took` is the time. So these lines also show what is slow.
- **A call with an answer such as 404 can be normal:** a driver looks before it makes something. Look at the step to see if it failed.
- **No line has a secret,** the content of an object, or a product's own words. An error that isn't the driver's own has no text in the log.
- **`--debug` shows one level more, and no other can be chosen.** At higher levels, the Kubernetes client logs whole objects, Secrets too.
- `--debug` writes many lines. Use it to find a fault, and then take it out.
- These lines are in the controller's own log. The controller sends no OpenTelemetry traces.

#### Who may read the metrics

`/metrics` is at `--metrics-address`, over TLS, on each replica. A reader needs all of these:

| It needs | Why |
|---|---|
| A namespace with the label `loopstrata.org/collects-metrics: "true"` | [The NetworkPolicy](../src/controller/deployment.yaml) lets in no other pod |
| A token of its service account for the audience `loopstrata-controller` | A token for the API server isn't taken. The controller signs its own certificate, so a reader can't check who answers. Whoever answered instead would get a token that's of no use elsewhere |
| The ClusterRole `loopstrata-metrics-reader`, bound to that account | It's the right to `get` `/loopstrata/metrics`, a name for this right only. The usual right, on `/metrics`, would open the API server's own metrics too |

The controller asks the API server about the token and the right each time. If the API server doesn't answer, nobody gets the metrics. An alert on missing metrics shows that.

### Upgrading it

1. List the resources that this version refuses, and [review them](#before-an-upgrade).
2. A cluster admin installs the admission policies and the CRDs.
3. A Platform admin replaces the reader, then the controller.

| Rule | So that |
|---|---|
| **A replica stops work before it gives up the Lease** | Two versions don't work at the same time. [One case is left](#when-two-replicas-can-overlap) |
| **Each record in a ConfigMap has the number of its format.** A version reads its own format and the one before it | The new version can continue what the old one began |
| **A new format takes two versions:** the first can read it, the second writes it | Going back one version always works |
| **A version that finds a format it doesn't know stops.** It changes nothing, and says so | An old version doesn't damage a new one's records |
| **Within `v1alpha1`, CRDs only get new optional fields** | An old version can still read every resource |

Agents continue to answer during an upgrade. A step that was under way continues as [after a crash](#releasing). **To go back,** install the version before. Do not go back more than one version.

#### When two replicas can overlap

A replica that's paused, for example with its node, can't see that its Lease has expired. When it goes on, it can end a call that it began, while the new leader already works.
No Lease can prevent this. So each step can be done twice, each write says which version it read, and the owner mark is read just before a change.

The time that a pod has to stop must be longer than one run of a loop, which ends after 1 minute. A pod that's killed doesn't give up its Lease. The other replica then waits for 15 seconds, until the Lease expires.

### Backup and restore

- **Back up** the cluster's resources with their status, and the controller's namespace with its Secrets. Git has what's wanted, but not which revisions passed.
- **After a restore, each resource has a new uid.** A person must confirm [each Org's place](#the-owner-mark) again. The admission policies let only the controller write status, so a cluster admin must remove them
  for that time, and install them again before the controller starts.
- **Without status,** each agent is released again, and doesn't answer until its Evals pass.

A restore isn't tested.

### How much it's designed for

| | In one cluster |
|---|---|
| Orgs | 50 |
| Agents | 500 |
| Sandboxes | 1,000 |
| Tools and Knowledges | 500 |

These are goals, and not measurements. Test them before version 1 is called stable. The work that grows the most is the list of sandboxes, one for each Org every 15 seconds. More than this needs a second cluster.

## With Argo CD

- **An Org comes first.** Its namespace doesn't exist until the controller makes it, so what's inside can't be applied before.
- **An AccessPolicy comes after its Agents and Tools.** A name that's missing when a version is accepted [gets nothing](#accesspolicy) until the policy changes. Use these sync waves:

  | Wave | Kinds |
  |---|---|
  | -2 | Platform, Models, EgressProfiles |
  | -1 | Orgs |
  | 0 | Agents and Tools |
  | 1 | AccessPolicies |

  The loop asks the API server for the names, and not its copy in memory. So an Agent or a Tool that a wave before applied is recorded, also while that copy is a moment old.
  A new or changed name still needs a change of the policy's spec, also with Argo CD.
- **Knowledges, Memories, Evals and Loops have no wave yet.** A Knowledge's, an Eval's and a Loop's `Ready` depend on what the policy grants. Nobody checked whether a Memory's does too.
  So in wave 0 with a health check, one that the same commit grants would stop wave 1 for good. They could go in a wave after the policy, or get no health check.
  **This isn't settled: a maintainer must decide.** Their loops aren't built yet.
- **Waves wait for health,** so Argo CD needs a health check for each kind of ours, except Agent and Tool. `Ready` true is healthy, `Unknown` is progressing, `False` is degraded, and a status for an older
  generation is progressing. It's installed with the controller. **It isn't written yet.**
- **An Org's health can't come from its `Ready` yet.** Today the `Ready` of an Org with an `audit` stays `Unknown`, since nothing judges its `AuditReady` yet.
  A health check that waits for it keeps wave -1 progressing for ever, and the later waves never start. Until then, it could use `NamespaceReady`. This isn't settled.
- **Agents and Tools get no health check,** so a wave never waits for them. A Tool is `Ready` only once the policy approves it, and an Agent only once it's granted. With a health check, wave 1 would never start.
  A default sync applies the objects that are in sync too. So a broken Tool would also stop each later change of the policy, also one that takes a right away.
- **So Argo CD shows no health for Agents and Tools.** People see their `Ready` condition, the console and the alerts instead.
  An Agent can fail while it serves, such as when its newest revision failed. Its `Ready` says so, and Argo CD doesn't.
- **For each other kind, a wave waits.** An object that's degraded fails the sync, and one that's progressing makes it wait. By default, Argo CD has no limit on that wait.
- **So an earlier wave can stop a change of the policy too.** A degraded Platform, Org, Model or EgressProfile fails each sync before wave 1. An example is a Model whose service answers with 500.
  That also stops a change that takes a right away. The gateways and `agent-proxy` read only `policy-<org>`, so the old rights stay.
  One that's progressing delays the change, such as the Platform while a gateway deploys. **This isn't settled: a maintainer must decide.**
- **What this says of Argo CD was read in its code, v3.6.7,** and not tried on a cluster. A wave waits until each object applied in it is healthy, or has no health check. Waves order the objects of one Application only.
  The demo uses 3.5.3 ([compatibility](COMPATIBILITY.md)). Nobody read that version's code for this.
- **The Tools that Knowledges publish** and Holds aren't in git. Argo CD leaves them alone, since it didn't create them.

## Several clusters

Version 1 works in one cluster. **A second cluster is a second installation:** its own Platform, controller, `agent-proxy` and Substrate, and its own folder in git. No controller manages
another cluster, so a failure stays in one. **A cluster can have many Orgs, and an Org is in one cluster only.**

```mermaid
flowchart TB
    git["git: a folder for each cluster"]
    subgraph eu["region eu"]
        eu1["cluster eu-1<br/>Orgs acme, birch"]
        eu2["cluster eu-2<br/>Org cedar"]
    end
    subgraph us["region us"]
        us1["cluster us-1<br/>Org dogwood"]
    end
    git -- "Argo CD" --> eu1
    git -- "Argo CD" --> eu2
    git -- "Argo CD" --> us1
```

Two rules keep installations apart. **Nothing checks the first,** so whoever runs the platform must keep it. [The owner mark](#the-owner-mark) checks the second:

1. **One controller for each gateway configuration.** A controller takes a hash it doesn't know for someone else's deploy, and [deploys its own again](#gateways). Two that share a
   configuration would replace each other's without end, and agents would lose their rights and get them back each time.
2. **One cluster for each Org,** and no two Orgs of the same name where clusters share a provider. An Org's place there, and its agents' clients (`agent-<org>--<agent>-<part of the uid>`), are named
   after the Org and not the cluster. The second Org has another uid, so its controller refuses the place, and the first one's stays as it is.

| Shared between clusters | With each Org in one cluster |
|---|---|
| Identity provider, knowledge base | May be shared |
| A gateway product | May be shared, with a configuration for each cluster |
| A gateway configuration | Never |
| Holds | Not shared, and not in git: create one in the Org's own cluster |

**Not designed:**
- **Sending a user to their Org's cluster.** Each cluster's `agent-proxy` has its own host, so for now the address says which.
- **Moving an Org,** which is [on the roadmap](../ROADMAP.md) for later. Deleting it removes [its place at each provider](DATA-MODEL.md#changes-and-deletion). If the clusters share that provider,
  the Org's users there go too. So don't move one between such clusters yet.
- **A standby cluster, or one Org in several at once.** Limits and budgets might then be counted once for each cluster, a Hold would be needed in every one, and each would run its own Evals.

**What others do.** Read on 14 Dec 2026 and not run: nothing that manages several clusters was found in kagent 1.1.0-beta1 or AX.
- kagent asks for [a different authority for each cluster](https://github.com/kagent-dev/kagent/blob/v1.1.0-beta1/docs/architecture/oidc-proxy-authentication.md) whose identities share storage.
- AX's [`ax promote`](https://github.com/google/ax/blob/main/docs/local_installer.md) copies a task to another cluster, without its sandbox's state or its Secrets.
- Substrate says that several clusters on one installation ["may be possible, but not currently supported"](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/security/security.md).
  [A proposal](https://github.com/agent-substrate/substrate/issues/2616) would let a suspended sandbox resume in another cluster. Its author found that this fails between Intel and AMD
  machines. Version 1 doesn't need it: a `service` starts cold.

## Loopholes closed

A review on 15 Dec 2026 found these. Each fix is in the section linked. **Only nine loops and parts of some drivers are built, so most aren't in force. The checks for 1 and 13 run in CI and the console, and the policies for 6 and 7 are in [policies/](../policies/). The questions in [To try first](#to-try-first) can still change the rest.**

| # | Loophole | Fix |
|---|---|---|
| 1 | A `service` agent could be granted what no role may use, and call it with its own token | [Refused](#agent), with `NoRole` |
| 2 | A knowledge search could reach another Org's datasets | [A search service](#knowledge) that fixes the dataset, needed in version 1 |
| 3 | A trace key that can read shows an agent every trace of its Org | [The key only writes, or the address accepts new traces only](#the-key-for-traces). The driver tries both |
| 4 | A grant followed a name, so a new object with that name got it | [The accepted policy records uids](#accesspolicy) |
| 5 | A Tool's owner could send users' calls to a new host | [The security owner approves](#tool) the host |
| 6 | Nothing made sure that only Argo CD writes our kinds | [An admission policy](#what-the-admission-policies-refuse), written and tested |
| 7 | A held team could delete another's Hold on its agent | [An admission policy](#what-the-admission-policies-refuse), written and tested |
| 8 | The team that the gate checks controls the gate | [Said plainly](#eval), with attacks in an Eval of their own. A required gate is a proposal |
| 9 | Grants, fallback models, new documents and going back reached users without Evals | Evals [after a grant](#agent), [on fallback models](#running-cases), [after ingestion](#knowledge); [going back](#releasing) says more |
| 10 | Nothing checked that an Eval's user is a test user | [A mark](#eval), or the Eval isn't `Granted` |
| 11 | One Org's change could stop every Org's deploy, removed rights too | [Deploy without it](#gateways), and never leave removals out |
| 12 | A Platform admin could give egress, or move an Org's data, alone | [The security owner approves](#org) `use`, `traces` and `defaultEgress` |
| 13 | An `internal` profile could reach another Org's Services | [Checked](#egressprofile) against the agent's Org |
| 14 | A refused AccessPolicy kept removed rights, with no alert | [An alert](#what-to-watch) |
| 15 | Tokens: one Org's user, or an agent itself, could reach another agent | [The proxy checks the Org](#what-it-needs-from-agent-proxy), and [exchanges are limited](#agent) |

## Settings

Set at installation. Everything else is in the resources.

| Setting | Default |
|---|---|
| The controller's namespace, `--namespace`. [The admission policies](#what-the-admission-policies-refuse) expect the default | `loopstrata-system` |
| Where the controller answers health checks, `--health-address` | `:8081` |
| Where it answers [`/metrics`](#who-may-read-the-metrics), `--metrics-address`. Empty for nowhere | `:9090` |
| More lines in the log, `--debug`: [each call, each step and each run](#to-find-a-fault-in-a-driver) | Off |
| The reader's address, `--reader` | `http://reader.loopstrata-system.svc.cluster.local:8080` |
| More ranges that a public name may not lead to, the reader's `--also-refuse`: the API server's public address, the nodes' public addresses, and the cluster's other ranges that aren't private. `none` if there are none. The `except` lists of [the reader's NetworkPolicy](../src/controller/deployment.yaml) must have the same ranges | None: required. The reader doesn't start without it |
| Where the reader answers the controller, the reader's `--address` | `:8080` |
| The file with the reader's name servers, the reader's `--resolv-conf`. Its search list isn't used | `/etc/resolv.conf` |
| The host at which people reach `agent-proxy`, `--agent-proxy`. `status.endpoint` has it | None: required |
| The longest request, `--longest-request`. `agent-proxy` ends one after this time, and step 8 waits for it. Substrate's `--route-timeout` must be longer. With Substrate 1.1.0, [more than 5 minutes isn't possible](AGENT-PROXY.md#streaming-and-time), and the controller doesn't start with more | 5 min |
| How long a sandbox may take to start. No flag sets it yet | 120 s |
| How long [a connection may stay open](#connections-that-stay-open) after its host or credential was taken away. It must be longer than the longest request, a start and [the 15 seconds](#the-old-policy-lasts-a-little-longer) together | 15 min |
| The identity broker's address, `--identity-broker`. It must be `https` | None: required |
| The identity broker's public key, for `agent-proxy` | None: required |
| The identity broker's replicas | 2, on different nodes |
| The identity broker's limits | [Its own](IDENTITY-BROKER.md#limits) |
| Sandboxes started at once, [for all Orgs](#who-goes-first). No flag sets it yet | 10 |
| Evals run at once, for all Orgs | 4 |
| Documents and sources read at once, for all Orgs, in each of the reader's replicas. [deployment.yaml](../src/controller/deployment.yaml) runs 2, so 10 in all | 5 |
| How much the reader takes from one source | 1 GiB, 10,000 files, 10 min |
| Private address ranges that a public name may lead to, such as a git server on the company's network | None |

The defaults are guesses until they're measured.

## Testing it

| Level | What |
|---|---|
| **Shared cases** | The Go checks give the same findings as the Python ones. **Built,** with random changes too |
| **Loops** | A real API server (envtest, which [the schema's tests](../tests/schema/test_apiserver.py) use already) with fake drivers that can be slow, fail, or lose an answer. **Built** for Platform, Org, Model, EgressProfile, Tool and the gateways, also [all together](../src/controller/README.md#see-it-work) |
| **Crashes** | The controller is stopped after every step of the release table. The same for a roll, [a replacement](#connections-that-stay-open), a deploy and a deletion. The end must be the same. **Built** for the set-up of an Org, for a gateway's deploy and for a release: it's stopped after each write |
| **Switches** | One replica of the proxy sees a switch late. No request is cut off, for a release and for a roll of an agent with one replica |
| **Turns** | One Org releases 50 agents. Another Org's crashed sandbox is replaced within 1 minute of its cold start |
| **Clean-up** | Nothing is left at any provider after an Org is deleted, and nothing that's in use is removed. An Org with a customer's Service in its namespace stays |
| **Versions** | Upgrade, and go back one version, in the middle of a release and of a deploy. No agent is released again |
| **Size** | [The numbers](#how-much-its-designed-for), with fake drivers |
| **The simulator** | Its scenarios run on both, and must end in the same conditions, or the console shows something false. Compared by hand for the kinds of step 2: [the differences](../src/controller/README.md#where-the-simulator-differs) |
| **Refusals** | Everything in [What version 1 covers](#what-version-1-covers), and a namespace, Secret, Tool or ConfigMap it didn't make |
| **Owner marks** | An Org, and an Agent, is deleted and made again under the same name. It gets nothing of the first one's: no user, no document, no client, no grant |
| **Grants and owners** | An Agent or a Tool made after its grant, or made again, gets nothing until the policy changes. A Tool's new host isn't published until it's approved |
| **Deploys that fail** | One Org's change makes a deploy fail. The others' changes go live, and its removed rights go too. **Built,** with a stand-in for the gateway |
| **Holds** | The held team can't delete a Hold. The person in `by` and a security owner can. A sandbox that wakes just after it was suspended is suspended again, and `Stopped` isn't true before. With a Hold, an Eval by `cron` waits and the candidate's Evals run |
| **The identity broker** | Two users ask one `service` at the same time: each call carries the right user. An id from another sandbox, an expired one and none are refused. So is a call without Substrate's proof, or of an agent on Hold. An Eval's call from the candidate passes a Hold on the Agent, and not one on the Org. An Eval's call from the revision that serves passes neither. A gateway dies during a call: the broker ends the call [when its id expires](IDENTITY-BROKER.md#limits) at the latest. The sandbox holds no token: not in its environment, its requests, its files or its snapshot |
| **The audit record** | A `service` that sends no traces still has each of its calls in the record. With the service stopped, requests and calls are refused. A reader without the role, or without a reason, sees nothing, and neither does a Platform admin |
| **Tokens** | A user's token from another Org, and an agent's own token, are refused by `agent-proxy`. An agent can't exchange a token for another agent's audience |
| **The reader** | It can't reach another Org's Service, the API server, `ateapi` or a metadata address: by name, by alias, by redirect, by a server in a document, or by a name whose address changes. **Built,** in Go, without a cluster. Its NetworkPolicy [was tried on a kind cluster](../tests/reader/README.md#results), with IPv4 only |
| **Budgets** | An Eval leaves the agent's budget as it was. When the gateway can't count, calls are refused |
| **Secrets** | No credential leaves for a host that its Secret doesn't name: after a change of a `url`, a `tokenUrl`, a model gateway, a Tool's backend, a repository and an EgressProfile |
| **Rights taken away** | Each row of [the table](#when-a-right-is-taken-away), on a sandbox that runs. A stream is open to a host that's removed. New calls are refused within 15 seconds. If the controller, the API server and `ateapi` work, the stream is gone after 15 minutes at most. The same if the new sandboxes don't start, or a replica of the proxy doesn't answer. A sandbox crashes just after the change, and a candidate is made again: neither opens a connection to that host. The same when a Hold ends, and after a suspend. Each row of [the cases](#connections-that-stay-open) is tested too. No user's request is cut off if all goes well. A policy that only adds a host replaces nothing |
| **The proxy** | [Its own tests](AGENT-PROXY.md#testing-it). Above all: cut off from the API server, it refuses within 30 seconds, also on an open connection |
| **Drivers** | Each against its real product, above all for what it must refuse ([DRIVERS.md](DRIVERS.md#adding-one)) |

## The order to build it in

Each step ends with its tests passing. A step can't start until what's in the last column is settled. [To try first](#to-try-first) has the questions, and [Proposals](#proposals-to-settle) the proposals.

| Step | Build | Settle first |
|---|---|---|
| 1 | **Built.** Findings and shared cases, in Python. The same checks, the revision's hash and the summing up of conditions, in Go | Nothing |
| 2 | **2a, built:** Platform, Org, Model and EgressProfile, with owner marks, tested with fake drivers. **2b, in part:** the drivers for Keycloak and Substrate do what an Org needs. One [ran with a real Keycloak](../tests/keycloak/README.md#results), and the other [on a cluster](../tests/cluster/README.md#the-driver). They [ran together](../tests/two-customers/README.md#results) on 25 Dec 2026. The drivers for [model services](#model) say whether these answer. [Langfuse's](#the-key-for-traces) checks the Org's project and its key. It [ran with a real Langfuse](../tests/langfuse/README.md#results) | Questions: what else a client may do, where the owner mark goes. For Keycloak, [its skill](../.claude/skills/driver-keycloak/SKILL.md) has the answers for an Org |
| 3 | The reader, Tools, AccessPolicy and the gateways' loop. **In part:** the reader, the loops for [Tools](#tool) and [AccessPolicies](#accesspolicy), [the gateways' loop](#what-the-gateways-loop-does-now), and [agentgateway's driver](../.claude/skills/driver-agentgateway/SKILL.md), which renders, deploys and asks each copy which rules it uses. That driver was tested on an API server with stand-ins for agentgateway, and [on kind with agentgateway 1.8.1](../tests/agentgateway/README.md#results). There it also [ran with the loops](../tests/agentgateway/README.md#the-joint-run), for Models only. Later it ran [on LKE](../tests/two-customers/README.md#results), with OpenAPI Tools and the reader too | Questions: the tunnel, what a backend receives |
| 4 | Agents without Evals: start, switch, roll, crash, turns. **In part:** [the loop for a `service`](#what-is-built-of-an-agent): its account and routes, start, switch, roll, crash, and new sandboxes after a right is taken away. It [ran on a cluster](../tests/two-customers/README.md#results) with a test agent | Questions: streams at a gateway after a deploy, [the broker's encryption](IDENTITY-BROKER.md#test-first), [the proxy's](AGENT-PROXY.md#to-try-first). Proposals: the new names in the contract, and the sandboxes to replace. **The [identity broker](IDENTITY-BROKER.md) and `agent-proxy` must exist,** the proxy with at least what [the controller needs of it](#what-it-needs-from-agent-proxy) |
| 5 | [The audit record](ARCHITECTURE.md#the-audit-record): the service, and what the proxy and the broker send it | Question: conditional writes and locked objects in the bucket |
| 6 | Evals, and going back | Questions: a test user's mark in Keycloak, Evals on a fallback model. Proposal: the format of `golden.yaml` |
| 7 | Holds | Nothing more |
| 8 | Knowledge, with the search service that fixes the dataset | Proposals: the search's address, and a new dataset for another model. `embeddingModel` can wait |
| 9 | Deleting, metrics, upgrade and going back a version | Nothing more |
| 10 | Install from git alone on an empty cluster: [examples/acme/](../examples/acme/), and its agent answers. That agent's image and its test cases aren't in this repository yet. This step adds them | Nothing more |

### To try first

Each of these could change the design, and none needs the controller. Try them on a real cluster before step 2. [Scripts](../tests/cluster/README.md) make one, and try some of those that need only Substrate.

#### Answered

On 17 Dec 2026, on LKE with Kubernetes 1.37.4 and Substrate 1.0.1, with [a small test agent](../tests/broker/README.md). [The results](../tests/cluster/README.md#results) have the numbers.

| Question | Answer | So |
|---|---|---|
| Do Substrate's records of each sandbox arrive? | Yes, at an OpenTelemetry collector | Nothing changes |
| How long is a cold start? | Half within 0.52 s, in five starts of a small image that the nodes had already | Going back is quick enough with such an image. A large image, or a node without it, wasn't measured. An agent's own start comes on top |
| Does a new egress policy also close connections that are open to a host it removes? | No. New calls are refused, and open streams go on | The controller [replaces the sandboxes](#connections-that-stay-open) |
| Can an agent start from a warm snapshot that was made without a network? | Yes, and the network works after it. Half within 0.58 s | Agents go on starting cold, since it isn't faster. An agent that opens connections before it's ready wasn't tried |
| Does controller-runtime 0.25.3 build with Substrate's Go package? | Yes. On 17 Dec 2026 the driver also called Substrate [on a cluster](../tests/cluster/README.md#the-driver) | Pin Substrate. 1.1.0 asks for a pre-release of the Kubernetes libraries, and the build fails with it. So [go.mod](../src/controller/go.mod) keeps the release of these libraries, and it builds |
| [The identity broker's](IDENTITY-BROKER.md#test-first) proof, streams and load | Passed, with a test broker | The design stays |

On 17 Dec 2026, on kind, with agentgateway 1.8.1 and rules made by hand ([the results](../tests/agentgateway/README.md#results)):

| Question | Answer | So |
|---|---|---|
| Can the gateway report a hash in a header, and how long is a deploy? | Yes: a rule sets a header with a fixed value. All copies had six changes within 1.2 s | The driver adds a route for each Org that answers with the hash |
| How does the gateway show that each of its nodes has a configuration? | Each copy answers at its own address. Kubernetes' status showed no fault while one copy had old rules for 14 minutes | The driver asks each copy, and never the status |
| What does a gateway do with an open stream when a deploy takes its right away? | It goes on to its end. New calls are refused. How long a stream can last wasn't tried | The identity broker ends each call when its id expires |

On 21 Dec 2026, with Langfuse 4.101.0, by hand and without a licence ([the results](../tests/langfuse/README.md#results)):

| Question | Answer | So |
|---|---|---|
| Can a Langfuse project key read traces, or only write them? | It can read, unless it's made with the permissions `Application` | The driver tries it. It [refuses one that reads](#the-key-for-traces), unless the address accepts new traces only |
| Where can Langfuse keep an owner mark? | In the project's id, which is chosen when the project is made. In the code of 4.101.0, nothing changes it: read, not tried | The id must have the Org's uid |
| Can Langfuse make projects by API? | Only with a licence | Langfuse makes the project and a key at its start, from its settings. [Each Org has a store of its own](API.md#traces) |

On 30 Dec 2026, with Keycloak 26.8.4 on a test cluster, by hand ([Keycloak's skill](../.claude/skills/driver-keycloak/SKILL.md#a-test-users-sign-in)):

| Question | Answer | So |
|---|---|---|
| Can Keycloak sign in a test user with a password, for one audience? | Yes, through a client of its own. `agent-proxy`'s checks took the token | The driver makes a client for test users. An agent's client can't do this |

#### Still open

| Question | If not |
|---|---|
| Does the bucket refuse a second object under the same name, and can it lock objects? | Say in ARCHITECTURE.md what the audit record can't prove |
| What else does Keycloak allow a client with that credential? In a small test ([issue 54](https://github.com/sachiachar/loopstrata/issues/54)), it was refused each admin call that we tried. [The driver's test](../tests/keycloak/README.md#results) showed the same with the token of a user who has all rights over the realm | Limit it there. Only the broker has that credential, so this is a second line of defence |
| Where can RAGFlow keep [an owner mark](#the-owner-mark), and can an Org admin change it there? For a realm and an agent's client, [Keycloak's skill](../.claude/skills/driver-keycloak/SKILL.md#watch-out-for) has the answer | Part of the uid in the name |
| Does the egress gateway always stop using an old policy within 14 seconds? The code of 1.1.0 says so. On a cluster it was [6.9 seconds at most](../tests/cluster/README.md#what-a-suspend-ends), in five tries with a sandbox that was suspended and started again. One made again under the same name wasn't tried | [Wait longer](#the-old-policy-lasts-a-little-longer) before a start, or never use a name twice |
| Can the gateway count the calls of some users against another budget, and refuse when it can't count? | Evals spend the agent's budget: say so in API.md. Without a refusal, the driver doesn't have `budgets` |
| Can the gateway write [the decision log](DRIVERS.md#the-decision-log), with the policy's hash and the reason? | A part of our own in front of it writes the log |
| Can the gateway's tunnel be limited to the Services that Tools name? | A NetworkPolicy on the tunnel's pod |
| Can a group in Keycloak be [the mark](#eval), and can the driver read it? Keycloak's guide says that the role `manage-users` lets an Org admin change groups. We didn't try it | Test users can't be told from people: Evals are refused |
| How does a test user sign in, if the Org forbids passwords or uses two-factor sign-in? | Evals are refused for that Org |
| What does the tool gateway send to a backend: the user's token, and for which audience? | If it's the gateway's own audience, a backend can call the gateway as the user. Then a new backend host needs more than approval. agentgateway's driver sends the token for the gateway's own audience. So it takes only a Service in the Org's own namespace as a backend, until a token for the backend's own audience exists |
| When a tool acts as the agent, how does the gateway see which user asked, to check the role? | It can't check the role for those tools. Say so in API.md: the grant alone decides |
| Can the gateway send an Eval's calls to a fallback model when asked? | A fallback model is untested: say so in API.md |
| [The identity broker's](IDENTITY-BROKER.md#test-first) encryption, and its streams through the real gateways | Each has its own answer there |
| [What `agent-proxy` needs to know](AGENT-PROXY.md#to-try-first) of Substrate's router and Keycloak's tokens | The same |
| Can the controller [renew a knowledge base's token](#a-knowledge-base-and-the-model-gateway) for the model gateway, until the identity broker can serve a knowledge base? | Refuse `embeddingModel` for all of version 1 |

#### A knowledge base and the model gateway

The model gateway takes identity tokens. RAGFlow signs in to a model with a fixed key, and so does [WeKnora](DRIVERS.md#what-a-knowledge-base-leaves-to-its-driver). Until one of
these works, a Knowledge with an `embeddingModel` is refused, and the knowledge base uses its own. **The [identity broker](IDENTITY-BROKER.md) is the better answer.** Version 1 has it for sandboxes only. A
knowledge base needs more, as listed below.

```mermaid
flowchart LR
    kb["knowledge base"] -- "a key for the broker only" --> broker["identity broker"]
    broker -- "knowledge-base's own token" --> gw["model gateway"]
    broker -. "gets the token" .-> idp["identity provider"]
```

| | The identity broker: not designed for this yet | Renewing the token: possible in version 1 |
|---|---|---|
| **How** | The knowledge base calls the broker with a key that opens nothing else, and the broker adds the token | The controller gets a token as `knowledge-base`, and stores it as the model's key before the last one expires |
| **The knowledge base holds** | A key that works at the broker only | A short-lived token, in its database |
| **If the controller is down** | Nothing changes | Once the token expires, searches that need the model fail, and so does ingesting |
| **Works with** | Any product that lets a model's address be set | Only one whose API can replace the key. RAGFlow deletes the models that an update leaves out |

A search embeds its question, so the token must be valid for every search, and not only while documents are ingested.

What the broker needs for this, and the design doesn't have yet:
- **Another proof of the caller.** The knowledge base isn't in a sandbox, so Substrate can't vouch for it. A key that the controller makes, and a network policy that lets in the knowledge base only, may do.
- **Which Org is calling,** where Orgs share a knowledge base: the grant is in each Org's AccessPolicy. A key for each Org may do.
- **To be allowed by the product.** WeKnora refuses internal addresses that aren't in its `SSRF_WHITELIST`. RAGFlow isn't checked.

Read in RAGFlow 1.1.0 and WeKnora 0.9.1 on 14 Dec 2026. Nothing has been run.

## When version 1 is stable

Version 2 starts when all of these are true:

1. A platform team installs Loopstrata from git alone on an empty cluster. It adds customers, and their agents answer.
2. Every row of the release table has a test, and they pass 20 times in a row.
3. Every refusal has a test.
4. The controller is upgraded, and goes back one version, while agents answer. No request fails.
5. It has run for two weeks without a person correcting its state by hand. [The metrics](#what-to-watch) show it.
6. [The numbers it's designed for](#how-much-its-designed-for) are tested.

## Proposals to settle

These change a contract, so each starts as an [issue](../CONTRIBUTING.md). Until they're settled, [DRIVERS.md](DRIVERS.md#what-a-driver-must-do) says what it says today.

| Proposal | Why |
|---|---|
| **knowledge** gives the search's MCP address and its credential, the secret part apart, as **traces** does | The gateway needs both, and the contract doesn't say who serves the search. WeKnora can itself. RAGFlow needs a small service in front, [which fixes the dataset](DRIVERS.md#what-a-knowledge-base-leaves-to-its-driver) |
| **knowledge** builds a new dataset when the embedding model changes, and the old one answers until it's ready | Neither RAGFlow nor WeKnora changes the model of a dataset with documents in it |
| [The new names in the contract](AGENT-GUIDE.md#the-contract): the header, the reply's last turn, and how a `task` is started and read | The contract said what an agent must do, and not how |
| The format of `golden.yaml` and `redteam.yaml`, written down ([issue 40](https://github.com/sachiachar/loopstrata/issues/40)) | No document describes it, so nobody can write these files |
| Streaming to users: `/message:stream` in the contract, and a field in `card` | The contract has only `/message:send`, so [version 1 doesn't stream](AGENT-PROXY.md#streaming-and-time) to users |
| A field for the Evals that the security owner requires of an agent, which its team can't remove | Today the team that the gate checks can remove the gate |
