<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Changelog

What changed in each release, for people who use or follow Loopstrata. The newest release is first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## 0.1.0 (not released yet)

The first release. It has the API, its checks, a console over a simulated platform, and the first part of the controller.

**No agent runs on it yet, because no driver can use a product.** Don't use it in production. Version 1 of the [roadmap](ROADMAP.md) will be the first that runs agents.

### Added

**The API**
- Twelve kinds in the group `loopstrata.org/v1alpha1`: Platform, Org, Model, EgressProfile, AccessPolicy, Tool, Knowledge, Memory, Agent, Eval, Loop and Hold. [REFERENCE.md](docs/REFERENCE.md) has every field and rule.
- The [CRDs](crds/), to install the kinds in a Kubernetes cluster.
- Checks that resources are valid and fit together. They refuse addresses outside the Org, hosts that aren't full names, and the platform's reserved names.
- Budgets in tokens or in money, with prices, a currency and a warning.
- Two sets of examples: [acme](examples/acme/), with only what version 1 of the roadmap accepts, and [demo](examples/demo/), with what comes later.

**Drivers: descriptions only**
- [The driver contract](docs/DRIVERS.md), so that another vendor's product can plug in.
- Descriptions and settings for these products. The code that would use them isn't built.

| For | Products |
|---|---|
| Identity | Casdoor |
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

**The controller: steps 1 and 2a of [ten](docs/CONTROLLER.md#the-order-to-build-it-in)**
- [The program](src/controller/README.md), in Go, with loops for Platform, Org, Model and EgressProfile. They were tested on a real API server, with stand-ins for the products.
- The same checks as in Python. Both languages share their test cases.
- A Deployment with two replicas. No image is published, and nobody has run it in a cluster.

**Security**
- [Admission policies](policies/) that limit who may write status, Secrets, Holds and Loopstrata's kinds.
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

- The API is `v1alpha1`, so it can still change in ways that break your files. Some [decisions](https://github.com/sachiachar/loopstrata/issues?q=is%3Aissue+label%3Adecision) are open for comments.
- The controller reads the other eight kinds, and does nothing with them.
- The controller deletes nothing yet. [What happens until then](docs/CONTROLLER.md#deleting-and-cleaning-up).
- The console has no sign-in. Run it only on your own computer.
