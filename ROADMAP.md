<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Roadmap

What exists today is the schema, its checks in Python and [in Go](src/controller/README.md), and a console over a simulated platform. The controller handles its first four kinds, and has parts of its first two drivers, so no agent runs. These versions come next, in this
order. There are no dates: each starts when the one before it works.

1. **v1, what the 30-minute demo needs:** Platform with the drivers it uses, Org, EgressProfile,
   Model, Tool (OpenAPI), Knowledge, AccessPolicy, and Agent with `service`, in an image that needs no
   wrapper: identity,
   grants, gateways, revisions, `agent-proxy`, and the [identity broker](docs/IDENTITY-BROKER.md), which keeps users' tokens out of the sandboxes; the [audit record](docs/ARCHITECTURE.md#the-audit-record), for Orgs that ask for it; Eval with `cases`, as the gate; Hold, for Agents and the Org.
   Its controller is designed in [CONTROLLER.md](docs/CONTROLLER.md), which also says [when it's stable](docs/CONTROLLER.md#when-version-1-is-stable).
2. **v2:** `session` and `task` (with harnesses), their history in a bucket and recovery after a crash, the code sandbox as a Tool; Eval
   with `conversations`, only reporting at first. Then Memory, with the `okf` driver.
   Usage, prices, and budgets in money with a warning ([what it costs](docs/ARCHITECTURE.md#what-it-costs-finops)).
3. **v3:** one framework's runtime image (Pydantic AI or ADK), then `schedule` on tasks; and a second
   driver for identity and for the gateways, to prove the contract before others build on it.
   Until v4, `irreversible` operations are refused in scheduled runs.
   Some [gaps](#gaps-to-close-first) must be closed first.
4. **v4:** approvals and Loop, with the state database.
   Loop comes this late because it needs the others: its stages are `task` Agents (v2), its `irreversible` calls need approvals, and its runs can wait for
   days, so the database keeps them. Simple regular work doesn't wait for it: `schedule` comes in v3.
   More [gaps](#gaps-to-close-first) must be closed first.
5. **Later,** in no order yet:
   - moving an Org from one cluster to another without losing its users or its place at shared providers. Until then an Org stays in one cluster, and a cluster can
     have many Orgs ([CONTROLLER.md](docs/CONTROLLER.md#several-clusters));
   - letting an agent that acts as itself sign in to an outside service with its own identity, not a shared key. The candidate is the
     [Workload Authorization Grant](https://datatracker.ietf.org/doc/draft-carleton-workload-authz-grant/) (WAG), an early IETF draft. The tool gateway would present the
     grant, so the agent still reaches only the platform's own addresses. A call for a user doesn't change. This waits until the draft is more stable, and a real
     service accepts a grant from an issuer of our own. We haven't checked that Casdoor can issue one, or that a gateway can present one;
   - [the Risk owner](docs/ARCHITECTURE.md#the-risk-owner) in the console: see the Evals' results, the refusals and the approvals, and create a Hold. It needs
     [roles for operators](docs/CONSOLE.md#gaps-in-the-api) first;
   - checking the design against the rules that banks must follow, with a bank's compliance team. No rule or law was checked yet;
   - comparing with kagent again once its Substrate line is stable ([LANDSCAPE.md](docs/LANDSCAPE.md)).

## Releases

The versions above say what Loopstrata can do. Releases have numbers of their own: **v1 above is release 1.0.0.** The releases before it bring v1 in parts. v2 to v4 come after it, and have no release number yet.

The steps are those of [the build order](docs/CONTROLLER.md#the-order-to-build-it-in). Each release is [a milestone on GitHub](https://github.com/sachiachar/loopstrata/milestones), with its issues. The milestone *Later* holds what has no release yet. The plan can change.

| Release | Build steps | Also |
|---|---|---|
| [0.1.0](CHANGELOG.md#010-17-december-2026), released on 17 December 2026 | 1 and 2a, and of 2b the part for Substrate | The API, its checks and the console |
| 0.2.0 | The rest of 2b, and 3 | The Langfuse driver. The first stage of an MCP server, with which AI tools describe, read and check resources |
| 0.3.0 | 4 | |
| 0.4.0 | 5 to 7 | |
| 0.5.0 | 8 | |
| 1.0.0 | 9 and 10 | |

## Gaps to close first

From v3, agents work when nobody watches. We wrote examples for [security operations](docs/API.md#security-risk-and-business-operations) and for paying invoices, and compared the design with what risk teams in banks need. These gaps came out. None has a design yet, and each starts as
an issue.

| Gap | Why it matters | First idea | Before |
|---|---|---|---|
| **A webhook's caller isn't verified** | Anyone who finds the address could start runs | A signature or a token, checked by `agent-proxy` | v3 |
| **A `task` Agent can't have Evals** | It works unattended, but no test holds back a bad revision | Let Evals run a task against test data, and judge its result | v3 |
| **A `reversible` action needs no approval, and nothing warns about it** | To isolate a production server can be undone, but it stops a business | Report a `reversible` operation that unattended runs can use and `approvals` doesn't list | v4 |
| **Nobody is told that a decision waits** | The run stops when its time is over, and the work isn't done | [A signed webhook](docs/CONSOLE.md#gaps-in-the-api) for chat and paging tools | v4 |
| **One person can decide twice** | With both roles, they accept a stage and then approve its action. Payments often need two people | A rule that the two must be different people | v4 |
| **A decision has no reason** | The record says who, when and on what, but not why. An auditor asks for that | A reason with each decision, which a policy can make mandatory | v4 |
| **A target can't use the run's input** | A Loop can measure "no invoice is open", but not "this alert is contained" | Let a target pass inputs to its operation | v4 |

**To decide, not yet a gap:** approval only above an amount. Each payment now needs a person, and too many requests make people approve without reading. But a rule that approves is
[left out on purpose](docs/DATA-MODEL.md#left-out-on-purpose) until people's recorded decisions can be compared with it.

**Not planned:** branches and timers in a Loop. A workflow or security automation product already has them, and can start a Loop by webhook for the part that needs judgement.

To suggest a change, or take something on, open an issue ([CONTRIBUTING.md](CONTRIBUTING.md)).
