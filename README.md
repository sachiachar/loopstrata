<p align="center"><img src="src/console/static/logo.svg" width="160" alt="Loopstrata's logo: a loop made of four layers"></p>

<h1 align="center">Loopstrata</h1>

<p align="center"><b>Any agent. Any vendor. One platform.</b></p>

<p align="center">
<a href="https://loopstrata.org">Website</a> ·
<a href="#run-the-console">Run the console</a> ·
<a href="#documents">Documents</a> ·
<a href="ROADMAP.md">Roadmap</a> ·
<a href="#help-build-it">Help build it</a>
</p>

Each team in a company picks its own agents, frameworks and models. Loopstrata is an open-source project to run them all on one secure platform, on Kubernetes. An agent can be in any language, with any framework, if its container image meets
[a small contract](docs/AGENT-GUIDE.md). Models, sign-in, gateways and knowledge bases plug in, so you can replace one and keep the rest. Agents do the repeated work, and people keep the decisions.

**Today it's an open design, and a first agent works end to end in a test.** We're looking for partners to build it with. Most of what you read here is what it's designed to do. [A small test agent](#an-agent-end-to-end) answered signed-in users on a real cluster, with stand-ins for the model and the tools. Later, an agent with a real model [answered users in a short test](docs/AGENT-PROXY.md#the-reply). No agent for real work has run. You can already [run the console](#run-the-console), and [see the controller work](#see-the-controller-work).

