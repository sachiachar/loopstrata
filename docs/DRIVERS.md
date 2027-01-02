<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Drivers

Loopstrata reaches every outside product through a **driver**: the identity provider, the gateways, the
knowledge base, the trace store, the sandboxes. To support another vendor, write a driver. The API, the
CRDs and everyone's resources stay as they are.

**Status: design.** These drivers are built in part:
- [Keycloak's](../src/controller/drivers/identity/keycloak/keycloak.go) and [Substrate's](../src/controller/drivers/sandboxes/substrate/substrate.go), for what an Org needs. Substrate's can also start an agent's sandboxes and limit what they reach. [The Agents' loop](CONTROLLER.md#what-is-built-of-an-agent) asks for that, and the two [ran together](../tests/two-customers/README.md#results). Keycloak's also tells a gateway how to know an Org's tokens. It keeps a client for each agent, and gives [the token requests](#token-requests). The loops that call these two ran with a stand-in for Keycloak only;
- [those for model services](../src/controller/drivers/modelservices/modelservices.go), `anthropic` and `openai-compatible`: whether the service answers;
- [Langfuse's](../src/controller/drivers/traces/langfuse/langfuse.go): it checks an Org's project and its key, and makes neither. [A script](../src/controller/drivers/traces/langfuse/new-key.sh) beside it makes a key. It [ran with a real Langfuse](../tests/langfuse/README.md#results);
- [agentgateway's](../src/controller/drivers/gateways/agentgateway/agentgateway.go), for both gateways: render, deploy and live. It was [run against agentgateway 1.8.1](../tests/agentgateway/README.md#results) on kind, with a stand-in issuer. [The gateways' loop](CONTROLLER.md#what-the-gateways-loop-does-now) calls it. The two [ran together](../tests/agentgateway/README.md#the-joint-run) on kind, with a real Keycloak, for Models only. For `openapi` Tools, it runs [a small gateway for each](../.claude/skills/driver-agentgateway/SKILL.md#openapi-tools). With those, and with `mcp` Tools, the two ran [on LKE](../tests/two-customers/README.md#results). It has no decision log yet, which the contract requires.

So this contract will change. It's fixed only once two
different products work behind each part ([below](#checked-against-a-second-product)).

## How a driver is named

```yaml
providers:
  gateway:
    driver: example.com/my-gateway     # the driver
    url: https://gw.example.com
    credential: { name: gateway }      # a Secret; the driver says which keys it needs
    config: { region: eu }             # the driver's own settings
use: { identity: login, models: gateway, tools: gateway }
```

Drivers in this repository have plain names (`keycloak`). One made elsewhere starts with a domain its
author controls, so two can't clash.

## What a driver says about itself

Each driver publishes a description. The controller, and `src/schema/references.py` before anything is applied,
check the Platform against it. Those the design is written against are in [src/drivers/](../src/drivers/), a folder for each
module and a file for each provider:

```
src/drivers/
  base.py                    the modules, the features, and what descriptions share
  code/
    akamai_functions.py      one provider's driver, for one module
    substrate.py
  memory/
    okf.py
  ...
```

**[The catalogue](REFERENCE.md#drivers)** lists them all by module, with their features, settings and keys. It's generated from these files.

| | Says | Used for |
|---|---|---|
| `title`, `about` | What it is, for people | The catalogue, and the console |
| `parts` | What it can be used for: its module's parts, unless it says fewer | Checking `use` |
| `url` | Whether it needs one | Checking the provider |
| `config` | The schema of its settings | Catching a misspelt setting: the API server can't, since `config` is free-form |
| `keys` | Which keys its Secret holds | Asking for a credential where one is needed, and naming a missing key |
| `features` | What it can do beyond the contract | Refusing what it can't enforce |

Some parts add to this: an identity driver says if each Org's tokens have an issuer of their own (`issuer_per_org`), a knowledge driver has the schema of a Knowledge's `config`, a memory driver the most
entries a user may have, a code driver its languages and longest run, a model service how it's signed in to and the host of an address that's fixed in its code, and a model gateway the ways it can. A trace store says how it's read, and an eval
framework which of those it reads.

### What each Secret holds

[The catalogue](REFERENCE.md#drivers) has the keys of each driver. For a model service they depend on how it's
[signed in to](API.md#signing-in-to-a-model-provider).

The checks here can't read Secrets, so they ask only that a credential is named. The controller checks its
keys, and reports a missing one by name in the Platform's `ConfigValid`.

**A driver sends a credential only to the hosts that [its Secret names](CONTROLLER.md#where-a-secret-may-be-sent).** This holds for an address that's fixed in its code too. It follows no redirect with a credential.

## Features

Not every product can do everything. What's in this table is optional for a driver; a resource that needs
a feature its driver lacks is **refused, with the reason in its status, and never applied in part**. A
limit that looks set but isn't enforced is worse than none.

| Feature | Part | Needed for | Reported by |
|---|---|---|---|
| `rate-limits` | models | `perUser` and `rate` limits | AccessPolicy `Enforceable` |
| `budgets` | models | Daily budgets, an Org's `modelTokensPerDay` | AccessPolicy `Enforceable` |
| `budget-switch` | models | A budget's `then`: another Model once it's spent | AccessPolicy `Enforceable` |
| `approvals` | tools | AccessPolicy `approvals` | AccessPolicy `Enforceable` |
| `cost-budgets` | models | Budgets in money, `costPerMonth` | AccessPolicy `Enforceable` |
| `usage` | models | [What was used](ARCHITECTURE.md#usage), and `warnAt` | AccessPolicy `Enforceable` |
| `fallback` | models | An Agent's `fallback` | Agent `GatewaysReady` |
| `openapi` | tools | Tools with an `openapi` backend | Tool `Published` |
| `org-issuers` | models, tools, code | An Org with its own identity provider, or an [issuer of its own](#an-issuer-for-each-org), behind a shared gateway or a shared code sandbox reached directly | Org `IdentityReady`; Tool `Published` |
| `org-projects` | traces | Several Orgs sharing one trace store. No driver has it yet | Org `TracesReady` |
| `suspend` | sandboxes | `session` agents | Agent `RevisionReady` |
| `code-sessions` | code | A `codeSandbox` with `keep: session` | Tool `Published` |
| `direct` | code | A `codeSandbox` with `route: direct` | Tool `Published` |

While an AccessPolicy isn't `Enforceable`, the version before stays in force.

**Some features need a setting.** A driver can have a feature only if its provider's `config` has a certain setting. Its description says which, in `feature_settings`. Without the setting, the feature counts as missing, and the reason names the setting. For `agentgateway`, `rate-limits` and `budgets` need [`counter`](REFERENCE.md#gateways-agentgateway).

### An issuer for each Org

Some identity providers give each Org an issuer of its own, such as a realm of Keycloak. The driver's description then has `issuer_per_org`. A gateway that several Orgs share must accept all their issuers, and let each
vouch only for its own Org's agents. That's `org-issuers`. Only `agentgateway` has it: each of its rules checks the issuer and the agent together ([its skill](../.claude/skills/driver-agentgateway/SKILL.md)). With another gateway and such a provider, **each Org needs gateways of its own,** in its `use`. The Platform's gateway counts as shared, also if only one Org uses it.

## What a driver must do

Every driver checks that its product answers and its credential works. One for a model service checks only the first. Every `ensure` can be repeated
safely, and every `remove` undoes it.

**A driver writes [a log line](CONTROLLER.md#the-log-of-changes) for each change that it makes,** with `drivers.Changed`. It writes none if there was nothing to do.

**A driver also writes [a debug line](CONTROLLER.md#to-find-a-fault-in-a-driver) for each call,** with `drivers.Called`. One function of the driver makes all its calls, and writes the line there. For the Kubernetes API, `kubelog.Calls` does it. Neither line has a secret or a product's own words.

**Every object that a driver makes carries [its owner's mark](CONTROLLER.md#the-owner-mark),** the uid of its Org, and of its Agent if it has one. The driver reports the mark of an object that exists already. It
never takes over, changes or removes an object with another mark or none. If the product can't keep a mark, the driver puts part of the uid in the object's name.

| Part | Must | So that |
|---|---|---|
| **identity** | Keep an Org's place and roles; delete that place when the Org goes, but never one without the Org's mark; say [how a user's token is checked](AGENT-PROXY.md#what-the-controller-gives-it), as data; keep a client for each agent, and report its id and audience; never enable an earlier agent's client again; keep a client for each Org's `eval-runner`, after version 1; say how [a test user is marked](CONTROLLER.md#eval), look for that mark, and sign a test user in for one agent's audience, or Evals are refused ([issue 39](https://github.com/sachiachar/loopstrata/issues/39), not built); say if the product limits the audiences that an agent's client can get (not built); give the token requests ([below](#token-requests)) | Agents act as the user, or as themselves, with a token for one gateway only |
| **models** | Render the configuration, and list what it leaves out, and why; deploy it, without waiting; say where each Model is served; say which configuration is live on every node: `all`, `some` or `unknown`, and how long to wait if it's `unknown` ([issue 33](https://github.com/sachiachar/loopstrata/issues/33)); name an Org's Model that [doesn't go live](CONTROLLER.md#a-tool-that-doesnt-go-live), such as while the issuer's keys are missing, only once nobody reaches more of it than the deploy gives; check the token's issuer and agent together, and its audience; allow each agent only its granted models; sign in to each model service, renewing OAuth tokens; count each limit in all copies together, and refuse a call if a limit can't be counted; count an Eval's calls against [`eval-runner`'s budget](ARCHITECTURE.md#an-eval-doesnt-spend-the-agents-budget); keep [the decision log](#the-decision-log) | No agent holds a model key |
| **tools** | The same for tools; serve all Tools of an Org at one MCP address, say which, and show an operation as `<tool>_<operation>` ([issue 177](https://github.com/sachiachar/loopstrata/issues/177)); give a request with `Loopstrata-Tool-Call: true` a long time limit, and any other a short one; for an `openapi` Tool, take the document and its calls from the controller, never from its address, and refuse a call of any other operation in it; name a Tool that [doesn't go live](CONTROLLER.md#a-tool-that-doesnt-go-live) only once nobody reaches more of it than the deploy gives, also not through an earlier document; reach only the Services that published Tools name, if it has a way into the cluster; check the user's role and the agent's grant on every call; keep [the decision log](#the-decision-log); give the backend the caller's identity, or [the key in the Tool's `credential`](CONTROLLER.md#the-key-of-a-tool), never both | The AccessPolicy holds on every call |
| **knowledge** | Keep a dataset in step with given documents; answer searches over MCP, in that dataset only | A Knowledge is one Tool |
| **traces** | Give an OpenTelemetry (HTTP) address and the headers to send, secret ones apart; say whose project it is; try to read with those headers, and say `writeOnly` only if the store refuses for want of that right, or if the address accepts new traces and nothing else; say how it's read back, if it can be | Any store works, no agent can read others' traces, and an eval framework that can't read it is refused |
| **sandboxes** | Keep a space for each Org, and delete it when the Org goes; start, stop and list sandboxes; allow only the named **hosts**; add credentials **outside** the sandbox; report an address only `agent-proxy` can reach; say what a sandbox may reach now; suspend one, which ends its connections; say when a sandbox has crashed. With `suspend`: say it's suspended only once its snapshot is stored safely, and bring a crashed one back to its last | The agent can't leave its allow-list or read its own credential, and a crash loses only what came after the snapshot |
| **code** | Run code apart from the agent, with its own list of hosts. With `direct`, do the gateway's part too: check the token's issuer and audience, the user's role and the agent's grant on every call; take hosts, limits and the user from the controller and the token, never from the call; report which version of the policy is live; keep [the decision log](#the-decision-log) | Generated code gets only what the Tool allows, and the AccessPolicy holds whichever way a call comes |
| **history** | Add a record, and refuse a second one under the same name; read a conversation's in order, seeing every record already written; delete a conversation, a user's, an agent's or an Org's | Conversations and runs outlive their sandbox, and can be erased |
| **audit** | Add a record, and refuse a second one under the same name; never change one; find an Org's by time, agent, user and trace; delete those whose time is over | What agents did can be shown later |
| **memory** | Add a memory, find a user's, and delete one, reaching only the Org, Memory and user it's told; show a new one at once, and an expired one never; delete a user's or a whole Memory's | Nobody sees another's memories, whatever the store, and they can be erased |
| **state** | Give a PostgreSQL connection | Runs and decisions survive a restart |
| **model-api** (a Model's provider) | Say its whole address, with its scheme: the provider's `url`, or one that's fixed in its code, and then a `url` has no effect. Say how it's signed in to: a fixed key, OAuth, or nothing. Say whether the address answers, [without a credential](CONTROLLER.md#model) | Any model gateway can call it |
| **evals** (an Eval's `driver`) | Run a specification as the given test users; report each behaviour's pass rate and every error; say which trace stores it reads | The controller decides, not the framework |

## Token requests

The identity driver doesn't exchange tokens itself: the [identity broker](IDENTITY-BROKER.md) does. The driver
gives the broker two requests as data, so the broker needs no code for any vendor:

| | Standard token exchange (RFC 8693) | Microsoft Entra ID |
|---|---|---|
| Grant | `urn:ietf:params:oauth:grant-type:token-exchange` | `urn:ietf:params:oauth:grant-type:jwt-bearer`, with `requested_token_use=on_behalf_of` |
| The user's token goes in | `subject_token` | `assertion` |
| The gateway is named by | `audience`, or `scope` if the product needs that | `scope` |

The second request is for the agent itself: client credentials, for the same gateway. The broker signs in with the agent's
client credential, which no sandbox can reach.

This is what [Keycloak's driver](../src/controller/drivers/identity/keycloak/token.go) gives for one gateway. The address is made up:

```json
{
  "address": "https://login.example.net/realms/acme/protocol/openid-connect/token",
  "user": {
    "form": {
      "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange",
      "subject_token_type": "urn:ietf:params:oauth:token-type:access_token",
      "scope": "loopstrata-agw-models"
    },
    "tokenIn": "subject_token"
  },
  "agent": { "form": { "grant_type": "client_credentials", "scope": "loopstrata-agw-models" } }
}
```

- **The broker sends `form` to `address` with a POST.** It puts the user's token in the field that `tokenIn` names.
- **It signs in with HTTP Basic,** with the agent's client id and secret, each URL-encoded first ([RFC 6749, 2.3.1](https://www.rfc-editor.org/rfc/rfc6749#section-2.3.1)).
- **The answer has `access_token` and `expires_in`.**

A test sent exactly these requests to [a real Keycloak](../tests/keycloak/README.md#results). [The broker](IDENTITY-BROKER.md#the-exchange) sends them too, and [did so with a real one](../tests/two-customers/README.md#results).

## The decision log

A security owner asks: "Who was refused, and why?" Traces can't answer that. The agent sends them itself, so a bad agent can leave something out. So each part that decides about a call writes down its decision:
the gateways, a code sandbox that's reached directly, and [`agent-proxy`](AGENT-PROXY.md#the-decision-log). The idea is from
[Open Policy Agent](https://www.openpolicyagent.org/docs/management-decision-logs).

| Logged | Because |
|---|---|
| Each refusal | It shows an attack, a missing grant or a wrong policy |
| Each allowed call of a Tool's operation that isn't `read` | It shows who changed something |

Other allowed calls aren't in this log: there are many, and they change nothing. The [audit record](ARCHITECTURE.md#the-audit-record) has every call, reads too, if the Org asks for one.

Each entry is one JSON object:

| Field | Holds |
|---|---|
| `time` | When, in UTC |
| `org`, `agent` | Whose call it was |
| `user` | The user's id in the token. None if nobody asked |
| `operation` or `model` | What was called |
| `decision` | `allowed` or `refused` |
| `reason` | Why it was refused: one of the names below |
| `policy` | The hash of the AccessPolicy that decided |
| `trace` | The trace's id, if the call has one |
| `count` | How many equal refusals this entry stands for |

| `reason` | Means |
|---|---|
| `NotSignedIn` | The token is missing or expired, or it's for another audience, issuer or Org |
| `NotGranted` | The agent isn't granted the operation or the model, or the policy in force doesn't name the agent |
| `RoleMissing` | The user's role may not use the operation or the agent |
| `ApprovalMissing` | Nobody approved the call |
| `LimitReached` | A rate or a budget is spent |
| `Held` | A [Hold](API.md#hold) stops the agent |
| `ContentBlocked` | The firewall or the masking blocked it |

- **It never holds** the arguments, the prompt, the answer, a token or the user's name. The id and the time are still personal data, so keep the log only as long as you need it.
- **Equal refusals within a minute can be one entry,** with their `count`. No refusal is dropped without being counted: otherwise an attacker could hide one among many.
- **`NotSignedIn` has no `user` and no `agent`,** since nothing in such a token can be trusted.
- **The caller gets the reason too, but not the policy.** An agent can then say why it can't help.
- **The driver writes it to the product's own log,** and says how it's read. The security owner may read it for their Orgs, and so may [the Risk owner](ARCHITECTURE.md#the-risk-owner). The agent can't reach it.

Only [`agent-proxy`](AGENT-PROXY.md#the-decision-log) and [the identity broker](IDENTITY-BROKER.md) write it so far. agentgateway's driver doesn't yet: [issue 276](https://github.com/sachiachar/loopstrata/issues/276). The broker adds `sandbox`, and `why`: which check failed. The agent never sees `why`. Whether each product can write such an entry isn't checked.

## Checked against a second product

A contract written around one product fits only that product. Before a part is fixed, it's compared with a
second one that works differently. Read on 13 and 14 Dec 2026. Only Keycloak and agentgateway have been run:

| Part | Second product | What it showed |
|---|---|---|
| identity | [Keycloak](https://www.keycloak.org/securing-apps/token-exchange) | Exchange stays within one realm, so an Org with its own realm has its own issuer: an Org's `use.identity`, and `org-issuers`. Its driver [ran for what an Org needs](../tests/keycloak/README.md#results) on 17 Dec 2026, and the contract didn't change. On 25 Dec, its clients for agents showed that a gateway can need a `scope` instead of an `audience` |
| identity | [Entra ID](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-on-behalf-of-flow) | Another grant, and scopes instead of audiences: token requests come from the driver, and the audience is in the Agent's status |
| tools | [Envoy AI Gateway](https://theagentrouter.ai/docs/capabilities/mcp/) | Rules per tool on scopes and claims, and backend keys from Secrets. Its MCP page doesn't mention approvals: hence features |
| sandboxes | [Agent Sandbox](https://agent-sandbox.sigs.k8s.io/docs/getting_started/overview/) | It can pause and resume. Limits by hostname, and credentials added outside the sandbox, weren't found: to settle before a driver |
| traces | [LangSmith](https://docs.langchain.com/langsmith/trace-with-opentelemetry), [Datadog](https://docs.datadoghq.com/llm_observability/instrumentation/otel_instrumentation/), [Phoenix](https://arize.com/docs/phoenix/self-hosting/features/authentication) | All take OpenTelemetry, and the first two read its GenAI conventions, as Langfuse does. Only the headers differ: one `otlp` driver for all |
| traces, read back | [METIS](https://github.com/govtech-responsibleai/metis/blob/v1.0.0b4/packages/core/src/metis/core/traces.py) | It reads Langfuse v4 and nothing else: a framework says which stores it reads |
| memory | [Mem0](https://github.com/mem0ai/mem0/blob/main/server/main.py), [Hindsight](https://github.com/hindsightai/hindsight/blob/main/hindsight-docs/docs/developer/extensions.md) | Mem0's server trusts the `user_id` it's sent, and Hindsight's built-in sign-in is one key for all. So the memory service, not the store, decides whose memories a call reaches |
| code | Substrate, beside [spin-code-sandbox](https://github.com/spinframework/spin-code-sandbox) | One keeps files for minutes of work, the other values for seconds: hence a longest run for each driver. Neither knows who's calling, so a piece of the layer's own stands in front of both |
| knowledge | [WeKnora](https://github.com/Tencent/WeKnora/blob/v0.9.1/internal/types/mcp_endpoint.go) 0.9.1, beside RAGFlow 1.1.0 | Both keep datasets and documents over an API, and their splitting settings differ, so `config` is rightly the driver's. But "in that dataset only" isn't a given: [below](#what-a-knowledge-base-leaves-to-its-driver) |
| models, tools | [agentgateway](../tests/agentgateway/README.md#results) 1.8.1, beside Akamai AI API Manager | One copy kept rules that were taken away for 14 minutes, while Kubernetes showed no fault: hence render, deploy and live, with `unknown` for a gateway that can't tell. A rule on the agent's name alone let another Org's client of that name in: hence the issuer and the agent together |
| history, state | None yet | — |

### What a knowledge base leaves to its driver

| | RAGFlow 1.1.0 | WeKnora 0.9.1 | So the driver |
|---|---|---|---|
| **Its own MCP search** | The call names the datasets. With none, it searches all that the key reaches | An endpoint for each use, with its own token, knowledge bases and tools. With no knowledge base listed, it reaches the whole workspace | Never publishes RAGFlow's. Gives a WeKnora endpoint exactly one knowledge base and one tool, and refuses an empty list |
| **Its REST search** | `/datasets/<id>/search` searches that dataset | [`knowledge_base_ids` in the body replaces the one in the address](https://github.com/Tencent/WeKnora/blob/v0.9.1/internal/application/service/knowledgebase_search.go#L205) | Passes on the question and how many results, and nothing else from the call |
| **Keeping Orgs apart** | One key reaches every dataset of its account | A workspace for each Org, and keys limited to some knowledge bases | Uses the product's own separation where there is one |
| **The same file twice** | A repeated name gets a suffix, `name(1)` | The same content and type is refused, whatever the name | Knows a document by its path in the source, which it records, and expects two paths to share one document |
| **Removing a document** | One call | Accepted at once, done later | Says `Ingested` only once the listing agrees |
| **Another embedding model** | Only while the dataset has no chunks | Only while it has no documents | Builds a new dataset, and moves the search to it when it's ready |
| **Signing in to the embedding model** | A fixed key | A fixed key | Can't use the model gateway, which takes identity tokens: [still open](CONTROLLER.md#to-try-first) |

The contract holds for both, with two gaps: it doesn't say who serves the search and with which credential, or that the old dataset answers while a new one is built.
Both are [proposals](CONTROLLER.md#proposals-to-settle).

## Adding one

1. **Describe it.** In this repository: one file, `src/drivers/<module>/<provider>.py`, with its `DRIVER`. It's found by itself,
   and `src/schema/generate.py` adds it to the catalogue. With it goes a skill, `.claude/skills/driver-<name>/SKILL.md`: what goes wrong with the product, and what isn't checked.
   [The add-driver skill](../.claude/skills/add-driver/SKILL.md) has every step, for people and coding agents. A provider that serves two modules has a file in each,
   with only what concerns that module: together they're one driver, as `substrate` is.
2. **Write it:** a Go package with the part's operations, `src/controller/drivers/<module>/<provider>/`. So far `identity`, `sandboxes`,
   `traces`, the services for `models` and the gateways have an interface, each in a file of its own. [drivers.go](../src/controller/drivers/drivers.go) lists them, and has the rules for every driver. Only [some drivers](#drivers) are begun.
   Read [the one for model services](../src/controller/drivers/modelservices/modelservices.go) first: it's the smallest.
   The gateways' types are provisional: [issue 33](https://github.com/sachiachar/loopstrata/issues/33) agreed only the three steps. Nobody has confirmed how a gateway checks a token, `Token.Agent` and `Token.Roles`. An identity driver gives that `Token` for each Org and gateway through the optional interface `Tokens`, which is provisional too. It gets [the gateway's audience](CONTROLLER.md#the-audience-of-a-gateway) from the loop. Without it, no Org of that provider gets rights at a gateway. A model service needs no code of its own if [the shared check](../src/controller/drivers/modelservices/modelservices.go) fits it. The controller is
   built with its drivers and their descriptions ([CONTROLLER.md](CONTROLLER.md#where-the-code-goes)). Using one made elsewhere means building the controller's image with it, and adding
   its description.
3. Run the part's conformance tests against the real product. Most matter for what must be **refused**: a
   token for another audience, an agent without the grant, a host that isn't listed. Each refusal must be in [the decision log](#the-decision-log), with the right reason.
4. List only the features those tests prove.

**A driver is trusted code.** It runs in the controller and reads its provider's Secret, so install only
those you'd trust with it. Drivers in a process of their own, with only their own Secret, are worth adding
once people want to run drivers they didn't review.
