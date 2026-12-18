<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Changelog

What changed in each release, for people who use or follow Loopstrata. The newest release is first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## Unreleased

What is in `main`, and not in a release yet. Most entries are in [changes/](changes/README.md), a file for each pull request, until a release moves them here ([how](CONTRIBUTING.md#the-changelog)).

### Added

- A rule that every pull request adds an entry to this changelog.
- A part of the driver for Keycloak. It gives each Org a realm with the Org's roles, and leaves another's realm as it is. It was [tested with a real Keycloak](tests/keycloak/README.md#results), 26.8.3. Agents can't sign in with it yet.
- A rule that [every change starts from an issue](CONTRIBUTING.md#from-an-issue-to-a-release), a template for work, and [the plan of releases](ROADMAP.md#releases).
- A Model's `Available` now says whether its service answers, for the drivers `anthropic` and `openai-compatible`. The controller sends no key, so it doesn't say that the key works or that the model exists. The Secret for `anthropic` must name the host `api.anthropic.com`, and the command that the console shows does so.

### Changed

- The last build step and the first check for a stable version 1 now say what they must prove: Loopstrata installs from git on an empty cluster, and agents answer. They no longer name a demo that isn't in this repository.
- [The roadmap](ROADMAP.md) now says the goals of each release in plain words, and how to see that they're met. It uses the releases' numbers, and names no product.
- **Breaking:** Orgs whose tokens have different issuers can't share a gateway, or a code sandbox reached directly, that accepts only one issuer. Before, the checks missed this if an Org named the shared one in its own `use`. Give such an Org gateways of its own. With Keycloak, this holds for each Org.

### Fixed

- The 0.1.0 section below now says the same about sign-in as the release notes: it will probably start with Keycloak, not Casdoor.

## 0.1.0 (17 December 2026)

The first release. It has the API, its checks, a console over a simulated platform, and the first part of the controller.

**No agent runs on it yet.** Only one driver is begun, and it does a small part of its work. Don't use it in production. Version 1 of the [roadmap](ROADMAP.md) will be the first that runs agents.

### Added

**The API**
- Twelve kinds in the group `loopstrata.org/v1alpha1`: Platform, Org, Model, EgressProfile, AccessPolicy, Tool, Knowledge, Memory, Agent, Eval, Loop and Hold. [REFERENCE.md](docs/REFERENCE.md) has every field and rule.
- The [CRDs](crds/), to install the kinds in a Kubernetes cluster.
- Checks that resources are valid and fit together. They refuse addresses outside the Org, hosts that aren't full names, and the platform's reserved names.
- Budgets in tokens or in money, with prices, a currency and a warning.
- Two sets of examples: [acme](examples/acme/), with only what version 1 of the roadmap accepts, and [demo](examples/demo/), with what comes later.

**Drivers: descriptions, and a part of the first one**
- [The driver contract](docs/DRIVERS.md), so that another vendor's product can plug in.
- A part of the driver for Agent Substrate. It gives each Org its space in Substrate, and lets that space read the Org's own labelled Secrets. It was [tried on a cluster](tests/cluster/README.md#the-driver), with Substrate 1.0.1.
- Descriptions and settings for the products below. Apart from that part for Agent Substrate, the code that would use them isn't built.

| For | Products |
|---|---|
| Identity | Casdoor, as a description only. Its driver isn't planned first: see below |
| Model and tool gateways | Akamai AI and API Manager |
| Model services | Anthropic, and any service with an OpenAI-compatible API |
| Sandboxes | Agent Substrate |
| Generated code | Akamai Functions, Agent Substrate |
| Knowledge | RAGFlow |
| Memory | OKF |
| Evals | Metis |
| Traces | Langfuse, and any store that accepts OTLP |
| State | PostgreSQL |
| History and the audit record | S3-compatible storage |

**Sign-in will probably start with Keycloak, not Casdoor.** [Issue 54](https://github.com/sachiachar/loopstrata/issues/54) proposes it, and is open for comments until 24 December 2026. Nothing for Keycloak is in this release.

**The controller: step 1 and a part of step 2, of [ten](docs/CONTROLLER.md#the-order-to-build-it-in)**
- [The program](src/controller/README.md), in Go, with loops for Platform, Org, Model and EgressProfile. They were tested on a real API server, with stand-ins for the products.
- The same checks as in Python. Both languages share their test cases.
- A Deployment with two replicas. It needs Agent Substrate in the cluster. No image is published. It ran in a cluster once, on 17 December 2026.

**Security**
- [Admission policies](policies/) that limit who may write status, Secrets, Holds and Loopstrata's kinds. One also limits what the controller may change in Agent Substrate.
- The rights of the controller and of a Platform admin, kept as small as possible.

**The console**
- [A web console](src/console/README.md) to define agents, approve their rights, follow a release and stop an agent. The platform behind it is simulated.
- Two ways to start: a demo, or an empty platform to set up.
- Views for a Platform admin and an Org admin.
- Traces from a Langfuse server, if you connect one.

**The design and its documents**
- The design of [the controller](docs/CONTROLLER.md), [the identity broker](docs/IDENTITY-BROKER.md), [`agent-proxy`](docs/AGENT-PROXY.md) and [the audit record](docs/ARCHITECTURE.md#the-audit-record). The last three aren't built.
- [A guide](docs/AGENT-GUIDE.md) for people who build agents, and [thirteen architecture decisions](docs/decisions/README.md).
- [A test broker](tests/broker/README.md) and [a throwaway cluster](tests/cluster/README.md), to try the design on Agent Substrate. They ran on LKE on 17 December 2026. [The results](tests/cluster/README.md#results) say what was tested.

### Known limits

- No Org gets ready, because the drivers for sign-in and the gateways are missing.
- The API is `v1alpha1`, so it can still change in ways that break your files. Some [decisions](https://github.com/sachiachar/loopstrata/issues?q=is%3Aissue+label%3Adecision) are open for comments.
- The controller reads the other eight kinds, and does nothing with them.
- The controller deletes nothing yet. [What happens until then](docs/CONTROLLER.md#deleting-and-cleaning-up).
- The console has no sign-in. Run it only on your own computer.