| Release | Goal | State |
|---|---|---|
| [0.1.0](CHANGELOG.md#010-17-december-2026) | People can read the design and try it | Released on 17 December 2026 |
| [0.2.0](CHANGELOG.md#020-27-december-2026) | A customer is set up fully, with its own sign-in, gateways, tools and rights | Released on 27 December 2026 |
| [0.3.0](ROADMAP.md#030) | The first agent runs, and answers a customer's users | Open |

**Don't use it in production.** No release can run an agent yet: `agent-proxy` and the identity broker have only [daily images](src/controller/README.md#the-images), for tests.

[![Watch the introduction to Loopstrata. The picture: your agents do the work, and your teams stay in control. Security asks: are our agents safe? Cost: what do they cost us? Process: do they deliver? Risk: can we trust them?](site/video.svg)](https://youtu.be/sL0r6LuGa94)

<p align="center"><a href="https://youtu.be/sL0r6LuGa94"><b>Watch the introduction</b></a> (3:25)</p>

[The website](https://loopstrata.org) shows the idea with one example: fixing critical flaws in a company's apps. This page is the short technical side.

## New since 0.2.0

These are in `main`, and not in a release yet. [changes/](changes/) has every change.

| New | What it does | Tried |
|---|---|---|
| [Checked replies](docs/AGENT-PROXY.md#the-reply) | `agent-proxy` checks the form of each reply and writes it again. It refuses [hidden text](docs/AGENT-PROXY.md#hidden-text), in a message and in a reply | On a cluster: a good reply, and a message with hidden text. Bad replies: only in tests on a computer |
| [Conversation ids for each user](docs/AGENT-PROXY.md#the-conversations-id) | Nobody enters another user's conversation by its id | On a cluster, with two users. That their ids differ was seen only in tests on a computer |
| [Limits and daily budgets](docs/decisions/0016-shared-counter-for-limits.md) | agentgateway's driver limits calls and tokens. All copies of the gateway count together | [On a cluster](tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies), with the controller's loops, and stand-ins for the model and the sign-in |
| [A trace store for each Org](docs/decisions/0020-each-org-names-its-trace-store.md) | Each Org names its own. Agents [can only send traces](docs/decisions/0019-prove-that-agents-only-send-traces.md) there | The proof for Langfuse: [on a cluster](tests/langfuse/README.md#results) |
| [Metrics](docs/CONTROLLER.md#who-may-read-the-metrics) and [Events](docs/CONTROLLER.md#events) | The controller shows what isn't ready, and says when a version of an Agent starts or serves | In the controller's tests |

**Before you update from 0.2.0:**
- Move each trace store from the Platform to its Org. This change is breaking. The steps are in [changes/](changes/), in the entry for [#343](https://github.com/sachiachar/loopstrata/issues/343).
- Install [crds/](crds/) and [controller-rights.yaml](policies/controller-rights.yaml) again.
- If you try `agent-proxy`, give it [the new key](docs/AGENT-PROXY.md#the-conversations-id), `context.key`. It doesn't start without it.

## Run the console

The console shows how it will feel to work with: define agents, approve their rights, follow a release, take a provider down, and stop an agent. You need [uv](https://docs.astral.sh/uv/) and git.

```sh
git clone https://github.com/sachiachar/loopstrata.git
cd loopstrata
uv run src/console/serve.py          # then open http://127.0.0.1:8700
```

Choose *Explore the demo* to begin with a customer and its agents, or *Set up your own* to begin with nothing. **The platform behind it is simulated:** no agent runs, no other system is reached, and all is gone when you stop it.
[A tour in eight steps, and the other options](src/console/README.md#try-this-in-the-demo).

## See the controller work

The controller is the program that makes real what you describe. It's written in Go. It handles a Platform, its customers (Orgs), the models, the tools, the hosts that agents may reach, and the access policies. It also deploys the gateways' configuration.

It starts agents too. It gives an always-on Agent an account and its rights, and releases a new version beside the one that serves. It makes a crashed sandbox again. What came after 0.2.0 is in [New since 0.2.0](#new-since-020).

A test starts it on a real Kubernetes API server, with the example customer "acme". Two products go down and come back, and you see in a table what each resource says. **The products are stand-ins there.** The first real drivers are begun: for sign-in, for the sandboxes, for the model services, for the gateways, and for traces. [How to run it](src/controller/README.md#see-it-work).

## An agent, end to end

Two more programs stand between a user and an agent: [`agent-proxy`](src/proxy/README.md) and [the identity broker](src/broker/README.md). Both are written, in Go. With the controller, they ran [on a real cluster](tests/two-customers/README.md#results) for two customers, on 27 December 2026. The products were Keycloak, agentgateway, Langfuse and Agent Substrate.

| Tried | Result |
|---|---|
| A user of each customer asks their agent, which calls a model and a tool | The model got the gateway's key. The tool's API got that user's token for that agent |
| A user of the other customer, a user without the role, and no token | Refused |
| The agent calls a model or an operation that the policy doesn't grant | Refused |
| The agent opens connections by itself, past the broker | No connection |
| The sandbox is searched for 38 secret values, for tokens and for private keys | None |
| A new version, while people ask the agent | All 556 requests got their reply |
| The agent's program ends | The agent answered again after 56 s |

**What it doesn't show:**
- The agent was [a small test agent](tests/two-customers/agent/main.go), and the model and the tools were stand-ins.
- The programs were built from the code for the test. `agent-proxy` and the identity broker have [daily images](src/controller/README.md#the-images) since then, for tests only. No release has them yet, and this test didn't run with them.
- A Hold refused new requests at once, but a connection that was open went on. [Nothing suspends a held sandbox yet](docs/CONTROLLER.md#what-is-built-of-an-agent).

## How it works

Loopstrata is a Kubernetes API and its controller. You describe customers, agents, rights and processes as files in git. The controller is designed to turn them into running agents, and to set up the products that you choose.

![Four layers, from the top: Loops, Agents, Rights and gateways, Isolated sandboxes. Three planes cut through all four: Identity, Data and Observation](site/layers-and-planes.svg)

**Loop + strata: the layers that loops run on.** Each layer relies on the one below, so no process can do more than its agents are allowed to. The sandboxes are those of [Agent Substrate](https://github.com/agent-substrate/substrate).

Every call that an agent makes is checked outside it:

```mermaid
flowchart LR
    user(["Signed-in user"]) --> proxy["agent-proxy<br/>who may use this agent?"]
    proxy --> agent
    subgraph sandbox["sandbox"]
        agent["agent<br/>no keys, no tokens"]
    end
    agent --> broker["identity broker<br/>adds the user's token"]
    broker --> gateways["model and tool gateways<br/>rights, budgets, masking"]
    gateways --> out["models, business systems,<br/>knowledge"]
```

An agent holds no key and no token. It acts as the signed-in user, or as itself when nobody asked. This path is the one that [ran with a test agent](#an-agent-end-to-end). [ARCHITECTURE.md](docs/ARCHITECTURE.md) has the whole picture.

## What you write

| Kind | Who writes it | Says |
|---|---|---|
| **Platform, Model** | Platform admin | Which products the platform uses, and for what |
| **Org** | Platform admin | A customer or a department: its roles and limits |
| **AccessPolicy, EgressProfile** | Security owner | Who may use what, where agents may connect, and what a person must approve |
| **Tool, Knowledge, Memory** | Owners of an API or of documents | What agents could use, and what they may remember |
| **Agent, Eval** | The agent's team | An agent, and the tests that each new version must pass |
| **Loop** | Process owner | A business process |
| **Hold** | Whoever may stop things | An emergency stop |

An agent is any container image that meets [a small contract](docs/AGENT-GUIDE.md), with the framework that you like. It can be [always on, kept for a conversation, or started for one task](docs/API.md#agent).

### The least that runs an agent

```yaml
apiVersion: loopstrata.org/v1alpha1
kind: Platform
metadata: { name: default }
spec:
  providers:
    login: { driver: keycloak, url: "https://login.example.com", credential: { name: keycloak } }
    gateway: { driver: agentgateway, url: "https://ai.example.com" }
    anthropic: { driver: anthropic, credential: { name: anthropic } }
  use: { identity: login, models: gateway }
---
apiVersion: loopstrata.org/v1alpha1
kind: Model
metadata: { name: claude-haiku-4-5 }
spec: { provider: anthropic }
---
apiVersion: loopstrata.org/v1alpha1
kind: Org
metadata: { name: acme }
spec: { roles: [user] }
---
apiVersion: loopstrata.org/v1alpha1
kind: AccessPolicy
metadata: { name: default, namespace: acme }
spec: { agents: { my-agent: { models: [claude-haiku-4-5] } } }
---
apiVersion: loopstrata.org/v1alpha1
kind: Agent
metadata: { name: my-agent, namespace: acme }
spec:
  image: registry.example.com/my-agent@sha256:...
  needs: { models: [claude-haiku-4-5] }
```

Add tools, knowledge, tests and Loops when you need them. [examples/acme/](examples/acme/) is a customer with a tool, documents and a test. To check your own files as the controller will, see [CONTRIBUTING.md](CONTRIBUTING.md#setting-up).

## Documents

| To | Read |
|---|---|
| **Understand the design** | [ARCHITECTURE.md](docs/ARCHITECTURE.md): how the parts work together, who is responsible, what it costs, the audit record<br>[CONTROLLER.md](docs/CONTROLLER.md): version 1 of the controller, its security, and the order to build it in<br>[AGENT-PROXY.md](docs/AGENT-PROXY.md): how a request reaches an agent, and who is refused<br>[IDENTITY-BROKER.md](docs/IDENTITY-BROKER.md): how a call gets the right user's token, outside the agent<br>[DATA-MODEL.md](docs/DATA-MODEL.md): how the kinds relate, and which names are derived<br>[decisions/](docs/decisions/README.md): why the design is as it is, and what was refused |
| **Use the API** | [API.md](docs/API.md): what each kind is for, with examples<br>[REFERENCE.md](docs/REFERENCE.md): every field, rule and driver setting<br>[COMPATIBILITY.md](docs/COMPATIBILITY.md): what it needs, in which versions, and what was tested |
| **Build an agent** | [AGENT-GUIDE.md](docs/AGENT-GUIDE.md): the contract, a complete example, and how to protect personal data |
| **Connect a product** | [DRIVERS.md](docs/DRIVERS.md): what a driver must do<br>[VENDOR-MAP.md](docs/VENDOR-MAP.md): products in each layer |
| **Work on the controller** | [src/controller/](src/controller/README.md): what runs today, how to test it, and how to write a loop |
| **Work on the path to an agent** | [src/proxy/](src/proxy/README.md): `agent-proxy`, and how to run it<br>[src/broker/](src/broker/README.md): the identity broker, and how to run it<br>[tests/two-customers/](tests/two-customers/README.md): the run on a real cluster, and its results |
| **Use the console** | [CONSOLE.md](docs/CONSOLE.md): what it does, and why<br>[src/console/](src/console/README.md): how to run it |
| **Use an AI assistant** | [src/assistant/](src/assistant/README.md): describe a customer or an agent in Claude Code or OpenCode, and get checked resources |
| **Compare** | [LANDSCAPE.md](docs/LANDSCAPE.md): similar projects, and how this differs |
| **Follow the project** | [ROADMAP.md](ROADMAP.md): what comes next<br>[CONTRIBUTING.md](CONTRIBUTING.md): how to help<br>[GOVERNANCE.md](GOVERNANCE.md): how decisions are made<br>[SECURITY.md](SECURITY.md): how to report a vulnerability |

## Help build it

It needs people who know different parts of the problem: business processes, security and risk, products to connect, agent frameworks, and Kubernetes. [Tell us which process you'd run first](https://github.com/sachiachar/loopstrata/issues/new), or start with
[CONTRIBUTING.md](CONTRIBUTING.md). Please follow the [code of conduct](CODE_OF_CONDUCT.md). If you're trying Loopstrata, add yourself to [ADOPTERS.md](ADOPTERS.md).

[Apache License 2.0](LICENSE). Contributors keep their copyright.
