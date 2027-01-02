<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Roadmap

**Loopstrata is an open platform for running AI agents for business processes.** An agent can come from any vendor, and use any framework or language. Each product that the platform uses, such as sign-in or a model service, plugs in through a [driver](docs/DRIVERS.md). So no part is tied to one vendor.

This page says what each release must achieve, and how we see that it does. It has no dates: a release starts when the one before it works. The details of each are in the design documents that it links to.

## Where it is today

The API, its checks and a [console over a simulated platform](src/console/README.md) exist. So does [an MCP server](src/assistant/README.md) that checks the resources which an AI tool writes. The [controller](src/controller/README.md) sets up a platform and its customers, with their models, tools and rights. It also starts agents. Its first drivers are begun. **Only a test agent has run,** [on a test cluster](tests/two-customers/README.md#results). No release can run an agent yet. [CHANGELOG.md](CHANGELOG.md) says what each release added.

## Releases

Each release is [a milestone on GitHub](https://github.com/sachiachar/loopstrata/milestones), with its issues. **The goals of a release decide what's in it.** An issue goes in a milestone only if it helps to meet one of that milestone's goals. Work on the project itself, such as documents and how we work, goes in the milestone that is open.

| Release | Goal | State |
|---|---|---|
| [0.1.0](#010) | People can read the design and try it | Released on 17 December 2026 |
| [0.2.0](#020) | A customer is set up fully, with its own sign-in, gateways, tools and rights | Released on 27 December 2026 |
| [0.3.0](#030) | The first agent runs, and answers a customer's users within limits | Open |
| [0.4.0](#040) | Agents are tested before they serve, recorded for an audit, and can be stopped at once | Planned |
| [0.5.0](#050) | Agents search a customer's own documents | Planned |
| [1.0.0](#100) | A platform team can install, run, upgrade and remove Loopstrata without help | Planned |
| [Later](#later) | Long work, work on a schedule, and business processes with goals and approvals | No release number yet |

Other documents call release 1.0.0 *version 1*, and the parts of *Later* v2, v3 and v4. The build steps that the releases name are those of [the build order](docs/CONTROLLER.md#the-order-to-build-it-in).

### 0.1.0

**Goal:** people can read the design and try it.

**Goals**
1. A reader sees every kind, field and rule of the API, and can check their own resources against them.
2. A person tries the console on a simulated platform, with no cluster.
3. The controller sets up a platform and a customer's space, with stand-ins for the products.

**Done when:** these were met on 17 December 2026. [The release notes](CHANGELOG.md#010-17-december-2026) say what it has.

**Details:** build steps 1 and 2a, and a part of 2b.

### 0.2.0

**Goal:** a customer is set up fully, with its own sign-in, gateways, tools and rights.

**Goals**
1. A Platform admin adds a customer. The customer's people sign in, and reach only their own customer.
2. A customer's agents can reach models and tools only through the platform's gateways. The gateways allow only what the customer's access policies grant.
3. Each customer gets its own place for traces.

**Done when:** these were met on 27 December 2026. [The release notes](CHANGELOG.md#020-27-december-2026) say what it has.
- The controller sets up two customers on a real cluster, with real products for sign-in, gateways and traces.
- Tests show that one customer's people, tools and traces never reach the other's.
- A call that no access policy allows is refused, and a test shows it.
- When a right is taken away, the gateways refuse the next call. The status says whether this is confirmed, or only expected.

**Adds:** the drivers for sign-in, the gateways and traces. The loops for tools, access policies and gateways. A way for AI tools to describe, read and check resources.

**Not in it:** agents for a customer's users. Only a test agent ran.

**Details:** build steps 2b and 3.

**What was built,** in tests:
- The drivers are begun: Keycloak for sign-in, agentgateway for the gateways, and Langfuse for traces. Keycloak's and Langfuse's ran with the real product. Keycloak's also keeps an account for each agent. agentgateway's ran on kind.
- The gateways' loop ran with agentgateway's driver, [on kind, with a real Keycloak and two customers](tests/agentgateway/README.md#the-joint-run). Only Models were tried.
- Two customers were set up [on a real cluster](tests/two-customers/README.md#results), with Keycloak, agentgateway, Langfuse and Substrate together. One customer's users, models, tools and traces never reached the other's. A test played the agent at first. Later [a test agent](tests/two-customers/README.md#results) ran.
- agentgateway's driver serves OpenAPI Tools, each through a small gateway of its own. It ran [with the controller, for two customers](tests/two-customers/README.md#results). [Admission policies](docs/CONTROLLER.md#what-the-admission-policies-refuse) limit what the controller may start for them.
- Tools with an MCP server behind them ran there too, with a stand-in for the MCP server. An agent reads the Tool's own descriptions in place of the server's, where the Tool has them.
- The loops for tools, access policies and the gateways are built. An accepted access policy goes into `policy-<org>`, and the gateways' loop deploys its rights.
- [The MCP server](src/assistant/README.md) lets an AI tool describe, read and check resources. It saves nothing.

### 0.3.0

**Goal:** the first agent runs, and answers a customer's users within limits.

**Goals**
1. A team releases an agent from any image that meets [the agent contract](docs/AGENT-GUIDE.md). The customer's users can talk to it.
2. The agent acts only as the user who signed in. It holds no model key, API key or user's token: the [identity broker](docs/IDENTITY-BROKER.md) adds the token outside the sandbox.
3. A new version of an agent replaces the old one, and no request fails.
4. The gateways hold each user to a limit, and each customer to a budget of model tokens for each day.

**Done when**
- An image with no Loopstrata code in it answers a signed-in user.
- A test shows that the sandbox holds no key and no token.
- A user of another customer is refused.
- A release, a crash and a right that's taken away each have a test. After a right is taken away, no running sandbox keeps it.
- A user over the limit and a customer over its budget are refused, by the real agentgateway.

**Adds:** agents that answer requests, the identity broker, the proxy in front of each agent, and versions of an agent.
Also limits and daily budgets in agentgateway's driver. They're built, with [a shared counter](docs/decisions/0016-shared-counter-for-limits.md). They [ran on a cluster](tests/agentgateway/README.md#limits-on-a-cluster) with the driver alone, and [with the controller's loops](tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies). The example customer, Acme, uses agentgateway too.

**Not in it:** tests before a release, the audit record, documents, and work that runs for a long time. Answers come whole, not streamed.
Masking isn't in it either: **with agentgateway, personal data that a user types goes to the model service as it is.** It comes in [0.4.0](#040).

**Details:** build step 4.

### 0.4.0

**Goal:** agents are tested before they serve, recorded for an audit, and can be stopped at once.

**Goals**
1. A new version of an agent serves only after its tests pass. The security owner can require tests that the agent's team can't remove.
2. A customer that asks for it gets an [audit record](docs/ARCHITECTURE.md#the-audit-record): who did what, and when. The agents can't change it.
3. The security owner stops one agent, or all the agents of a customer, at once.
4. agentgateway's driver masks or refuses the personal data that its settings name, such as card numbers. Where it can't, it refuses the settings, with the reason.
5. A recorded demo shows an agent at work. It says what is a stand-in.

**Done when**
- A version that fails its tests doesn't serve, and the version before it goes on serving.
- A test finds a call in the audit record, and shows that an agent can't change or delete it.
- A stop ends what is running, and not only what starts next.
- A test shows that a card number in a prompt doesn't reach the model service.
- A call that asks for a streamed answer is refused where the answer is masked.
- The demo shows an agent that answers, a search of its sandbox that finds no secret, a host that is refused, and a card number that is masked.

**Adds:** the audit service, tests as the gate before a release, going back to the version before, stopping agents, masking in agentgateway's driver, and the demo.

**Not in it:** tests over whole conversations. They come [later](#later).

**Details:** build steps 5, 6 and 7.

### 0.5.0

**Goal:** agents search a customer's own documents.

**Goals**
1. A customer's team adds a set of documents, and its agents search them.
2. An agent finds only the documents that its customer gave it.

**Done when**
- A test shows that a search never returns another customer's documents.
- An agent that has no grant for a set of documents is refused.

**Adds:** knowledge bases, each with its own search address.

**Not in it:** a customer's own model for the search. The knowledge base uses its own until the platform can [give it a token safely](docs/CONTROLLER.md#a-knowledge-base-and-the-model-gateway).

**Details:** build step 8.

### 1.0.0

**Goal:** a platform team can install, run, upgrade and remove Loopstrata without help.

**Goals**
1. A platform team installs Loopstrata from git on an empty cluster. It adds customers, and their agents answer.
2. The team upgrades Loopstrata, and goes back a version, while agents answer.
3. The team deletes an agent or a customer, and nothing of it remains.
4. The team sees from metrics that the platform works.

**Done when:** all the checks in [When version 1 is stable](docs/CONTROLLER.md#when-version-1-is-stable) pass. In short:
- the tests pass 20 times in a row, and every refusal has a test;
- an upgrade and a downgrade fail no request;
- it runs for two weeks, and nobody corrects its state by hand;
- it handles [the numbers it's designed for](docs/CONTROLLER.md#how-much-its-designed-for).

**Adds:** deleting, metrics, upgrades and going back a version.

**Details:** build steps 9 and 10.

### Later

These have no release number yet. Their checks are written when each gets a milestone. They come in this order.

**v2: long work, and what it costs**
- **Goals:** an agent keeps a conversation over many turns, or does a job and stops. A run goes on after a crash. Teams see what each agent costs, and set budgets in money.
- **Adds:** conversations and jobs, with [harnesses](docs/API.md#agent-harness-and-loop) such as coding agents. Their history, and recovery after a crash. A sandbox for generated code, as a tool. Tests over whole conversations, which only report at first. Memory. Usage, prices and budgets ([what it costs](docs/ARCHITECTURE.md#what-it-costs-finops)).

**v3: work that nobody watches**
- **Goals:** agents run on a schedule. A second product for sign-in and for the gateways shows that drivers can be replaced. A ready runtime for one framework means less code for a team.
- **Needs first:** the [gaps](#gaps-to-close-first) marked v3.
- **Not in it:** actions that can't be undone. Scheduled runs can't use them until v4.

**v4: business processes**
- **Goals:** a process owner sets a goal that can be measured. Agents work on it in stages until the goal is met, or a person must decide. An action that can't be undone waits for a person's approval.
- **Adds:** [Loops](docs/API.md#loop), approvals, and a database that keeps runs that wait for days.
- **Needs first:** the [gaps](#gaps-to-close-first) marked v4.

**Not in an order yet**
- **Answers as a stream.** A user sees an agent's answer while it's written, with A2A's `message:stream` over server-sent events. It needs a change of [the agent contract](docs/AGENT-GUIDE.md#the-contract), and a way to [record a stream for an audit](docs/ARCHITECTURE.md#the-audit-record). With a stream, a long answer also keeps its connection open ([why](docs/AGENT-PROXY.md#streaming-and-time)).
- **Voice agents, over WebSockets.** A user talks to an agent, and the agent answers in speech. Voice needs a connection that stays open in both directions. A2A has no such connection, so this is an address of our own. It needs conversations from v2 first. [Its open questions](docs/AGENT-PROXY.md#not-designed) come before a design.
- Moving a customer to another cluster, and keeping its users and settings. Until then, a customer stays in one cluster ([why](docs/CONTROLLER.md#several-clusters)).
- An agent that acts as itself signs in to an outside service with its own identity. It needs no shared key. A [draft standard](https://datatracker.ietf.org/doc/draft-carleton-workload-authz-grant/) may allow this. It waits until the draft is stable. We haven't checked that the products can use it.
- A view in the console for [the risk owner](docs/ARCHITECTURE.md#the-risk-owner): test results, refusals and approvals, and a way to stop agents. It needs [roles for operators](docs/CONSOLE.md#gaps-in-the-api) first.
- A check of the design against the rules of a regulated industry, with a compliance team. No rule or law has been checked yet.
- A new comparison with [similar projects](docs/LANDSCAPE.md).

## Gaps to close first

From v3, agents work when nobody watches. We wrote [examples](docs/API.md#security-risk-and-business-operations), and compared the design with what risk teams need. These gaps came out. None has a design yet, and each starts as an issue.

| Gap | Why it matters | First idea | Before |
|---|---|---|---|
| **Nobody checks who calls an agent's webhook** | Anyone who finds the address could start runs | A signature or a token, checked by the proxy in front of the agent | v3 |
| **An agent that does a job can't have tests** | It works alone, but no test stops a bad version | Run the job on test data, and judge its result | v3 |
| **An action that can be undone needs no approval, and nothing warns about it** | To isolate a server can be undone, but it can still stop a business | Report such actions that scheduled runs can use and that need no approval | v4 |
| **Nobody is told that a decision waits** | The run stops when its time is over, and the work isn't done | [A signed webhook](docs/CONSOLE.md#gaps-in-the-api) for chat and paging tools | v4 |
| **One person can decide twice** | A person with both roles accepts a stage, and then approves its action. Payments often need two people | A rule that two different people decide | v4 |
| **A decision has no reason** | The record says who, when and on what, but not why. An auditor asks why | A reason with each decision, which a policy can make mandatory | v4 |
| **A goal can't use the run's input** | A Loop can measure "no invoice is open", but not "this alert is contained" | Let a goal pass inputs to the check that measures it | v4 |

**To decide, not yet a gap:** approval only above an amount. Now each payment needs a person. Too many requests make people approve without reading. But a rule that approves is [left out on purpose](docs/DATA-MODEL.md#left-out-on-purpose). It stays out until it can be compared with the decisions that people recorded.

**Not planned:** branches and timers in a Loop. Workflow products already have them. They can start a Loop by webhook for the part that needs judgement.

To suggest a change, or take something on, open an issue ([CONTRIBUTING.md](CONTRIBUTING.md)).
