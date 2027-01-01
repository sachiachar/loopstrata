<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# How Loopstrata works with Substrate

The controller decides what should run, where requests go and who may act; Substrate runs it.
The platform around them (identity, the knowledge base, the gateways, tracing) is configured by the
controller from the same resources, so a new agent or customer needs no change anywhere else.

How the controller itself works, and what its first version refuses, is in [CONTROLLER.md](CONTROLLER.md).

## What's built today

**This document describes the whole design. Most of it isn't built. Only [a test agent](../tests/two-customers/README.md#results) has run, on a test cluster.** These parts exist:

| Part | What it does today | Tested with |
|---|---|---|
| [The controller](../src/controller/README.md) | Its loops for Platform, Org, Model, EgressProfile, Tool and [AccessPolicy](CONTROLLER.md#accesspolicy), and [the gateways' loop](CONTROLLER.md#what-the-gateways-loop-does-now). An accepted AccessPolicy goes into `policy-<org>`, and the gateways' loop deploys its rights. The Agent's loop [starts a `service`](CONTROLLER.md#what-is-built-of-an-agent), and makes a sandbox again if its agent hangs. | A real API server, and stand-ins for most products. For Models, [a real agentgateway and a real Keycloak](../tests/agentgateway/README.md#the-joint-run). With OpenAPI and MCP Tools and a test agent too, [these, Langfuse and Substrate](../tests/two-customers/README.md#results) on a real cluster, for two Orgs |
| [The reader](CONTROLLER.md#reading-what-an-org-points-to) | Opens a Tool's OpenAPI document, or asks its MCP server for the list of tools. It can't read a Knowledge's sources yet | Servers of the tests' own. Its NetworkPolicy, [on kind](../tests/reader/README.md#results) |
| The driver for Keycloak | What an Org needs for sign-in. It also keeps a client for each agent | [A real Keycloak](../tests/keycloak/README.md#results) |
| The driver for Substrate | What an Org needs for sandboxes. Also templates, sandboxes and egress policies for agents, which the Agent's loop asks for | [A real cluster](../tests/cluster/README.md#the-driver), also [with the Agent's loop](../tests/two-customers/README.md#results) |
| The drivers for model services | Say [whether a service answers](CONTROLLER.md#model) | Test servers, and one call without a key to Anthropic and to OpenAI |
| The driver for agentgateway | Deploys the gateways' rules, and asks each copy which it uses. With [a shared counter](decisions/0016-shared-counter-for-limits.md), it enforces limits and daily budgets in tokens. It has no masking, firewall, budgets in money, usage or approvals yet | [agentgateway on kind](../tests/agentgateway/README.md#results), also [together with the gateways' loop](../tests/agentgateway/README.md#the-joint-run). The limits ran [on LKE](../tests/agentgateway/README.md#limits-on-a-cluster), with the driver alone and [with the controller's loops](../tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies) |
| The driver for Langfuse | Checks [an Org's project and its key](CONTROLLER.md#the-key-for-traces). The controller then keeps the key for the Org's agents | A stand-in that answers as Langfuse did when it was tried by hand. Also [a real Langfuse](../tests/langfuse/README.md#results), which ran in a test cluster |
| `agent-proxy` | Most of [a request's path](AGENT-PROXY.md#the-path-of-a-request). [Its view of the cluster](AGENT-PROXY.md#its-view-of-the-cluster): Orgs, Agents, Holds and each Org's records, and how old that is. [Its checks](AGENT-PROXY.md#tokens) of a user's token and role. [Its reading of a message](AGENT-PROXY.md#the-message), which it writes again. [Its way to a sandbox](AGENT-PROXY.md#choosing-a-sandbox): the choice, the health checks, and the message, sent once. [Its address for the controller](AGENT-PROXY.md#the-address-for-the-controller), which says what it refuses. [Its port for users](AGENT-PROXY.md#what-it-offers-to-clients) gives the agent's card, sends messages, and refuses who may not ask. [The request's id](AGENT-PROXY.md#the-requests-id), which the identity broker opens. | A real API server, [a real Substrate](../tests/cluster/README.md#agent-proxys-own-code), and [a real Keycloak](../tests/keycloak/README.md#results). [The whole path](../tests/two-customers/README.md#results), with a test agent |
| [The identity broker](IDENTITY-BROKER.md) | Adds the user's token to an agent's calls to models and tools | Stand-ins for the products. Also [the real ones, with a test agent](../tests/two-customers/README.md#results) |

The rest of `agent-proxy` and the services for audit, memory and code aren't built. [The build order](CONTROLLER.md#the-order-to-build-it-in) says what comes next.

## The picture

Two things happen: the controller sets everything up from git, and users' requests run through what it
set up.

### Setting up

```mermaid
flowchart LR
    git[("git<br/>the resources")] --> argo["Argo CD"] --> ctl["controller"]

    ctl -- "clients, roles" --> idp["identity provider<br/>(Keycloak)"]
    ctl -- "models, limits" --> aigw["model gateway<br/>(agentgateway)"]
    ctl -- "tools, rights" --> mcpgw["tool gateway<br/>(agentgateway)"]
    ctl -- "addresses that<br/>an Org's team wrote" --> reader["reader<br/>no rights, no credential of its own"]
    ctl -- "documents" --> kb["knowledge base<br/>(RAGFlow)"]
    ctl -- "checks projects<br/>and keys" --> traces["trace store<br/>(Langfuse)"]
    ctl -- "templates, sandboxes,<br/>egress policies" --> api["Substrate's API<br/>(ateapi)"]
    ctl -- "runs of Loops" --> state[("state<br/>(PostgreSQL)")]
    ctl -- "runs, and deletion" --> history[("history<br/>(a bucket)")]
    ctl -- "expiry, and deletion" --> memory[("memories<br/>(a bucket)")]
```

Substrate keeps the sandboxes' snapshots in Object Storage. `agent-proxy` also writes to three of these: it
starts sessions and runs through `ateapi`, records their turns in `history`, and people's decisions in `state`.

**The reader** opens the addresses that an Org's team wrote, such as a Tool's OpenAPI document. The controller never opens them itself, because it holds all the credentials.
[Reading what an Org points to](CONTROLLER.md#reading-what-an-org-points-to) says what the reader refuses.

### Answering a request

```mermaid
flowchart TB
    user(["Signed-in user, through any A2A client"])
    proxy["agent-proxy<br/>checks the token, picks or starts the sandbox"]
    router["Substrate's router"]

    subgraph sandbox["Sandbox (gVisor)"]
        agent["agent<br/>any framework"]
    end

    egress["Substrate's egress gateway<br/>allow-list, adds credentials"]

    broker["identity broker<br/>exchanges the token"]
    idp["identity provider"]
    aigw["model gateway"]
    mcpgw["tool gateway"]
    traces["trace store"]

    models["model providers"]
    tools["business APIs,<br/>MCP servers"]
    kb["knowledge base"]
    memory["memory service"]
    memories[("memories<br/>(a bucket)")]
    code["code sandbox"]

    user --> proxy --> router --> agent
    agent --> egress
    egress --> broker
    egress --> traces
    broker --> idp
    broker --> aigw
    broker --> mcpgw
    aigw --> models
    mcpgw --> tools
    mcpgw --> kb
    mcpgw --> memory --> memories
    mcpgw --> code
```

The products in brackets under *Setting up* are the ones the design uses first. agentgateway is both the model gateway and the tool gateway: the providers in `use.models` and `use.tools`.
Each product is reached through a driver, so another can take its place ([DRIVERS.md](DRIVERS.md)).

**The memory service** answers the calls to a [Memory](API.md#memory)'s Tool. The tool gateway has checked the user's role and the agent's grant, and
passes on who's asking, as for any Tool that acts as the user. The service checks the token again, takes the Org and the user from it, and adds which
agent and conversation wrote a memory. It's the only thing besides the controller that holds the store's key, so no store needs to tell users
apart itself. It accepts connections from the gateway only.

## Who does what

| Concern | Loopstrata | Substrate | Platform |
|---|---|---|---|
| What an agent is | The Agent: archetype, image, settings | — | — |
| Customers, their tools and knowledge | Org, Tool, Knowledge: kept in the identity provider, the knowledge base and the gateways | — | The identity provider, the knowledge base |
| Gateway configuration | Rendered from Models, Tools and AccessPolicies; deployed | — | The gateways enforce it |
| Business processes | The Loop: when a run starts, which stage is next, whether the goal is met, when to ask a person | Runs each stage's sandbox | The gateways check each call, and its approval |
| Sandboxes | Which to create and when | Isolation (gVisor), limits, scheduling on workers | — |
| State across idle time | When to suspend (`idle:`) | Suspend, resume, snapshots in Object Storage | — |
| State after a crash | Recording each turn; bringing the sandbox back, or starting the run again | Saying that it crashed; its last snapshot | The bucket in `use.history` |
| Memory across conversations | The Memory; the memory service, which reaches only the asking user's | — | The gateway checks the rights; the bucket in `use.memory` |
| Getting a request to an agent | Which actor (`agent-proxy`) | Routing by `ate-target-actor`; waking a suspended actor | — |
| Where an agent may connect | The platform's own addresses, and the egress profiles named | Enforcing it | — |
| Acting as the user | The [identity broker](IDENTITY-BROKER.md), with the token requests the identity driver gives it | Proof of which sandbox calls | The identity provider issues the tokens |
| Model and tool access | — | — | model gateway, Firewall for AI, masking, tool gateway, tool rights |
| Bots and floods | — | — | What stands [in front of `agent-proxy`](#the-edge) |
| Whose data it is | — | — | The business API |
| Who may deploy | Review in git (CODEOWNERS on AccessPolicy, EgressProfile, [Platform and Org](#what-a-platform-admin-cant-do-alone)); Argo CD applies | `ateapi` admits only the controller, `agent-proxy` and, if there is one, the code service | — |
| Testing agents | Which Evals run when, the verdict, and whether a release goes ahead | Runs METIS in a sandbox | The trace store holds what METIS grades: Langfuse, the only one it reads |
| Traces | The broker adds `traceparent`. [What else can be seen](#seeing-what-an-agent-does) | Adding the store's key, outside the sandbox | Any store that takes OpenTelemetry |

### The pieces

| Piece | Does |
|---|---|
| The controller | Reconciles every kind: the identity provider, the knowledge base, the gateways (renders and deploys their configuration), Substrate (templates, sandboxes, egress policies), releases once the Evals that block pass, suspends idle `session` and `task` sandboxes, and runs the Loops |
| The reader | Opens the addresses that an Org's team wrote, for the controller. It has no rights and no credentials of its own ([how](CONTROLLER.md#reading-what-an-org-points-to)) |
| `agent-proxy` | The only way in to agents ([AGENT-PROXY.md](AGENT-PROXY.md)). It checks the user's token, picks or starts the right sandbox (sessions, runs), and connects to it through Substrate's router. People's decisions on Loops and approvals come through it too |
| Identity broker | Outside the sandboxes: the token exchange, and forwarding to the gateways ([IDENTITY-BROKER.md](IDENTITY-BROKER.md)) |
| History | A bucket with each turn of a conversation and each run, so a crash doesn't lose them. Not needed for `service` agents |
| Audit service | Keeps a record of what agents did, made outside them, and shows it only to a person with the role and a reason. Only needed if an Org has an [`audit`](API.md#audit) |
| Memory service | Lets agents recall, remember and forget things about the user asking, kept as markdown files in a bucket. Only needed with a Memory |
| Code service | Runs generated code in Substrate sandboxes. Only needed if `use.code` is a `substrate` provider |
| State | A PostgreSQL database for Loops' runs and people's decisions. Not needed without Loops or approvals |
| Drivers | One per product: they speak to it, and say what it can enforce ([DRIVERS.md](DRIVERS.md)) |
| Runtime images | One per framework: the wrapper and OpenTelemetry export |
| Console | Optional: defines agents through git, and shows their state. Agents run without it ([CONSOLE.md](CONSOLE.md)) |

Argo CD installs all of them, with Substrate, and applies the resources from git. Apart from a Hold, only Argo CD, the
controller, `agent-proxy` (sessions and runs only) and the code service (its own sandboxes only) change the cluster.
The last three change sandboxes through Substrate's API (`ateapi`). The controller also writes Kubernetes objects: an Org's namespace, [its own records](CONTROLLER.md#what-it-stores), and the configuration of a gateway
that keeps it in Kubernetes, such as agentgateway. [Its rights](../policies/controller-agentgateway.yaml) there are for the Gateway's namespace only. For `openapi` Tools, it also runs small gateways in [a namespace of their own](../policies/controller-openapi.yaml).

### Three admins

"Admin" can mean three people. Each has a different scope, so always say which one.

```mermaid
flowchart TB
    subgraph cluster["Cluster admin: the Kubernetes cluster"]
        subgraph platform["Platform admin: Loopstrata, for all Orgs"]
            acme["Org admin<br/>of acme"]
            birch["Org admin<br/>of birch"]
        end
        other["other software<br/>in the cluster"]
    end
```

| | Cluster admin | Platform admin | Org admin |
|---|---|---|---|
| **Looks after** | Kubernetes: nodes, network, upgrades, backups | Loopstrata and its providers, for all customers | One customer's users |
| **Changes** | CRDs, [admission policies](../policies/), cluster roles, Substrate's installation | Platform, Org and Model, and the controller's settings, in git. Makes the Secrets for the providers, and [for the Orgs' keys](CONTROLLER.md#who-puts-a-key-where) | Users and their roles, at the identity provider |
| **Rights in Kubernetes** | All: `cluster-admin` | In the controller's namespace only: make a Secret, and look at Pods, logs and records ([the Role](../policies/platform-admin.yaml)) | None |
| **Must not have** | A part in daily work on Loopstrata | `cluster-admin`. The right to read, change or delete a Secret, or to start a Pod | A view of another Org. The right to change [the owner mark](CONTROLLER.md#the-owner-mark) or an agent's client |
| **Works for** | The company that runs the cluster | The company that runs Loopstrata | The customer |

- **Nothing in Loopstrata protects against a cluster admin.** They can read each Secret and remove each policy. Give the role to few people, and keep Kubernetes' audit log where they can't change it.
- **Argo CD's administrator is as powerful.** They can start a Pod in any namespace that Argo CD may change. Only a cluster admin may have that role.
- **A provider's own administrator is powerful too.** That account at the identity provider can make a user in any Org, and a new credential. If a Platform admin must not have these, give the account to another person.
- **An Org admin can give any of the Org's roles to any of its users,** and so decides who may use what the security owner granted to a role.
- **The right to merge in git follows the same split,** since Argo CD applies what is merged.
- **One person can be both cluster admin and Platform admin** in a small installation. Use two accounts. An Org admin must never be either.

[The console](CONSOLE.md#who-uses-it) has the Platform admin and the Org admin. A cluster admin does not work in it.

#### What a Platform admin can't do alone

A Platform admin works for all Orgs, but must not see the credentials or act as the controller. Each way to do that is closed:

| Way | Closed by |
|---|---|
| Read a Secret, or change or delete one and read the answer | The Role has `create` only |
| Start a Pod in the controller's namespace, go into one, or get its token | The Role has none of these rights |
| Change the controller's image or settings in git | **The security owner approves** |
| Change a provider's `url`, so that a credential goes to another server | [Each Secret names its hosts](CONTROLLER.md#where-a-secret-may-be-sent) |
| Change `config`, `credential` or `use`, so that a credential goes to another account at the same host | **The security owner approves** |
| Change an Org's `use` or `traces`, so that its data goes to another provider or store, or its `defaultEgress`, so that its agents reach more hosts | **The security owner approves** |

So in git, the Platform, the Orgs and the controller's installation need two people: the Platform admin who writes the change, and the security owner who approves it. CODEOWNERS works for a whole file, so this is for each change of the
Platform or an Org, and for a new Org. A Model needs no such approval.

These reviews protect only if nobody can write the resources directly. [An admission policy](CONTROLLER.md#what-the-admission-policies-refuse) allows only Argo CD to, and the controller for what it publishes itself.

**Two limits.** Whoever makes a Secret knows its value at that time. And if the Platform admin and the security owner are one person, these rules don't help.

### Who is responsible

This table gives each activity to a role. **Loopstrata is never accountable:** it is software, so a team must answer for what it does.

| Letter | Meaning |
|---|---|
| **R** | Responsible: does the work |
| **A** | Accountable: answers for the result. Each activity has exactly one |
| **S** | Supports: helps to do the work |
| **C** | Consulted: is asked before |
| **I** | Informed: is told after |

| Activity | Loopstrata | Cluster admin | Platform admin | Org admin | Security owner | Risk owner | Agent's team | API or content owner | Process owner |
|---|---|---|---|---|---|---|---|---|---|
| Run the Kubernetes cluster, and back it up | – | **A/R** | C | – | I | – | – | – | – |
| Install the CRDs, the admission policies and the controller's rights | – | **A/R** | C | – | C | – | – | – | – |
| Give people their rights in Kubernetes | – | R | C | – | **A** | I | I | I | I |
| Configure and upgrade Loopstrata | – | S | **A/R** | I | C | I | I | I | I |
| Look after the providers, and make the Secrets for them and for the Orgs' keys | – | – | **A/R** | – | C | – | – | – | – |
| Approve a change of the Platform or of the controller's installation | – | C | C | – | **A/R** | I | – | – | – |
| Delete a Secret that's no longer used | – | R | **A** | – | I | – | – | – | – |
| Add a customer (an Org) | R | I | **A** | C | C | I | I | I | I |
| Manage a customer's users and their roles | – | – | S | **A/R** | C | – | – | – | – |
| Decide rights | – | – | I | C | **A/R** | C | C | C | C |
| Decide an Org's budgets | – | – | R, for the Org's limits | **A** | R, for agents' budgets | – | C | – | C |
| Set prices, and share out common costs | – | – | **A/R** | I | – | – | I | – | I |
| Keep an agent's cost reasonable | – | – | I | I | – | – | **A/R** | – | C |
| Judge if a process is worth its cost | – | – | – | I | – | – | C | – | **A/R** |
| Apply the rights to each call | R, with the gateways | – | **A** | – | I | I | I | I | – |
| Build and patch an agent's image | – | – | C | – | C | – | **A/R** | – | – |
| Write the Evals | – | – | – | – | S, for attacks | C | **A/R** | C | C |
| Test and release a revision | R | – | I | – | I | I | **A** | – | I |
| Quality of an agent's answers | – | – | – | I | C | C | **A/R** | S | C |
| Offer a Tool or a Knowledge, and check whose data it is | S | – | – | – | C | C | C | **A/R** | – |
| Decide a Loop's goal, targets and stages | – | – | – | – | C | C | S | – | **A/R** |
| [Accept an agent or a Loop](#the-risk-owner) before its first use | – | – | I | I | C | **A/R** | S | – | S |
| Run a Loop, and stop it at its limits | R | – | S | – | I | I | S | – | **A** |
| Decide what's [recorded for an audit](#the-audit-record), and for how long | – | – | R | **A** | R | C | I | – | C |
| Read the audit record, when there's a reason | – | – | – | I | I | **A/R** | – | – | – |
| Review the refusals in [the decision log](DRIVERS.md#the-decision-log), and what people approved | – | – | – | I | **A/R** | R | I | – | I |
| Decide to use a [Hold](API.md#hold) | – | – | R | I | **A/R** | R | R | – | C |
| Make a Hold work | R | – | **A** | – | I | I | I | – | I |
| Correct an agent after an incident | – | – | S | I | C | C | **A/R** | C | I |
| Decide how long a customer's data is kept | – | – | C | **A** | C | C | R | – | – |
| Delete a customer's data | R, when its time is over | S, for backups | **A/R** | I | I | I | I | – | – |

- **One person can have several roles,** above all in a small team.
- **Rights and budgets are two decisions.** Rights are about risk, so the security owner answers for them. A budget is about money, so the Org admin, whose company pays, answers for it. They're in the same files, so the
  security owner and the Platform admin write what the Org admin decides.
- **A Hold can't wait for a meeting.** A Platform admin, the Risk owner and the agent's team may each create one. The security owner answers for who has that right, and for how it is used.
- **The agent's team writes how long data is kept,** for example in an Agent's `retain`. The Org admin decides the time.
- **To delete one user's data everywhere, a Platform admin must work by hand.** [There is no command for it](DATA-MODEL.md#left-out-on-purpose). Traces have the rules of their own store.

#### The Risk owner

The agent's team writes its own Evals, so it judges its own work. In some companies, such as banks, an independent team must judge it too. The **Risk owner** is that team: for example model risk, operational risk or
compliance.

**The role is optional.** Without a Risk owner, the security owner does this work.

| The Risk owner | The Risk owner doesn't |
|---|---|
| Accepts an agent or a Loop before its first use | Write the agent, its Evals or its rights |
| Reads the Evals, and says if their cases and pass marks are enough | Approve a single action of an agent. The roles in `approvals` do that |
| Creates a [Hold](API.md#hold) when an agent isn't safe | Remove a right. They ask the security owner |
| Reads the decision log, the approvals and, with a reason, [the audit record](#the-audit-record) | Change them |

- **They must not be in the agent's team,** nor be the process owner. Otherwise their review isn't independent.
- **They accept in git, as a reviewer.** Loopstrata has no field for it and doesn't check it, so the git host must refuse a merge without their review.
- **Ask for their review of the AccessPolicy, the Evals and the Loops.** An agent can use no model or tool before the AccessPolicy grants it, so a new agent can't miss this review.
- **A new prompt or image doesn't need their review then.** If it must, ask for it on the Agent's file too. Each release then waits for them.
- **CODEOWNERS isn't enough for a file with two owners.** On GitHub, [a review from any one of them is sufficient](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/about-code-owners).
  The AccessPolicy needs both the security owner and the Risk owner, so the git host needs one more rule for it.

**A team that works on risk is something else.** A fraud or money-laundering team that runs agents on its own cases is a user of Loopstrata. Give it its own Org, since one Org can't reach another's agents, knowledge or data.

No law or bank's rule was checked against this design.

### Loopstrata and the agent's owner

This is the same split in more detail, for two of the roles.

**Loopstrata sets the limits, applies them and reports. The agent's owner decides how the agent does its work, and is responsible for the result.** The owner is the team that writes the Agent.

| | Loopstrata | The agent's owner |
|---|---|---|
| **Behaviour** | Doesn't judge an answer, and doesn't change how the agent works | The prompt, the model, when to call a tool and when the work is done |
| **Image** | Runs it in isolation, by its digest | Builds it, keeps it patched, and meets [the contract](#what-the-agent-must-provide) |
| **Rights** | Refuses each call that isn't granted | Asks only for what the agent needs. The security owner grants it |
| **Credentials** | Gives the agent an identity, and adds credentials outside the sandbox | Puts no key in the image, the settings or the prompt |
| **Tests** | Runs the Evals, and keeps back a revision that doesn't pass | Writes the cases, decides which block, and gives test users only test data |
| **Releases** | Starts the new revision, switches to it, and keeps the old one if it fails | Commits the change, reads the failures and corrects them. Reverts the commit to go back |
| **Crashes** | Replaces the sandbox, and doesn't repeat the request | Finds the cause, and corrects it |
| **Cost** | Applies the limits and budgets in the AccessPolicy | Chooses the model, and uses no more calls than the work needs |
| **Traces** | Gives the address, and adds the key | Sends them in the right form, and reads them |
| **An emergency** | Makes a [Hold](API.md#hold) work, and confirms it | Finds what went wrong, and releases a correction |

**A passed gate shows only that the owner's cases passed.** It doesn't show that the agent is good. If the cases are weak, the gate is weak.

**A Loop has an owner too,** the process owner. They decide the goal, the targets, the stages, the budget and who is asked. Loopstrata runs the stages in order, measures the targets, stops at the budget and asks those
people. It doesn't decide whether the goal is a good one.

**Where a new feature belongs:** if it must know what a good answer is for one agent, it belongs to the owner. If it must hold for every agent, whatever its owner does, it belongs to Loopstrata.

An Agent's first condition that isn't `True` says who acts first:

| Condition | First to act |
|---|---|
| `IdentityReady`, `GatewaysReady` | A Platform admin |
| `Granted` | The owner, who removes the need or asks the security owner for the grant |
| `RevisionReady` | The owner, if the image doesn't start or crashes. A Platform admin, if no agent starts. They ask the cluster admin, if the cluster is the cause |
| `GatePassed`, with the gate `Failed` | The owner |
| `GatePassed`, with the gate `Errored` | The owner, if the Eval is wrong. A Platform admin, if a provider is down |

## How each archetype maps to Substrate

| Archetype | Template | Actors | Suspended | Reached |
|---|---|---|---|---|
| `service` | One per agent version: image, limits, `AGENT_SETTINGS`. Another if [the platform's part](CONTROLLER.md#when-the-platforms-part-changes) changes | `<agent>--v<revision>-<hash>`, as many as `replicas`; one more while a new version is gated | Only by a [Hold](#stopping-something) | `agent-proxy` shares requests among those of the version in `status.revisions.current` |
| `session` | Same, plus a warm snapshot tag | `<agent>--s-<hash of user and session>`, created from the tag on the first message | After `idle:` | `agent-proxy` by session id; the router wakes it |
| `task` | Same | `<agent>--t-<run id>`, one per run | When done, or while it waits for an approval; deleted after `retain` | `agent-proxy` starts it for a person, the controller for a Loop's stage or on `schedule.cron`, `agent-proxy`'s `/trigger` for a webhook; they read `/status` and `/result` |

Actors that `agent-proxy` reaches on the agent's port, not 80, go through the router's `CONNECT`
port (8444). Each actor gets an egress policy built from the platform's addresses and the agent's egress profiles (next section).

## From egress profile to egress policy

The controller builds the policy when it creates an actor, and again when a profile or a grant changes. [A right that's taken away](CONTROLLER.md#when-a-right-is-taken-away) leaves running actors too:

1. **Start** with the platform's own addresses, [the identity broker](IDENTITY-BROKER.md) (with proof of the sandbox added), the Org's trace store (with the Org's key added)
   and, for `session` and `task`, `agent-proxy`. An agent can't reach the gateways or the identity provider itself.
2. **Collect** the profiles the agent names. Each must be in the Org's `defaultEgress` or granted to the
   agent in the AccessPolicy.
3. **Fill in** `{agent}` with the agent's name, and **check**, and refuse to deploy on any failure:
   - every host is a full hostname: no IP addresses, no `localhost`, no dot at the end. Nothing that ends in `svc`, `local`,
     `localhost` or `internal`, unless the profile is marked `internal: true` by the security owner. The schema checks this, so CI does too;
   - with `internal: true`, a host in the cluster is a Service in the agent's own Org, never another Org's or the platform's;
   - no wildcard (`*.example.com`) on a rule that adds a credential, since every matching host
     would receive it;
   - `https` only; plain `http` is allowed only with `internal: true`, to such a Service;
   - every credential's Secret exists in the controller's namespace, and names [the Org](CONTROLLER.md#who-puts-a-key-where) and each host of the rule.
4. **Merge** the rules into one list. The same host in two profiles with different credentials is
   an error.
5. **Translate** each rule into Substrate's `EgressRule`:

   | Profile | Substrate egress policy |
   |---|---|
   | `https: { hosts, ports }` | `https: { hostnames, ports }` (port 443 unless given) |
   | `credential: { header, prefix, secret: <name>/<key> }` | `effects.replace_headers: { header, prefix, credential_uri: ate-secret://k8s.io/default/<org>/egress/<copy> }`, where `<copy>` is [the controller's copy](CONTROLLER.md#the-key-of-an-egressprofile) of the key for that host |
   | `http: { hosts }` (`internal` only) | `http: { hostnames }` |

6. **Apply** it with `CreateActorEgressPolicy` on a new actor, or `UpdateActorEgressPolicy` on
   every running actor of the agent. Substrate leaves open connections as they are, so if the policy takes something away, the controller [replaces those actors](CONTROLLER.md#connections-that-stay-open) too.

Substrate's egress gateway then terminates each HTTPS connection, checks its hostname against the
policy, and adds the credential when the request carries that header. Everything else is
refused. Because it matches names rather than addresses, gateways behind a CDN's shared
addresses can be allowed precisely, which a Kubernetes NetworkPolicy can't do. For the credential
to be read, the Secret's namespace must be granted to the atespace in Substrate's
`k8s-credential-provider-namespace-policy`, limited to Secrets labelled
`loopstrata.org/credential: "true"`. The controller
[restarts the provider](CONTROLLER.md#org) for a new Org, so that it knows which list is in force.

A credential is added for a whole host, since a rule has no path. [What that means](CONTROLLER.md#secrets) for the traces' key.

## Running generated code

```mermaid
sequenceDiagram
    participant A as agent (sandbox)
    participant S as identity broker
    participant M as tool gateway
    participant C as code sandbox
    A->>S: code.run(code, input) at MCP_URL
    S->>M: the same call, with the user's token exchanged for the tool gateway
    M->>M: user, agent and role granted code.run? (AccessPolicy)
    M->>C: run, as this user and agent, in this session
    C->>C: own sandbox and allow-list
    C-->>M: output
    M-->>S: output
    S-->>A: output
```

With [`route: direct`](API.md#skipping-the-gateway) the broker calls the code sandbox itself:

```mermaid
sequenceDiagram
    participant A as agent (sandbox)
    participant S as identity broker
    participant C as code sandbox
    A->>S: code.run(code, input) at MCP_URL
    S->>C: the same call, with the user's token exchanged for the code sandbox
    C->>C: token valid, and user, agent and role granted code.run? (AccessPolicy)
    C->>C: own sandbox and allow-list, as the Tool says
    C-->>S: output
    S-->>A: output
```

- **The controller gives the code sandbox its part of the AccessPolicy,** and the Tool's settings: hosts, time limit and how long data is kept.
  None of these is taken from the call, which an agent could forge. Nor is whose data it is: that's from the token.
- **The broker learns the route from the controller,** so it lists `code.run` among the gateway's tools, for agents whose `needs` name the Tool.
- **Taking a right away** counts as `Published` only once the code sandbox has the new version too.

### On Substrate

With a `substrate` provider in `use.code`, the code sandbox above is the layer's own **code service** and the sandboxes it starts:

- **One sandbox for each Tool, user, agent and conversation,** `code--c-<hash of them>`, in the Org's atespace. The user, the agent and the Org are from the
  token. The conversation's id is from the call, so a wrong one can only reach the same user's other sandboxes with that agent.
  With `keep: none` there's a new one for every call, deleted afterwards.
- **It starts from a warm snapshot** of the code image, is suspended after `idle`, woken by the next call, and deleted after `retain`.
- **It can reach the Tool's `hosts` and nothing else:** not the gateways, the identity provider or `ateapi`. No credential is added for it, and it
  holds no token.
- **A crash loses its files since it was last suspended.** The call fails, saying so, and isn't repeated. The next one starts from the last snapshot.
- **The code service** accepts calls from the tool gateway and, with `route: direct`, from the identity broker. It may create and change only
  actors named `code--c-…`; Substrate's authorization is per atespace, so the service has to keep to that itself.

### On Akamai Functions

The sandbox's own endpoints [don't authenticate callers](https://github.com/spinframework/spin-code-sandbox#deployment-model), and take the hosts and the sandbox's id from the call. So it stays
private, behind a front component of the layer's that checks the caller and fills both in. That's true with either route.

The agent's egress profile never names the code sandbox, and the code never runs in the agent's
sandbox. The data the code works on is what the agent passes in: anything the user may see, since
the agent fetched it with the user's token.

## Protecting what's exposed

An agent is reached from outside, and what's said to it can hold personal data. Three layers protect it, and **none replaces the sign-in**: the user's token still decides who may use an agent.

```mermaid
flowchart LR
    people(["people,<br/>in a browser"]) --> edge
    clients(["A2A clients,<br/>other agents"]) --> edge
    edge["edge<br/>bots, attacks, floods"] --> proxy["agent-proxy<br/>token, role, Holds"]
    proxy --> agent["agent<br/>(sandbox)"]
    agent --> aigw["model gateway<br/>Firewall for AI, masking"] --> models["models"]
    agent --> mcpgw["tool gateway<br/>masking"] --> tools["business APIs"]
    agent -. "not masked" .-> traces["trace store"]
    proxy -. "not masked" .-> history["history"]
    mcpgw -. "not masked" .-> memory["memories"]
```

| Layer | Stops | Set in |
|---|---|---|
| **The edge,** in front of `agent-proxy` | Bots, floods, web attacks | Its own product, at installation. It isn't a resource |
| **`agent-proxy`** | Anyone without a valid token of the agent's own Org and a role, and agents on [Hold](API.md#hold) | AccessPolicy, Hold |
| **The gateways** | Prompt injection and harmful answers; personal data and secrets on their way to a model or back | The gateway driver's [`firewall` and `masking`](REFERENCE.md#gateways-akamai-ai-api-manager). agentgateway's driver has neither yet |

None of this is built.

### The edge

Any product that forwards HTTP can stand there, such as a web application firewall with bot protection ([some of them](VENDOR-MAP.md#around-the-platform)). It must:
- **Be the only way in.** `agent-proxy` accepts users' connections from it alone, by a client certificate or a private link. The controller has [a port of its own](AGENT-PROXY.md#the-address-for-the-controller). Otherwise anyone who finds the address goes round it.
- **Tell programs from browsers.** An A2A client can't run a page's script or solve a challenge, so a rule made for browsers blocks it. Challenge only the pages people use. For agents' addresses, use
  the token, limits for each client, and a list of known ones.
- **Not hold back or cut off an answer.** Nothing may come for as long as [the longest request](AGENT-PROXY.md#streaming-and-time), 5 minutes at most. The gateways inside the cluster [keep to this too](../.claude/skills/driver-agentgateway/SKILL.md#copies-that-come-and-go) when a copy stops.
- **Never repeat a `POST` by itself.** The agent could act twice. Many such products repeat a request that failed, unless that's switched off.
- **Not log bodies or tokens.**

### Masking

The gateway looks for patterns, such as a card number or a national ID, and replaces each with its type. **It doesn't find names or street addresses.** It's off unless it's set, because it changes what
an agent reads:
- **What's masked is gone for the agent too.** If emails are masked and orders are found by email, the agent can't find the order. The arguments of a tool call are part of a model's answer, so they're
  masked with it.
- **It's one setting for each gateway,** so for all its Orgs. An Org that needs another has a gateway of its own ([`use`](API.md#org)). A setting for one agent would need a new field.
- **`monitor` first.** It only reports, so it shows what would be masked before anyone depends on it.

### What the gateways don't see

| Kept in | It holds | Today |
|---|---|---|
| **The trace store** | Steps, sent by the agent itself. [Not what was said](AGENT-GUIDE.md#traces), unless an agent breaks the contract or an Eval with test users needs it | Unmasked. An OpenTelemetry Collector in front can mask, with its [redaction processor](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/processor/redactionprocessor). **Not designed:** an Eval would then grade masked text |
| **[The audit record](#the-audit-record)** | Calls, or whole conversations, as the Org chose | Unmasked, and encrypted. Read only with a role and a reason |
| **The history** | Every turn, as it was said | Unmasked, since a session goes on from it. Protected by who may read it, and by `retain` |
| **Memories** | What agents chose to keep | Unmasked. The same |
| **The cluster's logs** | Everything an agent prints, copied by Substrate | Unmasked. [The guide](AGENT-GUIDE.md#personal-data) forbids personal data there |

Nothing checks that each agent follows the guide. So give both stores the same protection as customer data.

## What it costs: FinOps

FinOps is the practice of making people responsible for what they spend on cloud services. Its question here is: "What does each result cost, who owns that cost, and is it worth it?" Loopstrata knows the customer, the
agent and the purpose of each model call, so it can answer this. **Today only the fields for prices and budgets exist. Nothing measures yet.**

### What costs money

| Cost | Who can lower it | How we know it |
|---|---|---|
| Model tokens | The agent's team: the model, the prompt, fewer calls | [Usage](#usage), from the model gateway |
| Evals: each release and each `cron` calls real models | The agent's team: fewer cases, a longer interval | Usage, with the purpose `eval` |
| Sandboxes: a `service` runs all the time, a `session` is suspended when idle | The agent's team: the archetype, `replicas`, `idle` | Not from Loopstrata. [OpenCost](https://github.com/opencost/opencost) may show it. Not checked with Substrate |
| Shared parts: gateways, cluster, stores | The Platform admin | The same |

### The three phases

| Phase | The question | With |
|---|---|---|
| **Inform** | Who spends what? | Usage and prices, for each Org, agent and purpose |
| **Optimize** | Where is the waste? | An Eval tests a cheaper model on the same cases, so a team sees the saving and the pass rate together |
| **Operate** | Who acts, and when? | [Budgets](API.md#budgets), a warning before the limit, and [an owner for each cost](#who-is-responsible) |

### Usage

A model gateway's driver with the feature `usage` reports one row for each day, Org, agent or service, model and purpose:

| In a row | Note |
|---|---|
| Requests | Refused calls aren't counted |
| Tokens: input, cached input and output | Output includes reasoning. They're the provider's numbers, since those are on its bill |
| Cost | Counted by the gateway at the time of the call, with the `price` in force then. A later price doesn't change it |

| Purpose | When |
|---|---|
| `user` | A person asked |
| `eval` | The person is a test user of one of the Org's Evals |
| `unattended` | Nobody asked: a scheduled run or a Loop's stage |

- **The gateway measures, never the agent.** An agent's own traces can be wrong or incomplete.
- **The purpose comes from the verified token,** never from a header or the call. An agent could otherwise hide its use in another budget. The controller gives the gateway the ids of each Org's test users.
- **No row names a user.** Who used how much is personal data, and no budget here needs it.
- **Loopstrata keeps no copy.** The console asks the driver. Kubernetes isn't made for numbers that change with each call.

### An Eval doesn't spend the agent's budget

An Eval calls the agent as a user does. If its tokens counted as the agent's, a large Eval could spend the budget, and real users would get the cheaper model. So **what agents use in an Eval counts against the budget of the
service `eval-runner`.** The agent's rights stay the same. Only the budget is another one.

That budget has no `then`: a cheaper model would give another result, and the Eval would test the wrong agent. When it's spent, the run is `Errored`, and the release waits.

### What stays outside

- **Bills.** Loopstrata makes no invoice. It can give its usage to a billing tool, such as [OpenMeter](https://github.com/openmeterio/openmeter) or [Lago](https://getlago.com/docs), best in the open format
  [FOCUS](https://github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS_Spec/blob/v1.5/CHANGELOG.md), which has AI models since version 1.5. This export isn't designed.
- **The provider's own bill is the truth.** Our cost is an estimate: a provider can have discounts, a price for writing to its cache, or other units. Compare the two each month.

### Later: the cost of a result

A [Loop](API.md#loop) has a target that's measured. With the usage of its runs, the console could show "0.40 for each refund that was checked", and not only a number of tokens. A process owner needs that number to decide if
the process is worth its cost. It needs the Loop's name in the purpose, and comes after Loops.

## Releasing a service

```mermaid
sequenceDiagram
    participant D as Agent's team
    participant G as git + Argo CD
    participant C as controller
    participant A as ateapi
    participant E as Evals that block
    D->>G: commit the Agent with a new image
    G->>C: Agent changed
    C->>C: identity, grants, gateways ready?
    C->>A: template for revision 2, actor my-agent--v2 and its egress policy
    C->>A: resume, wait for /readyz
    C->>E: run against my-agent--v2 (named directly)
    alt all pass
        C->>C: status: v2 is current, and agent-proxy sends to it from now on
        Note over C: waits until agent-proxy sends nothing to v1,<br/>and v1's requests have finished
        C->>A: delete my-agent--v1, keep its template
        C->>E: start the Evals that only report
    else one fails or errors
        C->>A: delete my-agent--v2
        Note over C: v1 never stopped serving, and GatePassed is false, with the failures
    end
```

With `replicas`, the Evals run against one candidate; the others are created once it passes, before
it takes the traffic. [CONTROLLER.md](CONTROLLER.md#releasing) has each step, and what happens if the controller stops after it.

Releases keep no state outside git, Substrate and the Agent's status. To roll back, revert the commit: a
revision that passed and served returns from its kept template, without its Evals
([API.md](API.md#going-back)). Only Loops and approvals need a database (below).

## Stopping something

`agent-proxy` and the controller both watch [Holds](API.md#hold). The proxy refuses new messages and runs at
once, even if the controller is down; the controller then suspends the sandboxes that are already running.
The gateways aren't involved, so nothing waits for a deploy.

## Running an eval

A `cases` Eval is the demo's `agent/gate.py`: the controller asks each question as its user and checks
the answer in code. (The demo's golden cases also need the agent to report its answer as verified, which
its `/ask` returns and an A2A reply doesn't yet.) A `conversations` Eval is a run of its framework, here METIS, in a sandbox of its own:

```mermaid
sequenceDiagram
    participant C as controller
    participant E as METIS (sandbox)
    participant P as agent-proxy
    participant A as agent revision tested
    participant L as Langfuse
    participant G as model gateway
    C->>E: start, with the specification and the revision to test
    loop each task and trial
        E->>G: persona model: what does this person say next? (as eval-runner)
        E->>P: message, as the persona's test user
        P->>A: the same, to that revision
        A-->>L: trace of the turn
    end
    E->>L: read the conversations' traces
    E->>G: judge model: does it meet each criterion? (as eval-runner)
    E-->>C: report.json
    C->>C: minPass, mustPass, nothing errored? then the Agent's status
```

- **No model key.** METIS, the first eval driver, wants an OpenAI-compatible address and a fixed key, and the model gateway takes
  only identity tokens. The [identity broker](IDENTITY-BROKER.md#as-whom-a-call-is-made) closes the gap: METIS calls
  its address with a placeholder key, and the broker adds `eval-runner`'s token.
- **Real users.** METIS's own HTTP runner sends one credential for a whole run. The layer's runner
  signs each persona in as the test user its `metadata.user` names, and speaks A2A. It grows out of the
  demo's METIS runner.
- **Only the layer's code.** A METIS specification names Python classes to load, for the runner and
  each grader. The controller refuses a specification whose runner isn't the layer's or whose graders
  aren't in `metis.library.graders`, so a change to a specification can't run new code.
- **The verdict is the controller's.** METIS's report says it makes no release decisions, and its
  report command succeeds whatever the scores. The controller reads `report.json` and applies
  `minPass` and `mustPass`.
- **A sandbox of its own for the agent too.** METIS grades what was said, and agents leave that out of their traces. So a `conversations` Eval tests a sandbox made for it, of the same revision, with
  `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT=SPAN_ONLY`. Only the Eval reaches it, as test users.
- **A specific revision.** `agent-proxy` lets only the controller name a revision to talk to, and marks
  the request as an eval in [its id](AGENT-PROXY.md#the-requests-id), so that the audit record leaves out what's said. [Usage](#usage) knows an Eval by its test users. How the framework's sandbox names a revision [isn't designed yet](AGENT-PROXY.md#not-designed).

None of this has run: the demo's specification and runner were checked offline only.

## Running a Loop

```mermaid
sequenceDiagram
    participant C as controller
    participant D as state
    participant M as tool gateway
    participant A as ateapi
    participant P as agent-proxy
    participant H as person in escalate.to
    C->>D: new run, once no Loop with its scope is running
    C->>M: measure the targets, as loop-runner
    loop until the targets are met or the budget is spent
        C->>A: stage 1: a run of its agent, acting as itself
        A-->>C: done, with its result
        C->>D: result, and waiting, since the stage has a pause
        H->>P: accept, again or stop, with their own token
        P->>P: role in escalate.to?
        P->>D: decision, by whom and when
        C->>A: stage 2: a run of its agent
        C->>M: measure the targets
    end
    C->>D: done, or ask the people in escalate.to
```

The controller runs the Loop; no model decides what comes next. It writes each step to `state`
before taking it, so after a restart it continues from the last one.

## Approving a call

When a run nobody asked for calls an operation listed in the AccessPolicy's `approvals`:

1. The tool gateway refuses the call: an approval is needed.
2. The identity broker sends the operation and its exact arguments to `agent-proxy`, which records the request
   in `state`. The controller suspends the sandbox while it waits.
3. Someone with a role in `approvals.<operation>.by` sees the operation, arguments and run, and
   approves or refuses through `agent-proxy` with their own token.
4. On approval, the sandbox is woken. Its call was cut off, so the agent makes it again. The broker finds the approval at
   `agent-proxy`, and adds it to the call: signed, valid for a minute, for this agent, operation and hash of the arguments.
5. The gateway checks the signature, the expiry, and that the agent and arguments match, then forwards
   the call with the approval's id as an idempotency key. The business API must refuse a repeated key,
   since the gateway keeps no record of approvals already used.

The gateway does the enforcing, so neither an agent nor a Loop can skip it. `state` keeps who decided,
when, and on what. **None of this is built or tested.** Still open: how people are told something is
waiting for them, how an agent learns that it must make the call again, how a webhook's caller proves who it is, and
[the other gaps for work that nobody watches](../ROADMAP.md#gaps-to-close-first).

## Starting a session

1. A message arrives at `agent-proxy` with the user's token and a session id. The proxy checks the
   token (issuer, the agent's audience, expiry) and that the user's role may use the agent.
2. It computes the actor name from the user and session. If the actor doesn't exist, it creates it
   from the agent's warm snapshot tag, so the agent doesn't start cold. That took [about 0.6 seconds](CONTROLLER.md#answered) with a small test image.
3. It records the message in `history`, then forwards it through the router. A suspended actor is woken first. The
   reply is recorded before it's returned.
4. The message carries an id with the user's token sealed in it. With it, the [identity broker](IDENTITY-BROKER.md) does the exchanges for the
   agent's calls.
5. The controller suspends the actor after `idle`. Its files are kept for the next message.

## When a sandbox crashes

Substrate marks an actor `CRASHED` when its sandbox dies, its worker is lost or it doesn't wake in time. It won't resume
one: first it must be reverted to its last snapshot, and that's left to whoever runs the actor. Here that's the
controller, which watches for crashed actors, and `agent-proxy` when it finds one before that.

```mermaid
sequenceDiagram
    participant U as user
    participant P as agent-proxy
    participant H as history
    participant S as ateapi
    participant A as session's sandbox
    U->>P: message 12
    P->>H: record message 12
    P->>A: message 12
    Note over A: crashes
    P->>H: record turn 12 as interrupted
    P-->>U: failed: the turn was interrupted, send it again
    P->>S: revert to the last snapshot (after turn 9)
    U->>P: message 13
    P->>H: record message 13
    P->>S: resume
    P->>A: message 13, with turns 10 to 12
    A-->>P: reply
    P->>H: record reply 13
    P-->>U: reply
```

- **Nothing is repeated by itself.** A tool may have acted just before the crash, and a snapshot doesn't undo that. The
  agent is told that turn 12 was interrupted, so it can check before it acts again.
- **The missing turns** travel in the A2A message's `metadata`, under `loopstrata.org/history`. The sandbox says which turn it
  saw last, so it gets only those after it. A runtime image adds them to the framework's own history.
- **Without a snapshot,** because it crashed before it was ever suspended, the sandbox is made anew from the warm snapshot
  and gets the whole conversation.
- **A record is written once.** Creating one that exists fails, so two `agent-proxy` replicas can't both take turn 12.
- **A `task`** isn't reverted. Its sandbox is deleted, and a new attempt starts from the goal if it may
  ([API.md](API.md#when-its-sandbox-crashes)).
- **If `history` can't be reached,** `agent-proxy` refuses messages to `session` agents and new runs, rather than taking what it
  can't record.

**A suspended sandbox must be safe too.** By default Substrate says an actor is suspended once its snapshot is on the node, and
uploads it minutes later; if the node goes first, so does the snapshot. So the layer always suspends synchronously, which
returns only once the snapshot is in Object Storage.

**A worker that's going away** (an upgrade, a drained node) sends `SIGTERM` to the agent and leaves it up to 30 minutes, or far
less on a reclaimed spot node. Substrate doesn't suspend the actor itself. The sandbox tells `agent-proxy`, which lets
a session finish its turn, suspends it, and wakes it elsewhere with the next message. A run is suspended where it is and resumed at
once on another worker. Suspended in time, both keep their memory and lose nothing; otherwise it's a crash like any other.

None of this is built or tested.

## What the agent must provide

[The guide for agent developers](AGENT-GUIDE.md#the-contract) has the contract. This is the platform's side of it:

| In the contract | Who uses it, and for what |
|---|---|
| `/readyz` | Substrate, when a sandbox wakes. It says that the agent can take a message. Whether the gateways answer is the broker's to know |
| `/healthz` | `agent-proxy`, to notice [an agent that hangs](#seeing-what-an-agent-does) |
| `Loopstrata-Request` | `agent-proxy` seals the user's token in it, and the [identity broker](IDENTITY-BROKER.md) opens it |
| `Authorization: Bearer none` | Substrate's egress gateway replaces it with proof of the sandbox |
| The A2A card | `agent-proxy` serves it, from the Agent's `card` |
| `SIGTERM` | Substrate, when a worker goes away ([why a `session` mustn't exit](#when-a-sandbox-crashes)) |
| Missed turns | `agent-proxy`, after a crash |
| `/run`, `/status`, `/result` | `agent-proxy` and the controller, to start a run and fetch its result |
| Traces | The Org's trace store. METIS doesn't read Langfuse's `retriever` observations. So a knowledge search must be recorded as a tool, or it would judge policy answers without the policy |

The runtime images provide all of this for framework agents.

## The audit record

A customer complains, or an auditor asks: "What did this agent do, for whom, and who allowed it?" Traces can't answer that, since the agent writes them itself. The audit record can. It's made outside every sandbox, so no agent can change it or leave
something out, and an agent's developers have nothing to do for it.

```mermaid
flowchart LR
    proxy["agent-proxy"] -- "messages and replies,<br/>if the Org asks for them" --> service
    broker["identity broker"] -- "every call" --> service
    service["audit service"] --> store[("audit record<br/>(a bucket)")]
    auditor(["auditor"]) -- "a question, with a reason" --> service
```

**The Org decides,** with [`audit`](API.md#audit). Nothing is recorded without it.

| `record` | Holds |
|---|---|
| `calls` | Each request and each call to a tool or a model, reads too: when, which agent and revision, for which user, which operation, its result (`allowed`, `failed`, or why it was refused), and the policy's hash |
| `conversations` | The same, with each message, each reply, and what a tool was asked. **This is personal data** |

A request that `agent-proxy` refuses at once is in [the decision log](DRIVERS.md#the-decision-log) only ([why](AGENT-PROXY.md#to-decide)). What a tool *answered* isn't recorded: the business system has that, and the time and the user lead to it. Conversations of Evals aren't recorded either.

| | Logs and traces | Audit record |
|---|---|---|
| **For** | Developers, every day | Risk and audit, when there's a reason |
| **Written by** | The agent | `agent-proxy` and [the identity broker](IDENTITY-BROKER.md) |
| **Holds what was said** | [Never, for real users](AGENT-GUIDE.md#personal-data) | Only with `record: conversations` |
| **Read by** | The agent's team | The roles in `readers` |
| **Kept** | Days | `retain`: a year unless the Org says otherwise |

### From a complaint to an answer

`agent-proxy` gives each request a trace's id, and seals it into the id that the agent passes on. So the same id is in the audit record and the gateways' logs, whatever the agent does. It's in the traces too, if the agent [continues the trace](AGENT-GUIDE.md#what-every-agent-does). The user gets it with the answer.

| The auditor asks | Found in |
|---|---|
| What was said? | The audit record, with `conversations` |
| Which data did the agent read, and what did it change? | The audit record, then the business system |
| Who approved it? | The [approval's record](#approving-a-call), in `state` |
| Which version ran, and who let it in? | The revision in the record, then git |
| Was it allowed to? | The policy's hash, then git |

### Rules

- **One service holds the bucket's key:** the audit service. `agent-proxy` and the broker can only add a record. They can't read, change or delete one.
- **No record, no answer.** If a record can't be written, `agent-proxy` refuses the message, and the broker refuses the call. A message is recorded before it reaches the agent, and a reply before the user gets it. A reply that's sent as a stream
  is recorded as far as it was sent.
- **To read, a person signs in, has a role in `readers` and gives a reason.** They ask for a user, an agent, a time or a trace's id. Each question is recorded too, with who asked and why, and the Org's security owner can see it.
- **A Platform admin can't read it.** Nor can the controller, which only tells the service how long to keep what.
- **Each Org's records are encrypted with a key of their own.** When an Org is deleted, so is its key, once the last record's time is over.
- **The security owner approves each change of `audit`.** Switching it off stops new records only. A shorter `retain` doesn't shorten what's already kept, so nobody can make evidence go away like that.
- **It has a bucket of its own.** One that keeps the history too is refused, since more parts hold that key.

### Before you switch on `conversations`

- **Ask whether you may, and whether you must.** The law can require such a record in one place, and forbid it in another. We checked no law.
- **Tell people** that what they write is recorded, in the front end they use.
- **Start with `calls`.** It answers who did what, and often that's enough.

### Not designed yet

- **Proof that no record was removed.** A bucket that locks objects would give it, if yours can do that.
- **Erasing one person's records** before their time, where a law asks for it and no other law forbids it.
- **Keeping records longer** for one case, such as a court's.

**None of this is built.**

## Seeing what an agent does

**The controller can know how an agent runs, and not what it says or thinks.** Substrate, the gateways and `agent-proxy` each see a part from outside, so nothing has to be added to the agent. Only its own traces show its steps.

```mermaid
flowchart LR
    subgraph sandbox["sandbox"]
        agent["agent"]
    end
    proxy["agent-proxy"] -- "who doesn't answer<br/>/healthz" --> controller
    ateapi["ateapi"] -- "running, suspended, crashed" --> controller["controller"]
    controller --> status["status, Events, metrics"]
    sandbox -- "CPU, memory, output" --> logs["platform's logs and metrics"]
    sandbox -- "each call" --> gw["broker and gateways:<br/>usage, decision log"]
    sandbox -- "each host" --> egress["egress gateway's log"]
    agent -- "steps, in its own words" --> traces["trace store"]
```

| Question | Answered by | Can the agent fake it? | Does the controller read it? |
|---|---|---|---|
| Does it run? Why did it crash? | `ateapi`: the state, and the reason for a crash | No | Yes, every 15 seconds |
| Does it hang? | `agent-proxy`, with `/healthz` | It could say that it's well. It can't hide a request that's late: the proxy's metrics count those | Yes |
| How much CPU and memory does it use? | Substrate's workers: a record for each sandbox, every minute | No | No: it goes to the platform's metrics |
| Which models and tools does it call? What was refused? | The identity broker and the gateways: [usage](#usage) and [the decision log](DRIVERS.md#the-decision-log) | No | No: the security owner reads it |
| Which hosts does it reach? | Substrate's egress gateway: a line for each connection | No | No: it goes to the platform's logs |
| Which steps did it take, and why? | Its [traces](AGENT-GUIDE.md#traces) | **Yes.** It writes them itself, and can leave something out | No |
| What was said? | [The audit record](#the-audit-record), if the Org asks for it. The [history](API.md#history) too, for `session` and `task` | No | Not the audit record. The history only to go on after a crash |

**The same two names join them:** the sandbox's name and the trace's id. A sandbox of a `session` is named after a hash of its user and session. That stands for a person, so treat these records as personal data too.

**Why the controller reads no text:**
- **It has many rights.** What an agent prints can be written by an attacker. The controller must not act on it.
- **Status is for many readers.** A message that's copied there reaches people who may not read the conversation.
- **It doesn't need to.** To start, stop or replace an agent, it needs states, counts and times.

**It can't see inside the sandbox.** Substrate has no call to look into a running one, and gVisor hides its processes from the node. So two things stay unseen unless the agent's traces show them: what it works out without a call, and why it chose a step.

### An agent that hangs or exits

Substrate reports a sandbox that dies, and the controller replaces it. **It doesn't report an agent's process that exits or hangs while its sandbox stays up:** the sandbox still counts as running. It writes a log line for
one that exits, and doesn't change its state.

So `agent-proxy` asks `/healthz` of each sandbox that it sends requests to, every 15 seconds. After three failures it sends a `service`'s requests to another replica, and the controller replaces the sandbox as if it had crashed. It asks
only those that the controller says it has started, since a request [starts or wakes](AGENT-PROXY.md#health-checks-of-agents) any other. A run that hangs ends at `task.timeout`.

### Switched on at installation

| In Substrate | So that |
|---|---|
| `OTEL_LOGS_EXPORTER=otlp,console` and an address for its telemetry | The states and the use of each sandbox reach the platform's store, and none is lost if that is down |
| No level below `INFO` for its parts | Their logs don't grow with details of requests |

Give the store of an agent's output the same protection as customer data, and a short time to keep it. [The guide](AGENT-GUIDE.md#personal-data) forbids personal data there, but nothing can check every image.

What's said here of Substrate was read in the docs and code of 1.0.1 and 1.1.0 on 16 Dec 2026. Two things were also run with 1.0.1: a worker's usage records and a sandbox's changes of state [arrive at a collector](CONTROLLER.md#answered), and `/healthz` wakes a suspended sandbox. **Of our part, the health checks and the replacement are built,** and [ran on a cluster](../tests/two-customers/README.md#results). The rest isn't.
