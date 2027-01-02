<p align="center"><img src="src/console/static/logo.svg" width="160" alt="Loopstrata's logo: a loop made of four layers"></p>

<h1 align="center">Loopstrata</h1>

<p align="center"><b>Any agent. Any vendor. One platform.</b></p>

<p align="center">
<a href="https://github.com/sachiachar/loopstrata/releases"><img src="https://img.shields.io/github/v/release/sachiachar/loopstrata" alt="The latest release"></a>
<a href="https://github.com/sachiachar/loopstrata/actions/workflows/checks.yaml"><img src="https://github.com/sachiachar/loopstrata/actions/workflows/checks.yaml/badge.svg?branch=main" alt="The state of the checks on main"></a>
<a href="LICENSE"><img src="https://img.shields.io/badge/licence-Apache_2.0-blue" alt="Licence: Apache 2.0"></a>
</p>

<p align="center">
<a href="https://loopstrata.org">Website</a> ·
<a href="#run-the-console">Run the console</a> ·
<a href="#how-it-works">How it works</a> ·
<a href="#documents">Documents</a> ·
<a href="ROADMAP.md">Roadmap</a> ·
<a href="#help-build-it">Help build it</a>
</p>

Loopstrata is an open-source platform to run AI agents on Kubernetes, for several customers or departments. Each team picks its own agents, frameworks and models. The platform decides what each agent may do, and for whom.

> **It's at the design stage. Don't use it in production.** No release can run an agent yet. In `main`, test agents have answered signed-in users on a real cluster. See [what works today](#what-works-today).

[![Watch the introduction to Loopstrata. The picture: your agents do the work, and your teams stay in control. Security asks: are our agents safe? Cost: what do they cost us? Process: do they deliver? Risk: can we trust them?](site/video.svg)](https://youtu.be/sL0r6LuGa94)

<p align="center"><a href="https://youtu.be/sL0r6LuGa94"><b>Watch the introduction</b></a> (3:25)</p>

## Why Loopstrata?

This is what it's designed to do:

- **Use any agent.** An agent is a container image, in any language and with any framework. It only has to meet [a small contract](docs/AGENT-GUIDE.md).
- **Replace any product.** Sign-in, models, gateways and knowledge bases plug in through [drivers](docs/DRIVERS.md). You can change one and keep the rest.
- **Keep secrets away from agents.** An agent holds no model key, API key or user's token.
- **Know who an agent acts for.** It acts as the signed-in user, or as itself when nobody asked.
- **Keep customers apart.** One customer never reaches another's agents, knowledge or data.

[LANDSCAPE.md](docs/LANDSCAPE.md) compares it with similar projects.

## Run the console

Define agents, approve their rights, follow a release, and stop an agent. You need [uv](https://docs.astral.sh/uv/) and git.

```sh
git clone https://github.com/sachiachar/loopstrata.git
cd loopstrata
uv run src/console/serve.py          # then open http://127.0.0.1:8700
```

**The platform behind it is simulated:** no agent runs, and all is gone when you stop it. Start with [the tour in eight steps](src/console/README.md#try-this-in-the-demo).

[![The console's overview of a made-up shop: six agents, what each is connected to, and what happened lately](site/console-overview.jpg)](src/console/README.md)

To see the real controller work, [run its test](src/controller/README.md#see-it-work) with stand-ins for the products.

## How it works

You describe customers, agents and rights as files in git. The controller is designed to turn them into running agents, and to set up the products that you choose. Every call that an agent makes is checked outside it:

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

The name is loop + strata: the layers that loops run on. Each layer relies on the one below, so no process can do more than its agents may.

![Four layers, from the top: Loops, Agents, Rights and gateways, Isolated sandboxes. Three planes cut through all four: Identity, Data and Observation](site/layers-and-planes.svg)

The sandboxes are those of [Agent Substrate](https://github.com/agent-substrate/substrate). [ARCHITECTURE.md](docs/ARCHITECTURE.md) has the whole picture.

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

This is the whole design. [Version 1](docs/CONTROLLER.md#what-version-1-covers) accepts a part of it.

### The least that runs an agent

<details>
<summary>Five short resources: a Platform, a Model, an Org, an AccessPolicy and an Agent</summary>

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

</details>

[examples/acme/](examples/acme/) is a larger example, with a tool, documents and a test. To check your own files, see [CONTRIBUTING.md](CONTRIBUTING.md#setting-up).

## What works today

| State | What |
|---|---|
| **You can try it** | The API and its checks, the console, [an MCP server for AI tools](src/assistant/README.md), and the controller with stand-ins |
| **Ran on a test cluster** | [Two customers with a test agent each](tests/two-customers/README.md#results), from sign-in to a tool. The products were real, and the model and the tools were stand-ins. Later, an agent with a real model [answered users in a short test](docs/AGENT-PROXY.md#the-reply) |
| **Not yet** | A release that can run an agent, an agent for real work, tests before a release, the audit record, masking with agentgateway, document search, and Loops |

The next release is [0.3.0](ROADMAP.md#030): the first agent runs, and answers a customer's users within limits. [CHANGELOG.md](CHANGELOG.md) has the releases so far, and [changes/](changes/) has what is new in `main`.

## Documents

| To | Read |
|---|---|
| **Evaluate it** | [ARCHITECTURE.md](docs/ARCHITECTURE.md), and [the decisions](docs/decisions/README.md) behind it |
| **Use the API** | [API.md](docs/API.md), and [REFERENCE.md](docs/REFERENCE.md) for every field |
| **Build an agent** | [AGENT-GUIDE.md](docs/AGENT-GUIDE.md) |
| **Connect a product** | [DRIVERS.md](docs/DRIVERS.md) |
| **Find the rest** | [All documents](docs/README.md) |

## Help build it

We look for partners who know business processes, security and risk, agent frameworks, Kubernetes, or a product to connect. [Tell us which process you'd run first](https://github.com/sachiachar/loopstrata/issues/new), or start with [CONTRIBUTING.md](CONTRIBUTING.md).

- Report a vulnerability in private: [SECURITY.md](SECURITY.md) says how.
- Follow the [code of conduct](CODE_OF_CONDUCT.md). [GOVERNANCE.md](GOVERNANCE.md) says who decides.
- Do you try Loopstrata? Add yourself to [ADOPTERS.md](ADOPTERS.md).

[Apache License 2.0](LICENSE). Contributors keep their copyright.
