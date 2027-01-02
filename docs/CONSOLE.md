<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The web console: scope, experience and operations

**Status: release 1 is built, with stopping and going back from release 2, against a simulated platform** ([src/console/](../src/console/README.md)). It can also [show a real platform](../src/console/README.md#show-a-real-platform), and then
it only reads. The link to a git host and to an identity provider isn't built. This says what the console should do,
what it should refuse to do, which gaps in the API it found, and what [was decided](#decisions).

## The idea in short

An agent's rollout crosses several owners: its team, the security owner, the API owners, the platform
team. Most of the delay and risk is between them, not in the YAML. So the console's job is to:

1. **Carry a change across its owners**, and always show what it's waiting for and on whom.
2. **Say why**: why an agent isn't live, why a call is refused, what a change would affect.
3. **Make stopping and going back fast**, since people take risks they can undo.

It isn't a YAML editor with buttons, nor another place where the truth lives. Git keeps the desired
state, the controller does the work, and the console is a better way to reach both.

## Who uses it

| Person | Comes to | Must never need |
|---|---|---|
| **Agent's team** | Define an agent, release it, see why it fails, improve it | Kubernetes, or to know which gateway does what |
| **Security owner** | Decide on requested rights, see who can do what, stop something | To read a whole policy file to judge one line |
| **Process owner**, support staff | Accept a Loop's stage, approve a call | To know what an Agent resource is |
| **API and content owners** | See who uses their Tool or Knowledge before changing it | To ask around |
| **Platform admin** | Keep providers healthy, add Orgs, replace a model everywhere | To open each Org in turn |
| **Org admin** | See what their Org's roles may do, before they give someone a role | To see another Org |

People who chat with agents aren't in this list: they use their own front end. Neither is the cluster admin, who works on Kubernetes itself. [How the three admins differ](ARCHITECTURE.md#three-admins).

## What makes this hard to run

What the console has to withstand, and the answer proposed for each:

| Challenge | What it looks like | Answer |
|---|---|---|
| **Many agents** | 5 agents fit on a page; 500 across 40 Orgs don't | Start from what needs attention, not from lists. Search, filters and labels everywhere. Changes to many at once |
| **Change from outside** | A provider changes or retires a model; an MCP server changes its operations; nothing in git moved | Evals repeated on the serving revision, shown as drift. "Used by" for every Model and Tool. Operations found now compared with those declared |
| **Rights pile up** | Grants are added and never removed | Show grants not used lately, and propose their removal |
| **Approval fatigue** | People click *approve* without reading | Show the effect and the exact arguments, never an approve-all, and the share approved within seconds |
| **Runaway cost** | One agent loops all night | Use against budget, with a warning before the limit |
| **Something goes wrong at 2 a.m.** | Nobody knows which commit to revert | One stop button, one way back, and a timeline of what changed |
| **Shared failures** | One provider fails and 60 agents turn red | Group by cause: one incident with 60 agents under it |
| **New vendors and fields** | A driver or field the console has never seen | Forms from the CRDs' and drivers' own schemas; features asked for, never assumed |
| **Audit** | "Who let this agent issue refunds, and when?" | Every change has an author, a reviewer and a reason, and can be exported |
| **Private data** | Traces and approvals contain customers' data | Shown only to roles allowed to see it; a link to the trace store rather than a copy |

## Principles

1. **Definitions change through git.** Saving opens a pull request in the user's name. Work in the console and
   work by hand look the same in history, and the console can be removed without losing anything.
2. **The console has no rights of its own.** It acts as the signed-in person. If they couldn't do it
   elsewhere, they can't do it here. A stolen console isn't a stolen platform.
3. **Agents don't depend on it.** With the console down, agents run and releases continue. Approvals
   go through `agent-proxy`, so they can be given without it.
4. **Every red state says three things:** what's wrong, who can fix it, and the next step.
5. **Show the effect before the change:** which agents, roles and Orgs it reaches, and whether it makes a new
   revision (with Evals) or applies in place.
6. **Never guess.** Show how old a status is, and "unknown" where the platform can't tell. A green light
   nobody measured is worse than none.
7. **Plain words first, YAML one click away,** and always the same content.

## The experience

### Every page: in one window

- **A page fits the window.** On a screen of at least 1100 by 560 pixels, you don't scroll the page to see what's on it. A list shows as many
  rows as there is room for, and the rest comes in pages. Only a long text, such as a YAML file, scrolls, in its own box. Forms and the setup still scroll.
- **The YAML is beside what it describes:** next to an agent's facts and, over a real platform, next to the list in *All resources*. Names, text, numbers and comments have
  different colours. A second tab says what the fields mean, those that the file uses first.
- **The menu has two groups:** *Monitor*, for what happens now, and *Configure*, for what is defined.
- **A list says when it leaves something out.**

A smaller window, such as a phone's, shows the same content as a normal page that scrolls.

### Overview: what needs you, and a picture of the Org

A dashboard, always in the same order, where everything leads to its page:

1. **Four numbers:** agents by state, providers answering, open changes, and releases in the last week.
2. **Needs you,** different for each person: changes to decide, failed releases, providers that don't answer.
3. **The Org as a picture:** who asks, which agents run, and the tools and models they reach through each gateway.
   It's drawn from the live state, so a stopped agent or a failed provider shows where it is. Choosing anything
   shows what it's connected to. With several Orgs, each is a card first.
4. **Recent activity:** releases, changes with who asked and who approved, and stops.

On a phone the picture becomes a list in the same order, without lines.

### Setting up: step by step

An empty platform shows a checklist in place of the dashboard: connect the platform, add an Org, connect a tool
(optional), define an agent, approve its rights. Each step names its owner, and is done when the platform says so, not
when someone ticks it. The platform and Org steps are forms of a few pages with a review at the end, and they make
the same changes in git as everything else.

### An agent: one page

The controller's conditions are already the steps of a release, so they are the picture:

```
 order-support                                 serving v7 · since 9 Dec   [Stop]
 ─────────────────────────────────────────────────────────────────────────
 v8  Identity ✓ ─ Rights ✓ ─ Gateways ✓ ─ Revision ✓ ─ Evals ✕ ─ Live
                                                       │
     2 of 40 cases failed. v7 is still serving; no user is affected.
     • "refund after 40 days": answered yes, must not contain "approved"
     [Open the conversation]  [Compare v7 and v8]  [Fix: edit agent]

 Overview · Releases · Rights · Evals · Activity · Sandboxes · YAML
```

### Traces: what an agent did

Every request to an agent, and every run of a task, newest first, for an Org or one agent. Opening one shows its steps in
plain words, each with a bar for when it ran and how long it took: which model was asked, which tool was used, what was
refused and by whom, when a fallback stepped in, and how long a person took to approve. A running one fills in as it goes.

- **Read, not copied.** It comes from the trace store through its driver, and the console keeps nothing. A store that
  only receives (`otlp`) can't be shown here, and the page says so. Langfuse is read through its API (**built**, see
  [the console's README](../src/console/README.md#read-traces-from-langfuse)), and each trace links to its page there.
- **Agents have to send a little more than OpenTelemetry's names:** the role of who asked, or what started the run, and whether a step was
  refused, stopped or failed. `src/console/langfuse.py` lists them. They aren't in [API.md](API.md) yet.
- **The steps are for everyone with a role in the Org. What people and tools said isn't:** only the agent's team and
  the security owner get it, and for others the API leaves it out. See [gap 9](#gaps-in-the-api).

### Defining an agent: one flow, two owners

1. **Image.** Pick a tag; the console pins its digest, as the API takes nothing else.
2. **Kind of work.** "Answers questions", "keeps a conversation", "does a job". This sets `archetype`, and only
   fields that fit it are shown.
3. **What it needs.** Pick tools and models from a catalogue with descriptions, each marked with its
   effect: reads, changes that can be undone, or can't be undone.
4. **How it's tested.** An Eval to pass before it goes live. Skipping this is allowed, and said plainly.
5. **Review.** The effect, then *Request*.

Out come **two pull requests**: the Agent, for its team; and the missing rights, for the security owner. Today
the second is what people forget, and the agent then sits at `Granted: false`. The order they're
merged in doesn't matter: the Agent waits for its rights by itself.

The other ways in are *copy an existing agent* and *paste YAML*.

### Rights: questions, not files

- **"Can a *customer*, through *order-support*, call *orders.issue_refund*?"** Yes or no, and the line
  that decides it.
- **"Who can reach this operation?"** Every role and agent, sets included (`status.agents`).
- **A request, as a difference:** "returns-helper may use orders.get_order_status (read), for
  customer", with the reason its team gave.

### Try it

Talk to the serving revision from its page, **as yourself**, and see each tool call. The calls are real, so
the page says so. It can't pretend to be someone else: test users belong to Evals.

## Operations

Each uses what the API has today, or names the gap it needs closed.

| Operation | Today | In the console |
|---|---|---|
| **Create, change, delete** | Commit | Form or YAML → checks → effect → pull request → followed until live |
| **Request rights** | Edit another team's file | Generated from the Agent's `needs`, with a reason |
| **Release** | Commit, then read conditions | The steps, live, with time spent and the Evals' failures |
| **Go back** | Revert the commit | *Go back to v7*, without its Evals if it passed and served before |
| **Stop an agent** | Create a `Hold` with `kubectl` | *Stop*, at once, with a reason |
| **Stop a Loop** | `suspended: true`, by commit, or a `Hold` | The same two |
| **Approve a call; accept a stage** | Designed in `agent-proxy`, no screen | Inbox, with arguments, run, and time left |
| **Test again** | `cron`, or a new revision | *Run now* on the serving revision; [gap 4](#gaps-in-the-api) |
| **Find out why** | Conditions, traces, gateway logs | One timeline: commits, releases, Evals, provider incidents, stops |
| **Replace a model** | Edit every Agent and policy | "Used by 23 agents" → one change per Org → each agent's Evals decide |
| **Change a Tool** | Ask around | Who uses it, and which would lose a right |
| **Set up the platform** | Write the Platform and Models | A checklist and a form, step by step |
| **Add an Org** | Write four files | A short form |
| **Rotate a credential** | Change the Secret | Which credentials exist, who uses them and whether they work. **Never their values** |

## Gaps in the API

Thinking through the operations found these. Gaps 1, 2 and 8 are closed in the [API](API.md); the others are open.

1. **No emergency stop.** Stopping an agent took a reviewed commit, and taking away its rights a gateway deploy.
   *Closed* by [`Hold`](API.md#hold), the one kind outside git. It can only stop things, never grant or change them,
   so it's a safe exception to "git only".
2. **Going back was as slow as going forward, and could fail.** A revert went through every Eval again, and if the
   model itself had changed, the good old version could fail too.
   *Closed:* a revision that already passed and served returns without waiting for its Evals.
3. **All users at once.** A new revision takes all the traffic once its Evals pass.
   *Proposal, later:* a share of sessions first, chosen by `agent-proxy`. The page should leave room for it.
4. **No way to ask for an action.** "Run this Eval now" and "start this task" aren't desired state.
   *Proposal:* they go to `agent-proxy` with the person's token, like approvals do, not into git.
5. **No usage or cost.** No driver reports tokens, requests or errors.
   *Designed:* the driver feature [`usage`](ARCHITECTURE.md#usage), and a Model's `price`. The pages for them aren't. Without the feature the console says
   "not reported".
6. **No roles for operators.** An Org's `roles` are its users'. Nothing says who is the security owner
   or a Platform admin.
   *Proposal:* map groups from the identity provider to six console roles, per Org or for all. Git's
   own rules (CODEOWNERS) still decide who merges. [The Risk owner](ARCHITECTURE.md#the-risk-owner) is a role in the design, but not in the console yet.
7. **Nobody is told.** ARCHITECTURE.md leaves open how people learn that something waits for them.
   *Proposal:* a signed webhook for a few events, which chat and paging tools can take.
8. **History was thin.** An Agent's status held only the current and candidate revisions.
   *Closed:* it keeps the last ten, with their gate results and times. The console finds their commits in git.

9. **Nobody says who may read conversations.** The console lets the agent's team and the security owner, but that's its
   own rule: whoever has an account at the trace store sees what that store shows them.
   *Proposal:* the roles of gap 6 decide, and the platform gives out accounts at the store accordingly.
10. **A Platform admin approves their own change of the Platform.** The design asks [the security owner](ARCHITECTURE.md#what-a-platform-admin-cant-do-alone).
   *Proposal:* ask for both roles, as the console does for an agent and its rights.

## How it would be built

```mermaid
flowchart LR
    person(["Person, signed in"]) --> ui["console<br/>(browser)"] --> api["console API"]
    api -- "pull requests,<br/>as the person" --> git[("git")]
    git --> argo["Argo CD"] --> cluster["the resources"]
    api -- "reads, watches" --> cluster
    api -- "Hold" --> cluster
    api -- "approve, run, try" --> proxy["agent-proxy"]
    ctl["controller"] -- "status" --> cluster
```

- **No database.** Drafts are branches, history is git, live state is the cluster, decisions are in `state`.
- **The API is the product, the pages are one client.** A command line, a chat bot, or an agent that helps
  operate agents would use the same API, with the same checks. An agent may open a pull request; it may never
  approve one.
- **One set of checks.** The console API is in Python and runs the schema's own checks (`src/schema/checks.py` and `references.py`) on a draft, so what
  passes in the form passes in CI and the controller.
- **Forms from schemas.** The CRDs give fields, limits, help and rules, and drivers give their `config`. The flow
  above is designed by hand; everything else works from the schema, so a new field shows up without a release.
- **Nothing vendor-specific.** A git host is an adapter, like a driver. Trace stores are linked to.
- **Names include the cluster** in addresses and the API from day one, though v1 shows only one. Adding it later
  would break every link.

**Why not extend something?** Argo CD's UI and Headlamp show resources to people who know Kubernetes, and should
show ours well too, which costs little. But the security and process owners don't know Kubernetes, and neither
tool carries a change across two owners.

## Scope

| | In | Proves |
|---|---|---|
| **1. Define and see** | Setup from nothing, overview with the Org's picture, agents, the agent page, define flow with both pull requests, rights questions, platform health, YAML everywhere | A new agent without writing YAML or asking what's missing |
| **2. Operate** | Stop, go back, recent activity and traces (**built**); Evals side by side, notifications, "used by" and replacing a model | An incident handled from one page |
| **3. Oversee** | Approval inbox, Loops and their runs | With the API's v4, which brings Loops and approvals |
| **4. At scale** | Usage and cost, unused rights, audit export, gradual release, several clusters | Hundreds of agents, few people |

**Left out, on purpose:** writing agents' code or drawing them as flowcharts, building images, a chat
front end for end users, managing users (the identity provider does), storing traces, showing Secrets.

**The controller can't run an agent yet**, so release 1 runs against a **simulator**: a small program that moves conditions through
the documented steps, failures included. Every screen says so. The simulator isn't wasted: it shows what the
controller must report.

Release 1 leaves out three things planned above: forms generated from the schemas (what the designed flow doesn't cover
is edited as YAML, with each field explained on the page), *Try it*, and opening a failed Eval's conversation.
All three need a real platform or a second look at what people ask for first.

## How we'd know it works

- Time from an image to a serving agent, and how much of it was waiting for a person.
- Share of failed releases whose cause was found without leaving the console.
- Time from "something's wrong" to stopped, and to the last good version.
- Rights granted but unused for 30 days: falling.

## Decisions

Agreed before release 1 was built:

| | Question | Decided |
|---|---|---|
| 1 | Do changes go through git, or straight to the cluster? | Git, as pull requests. Straight to the cluster is quicker to build, but Argo CD would undo it |
| 2 | May `Hold` be the one exception? | Yes: it can only stop things |
| 3 | May a revision that already passed return without its Evals? | Yes, recorded as such |
| 4 | Who is release 1 for? | The agent's team and the security owner, since the delay is between them |
| 5 | Build against a simulator now, or the controller first? | Simulator now, limited to release 1 |
| 6 | What does it look like? | Loopstrata's own mark and colours, kept in three files |
