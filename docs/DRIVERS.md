<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Drivers

Loopstrata reaches every outside product through a **driver**: the identity provider, the gateways, the
knowledge base, the trace store, the sandboxes. To support another vendor, write a driver. The API, the
CRDs and everyone's resources stay as they are.

**Status: design.** No driver is built yet, so this contract will change. It's fixed only once two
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

Drivers in this repository have plain names (`casdoor`). One made elsewhere starts with a domain its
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

Some parts add to this: a knowledge driver has the schema of a Knowledge's `config`, a memory driver the most
entries a user may have, a code driver its languages and longest run, a model service how it's signed in to, and a model gateway the ways it can. A trace store says how it's read, and an eval
framework which of those it reads.

### What each Secret holds

[The catalogue](REFERENCE.md#drivers) has the keys of each driver. For a model service they depend on how it's
[signed in to](API.md#signing-in-to-a-model-provider).

The checks here can't read Secrets, so they ask only that a credential is named. The controller checks its
keys, and reports a missing one by name in the Platform's `ConfigValid`.

## Features

Not every product can do everything. What's in this table is optional for a driver; a resource that needs
a feature its driver lacks is **refused, with the reason in its status, and never applied in part**. A
limit that looks set but isn't enforced is worse than none.

| Feature | Part | Needed for | Reported by |
|---|---|---|---|
| `rate-limits` | models | `perUser` and `rate` limits | AccessPolicy `Enforceable` |
| `budgets` | models | Daily budgets with a fallback, an Org's `modelTokensPerDay` | AccessPolicy `Enforceable` |
| `approvals` | tools | AccessPolicy `approvals` | AccessPolicy `Enforceable` |
| `fallback` | models | An Agent's `fallback` | Agent `GatewaysReady` |
| `openapi` | tools | Tools with an `openapi` backend | Tool `Published` |
| `org-issuers` | models, tools, code | An Org with its own identity provider behind a shared gateway, or a shared code sandbox reached directly | Org `IdentityReady`; Tool `Published` |
| `org-projects` | traces | Several Orgs sharing one trace store | Org `TracesReady` |
| `suspend` | sandboxes | `session` agents | Agent `RevisionReady` |
| `code-sessions` | code | A `codeSandbox` with `keep: session` | Tool `Published` |
| `direct` | code | A `codeSandbox` with `route: direct` | Tool `Published` |

While an AccessPolicy isn't `Enforceable`, the version before stays in force.

## What a driver must do

Every driver checks that its product answers and its credential works. Every `ensure` can be repeated
safely, and every `remove` undoes it.

| Part | Must | So that |
|---|---|---|
| **identity** | Keep an Org's place and roles; keep a client for each agent, and report its id and audience; give the token requests ([below](#token-requests)) | Agents act as the user, or as themselves, with a token for one gateway only |
| **models** | Render and deploy the configuration; report what's live; check the token's issuer and audience; allow each agent only its granted models; sign in to each model service, renewing OAuth tokens | No agent holds a model key |
| **tools** | The same for tools; check the user's role and the agent's grant on every call; give the backend the caller's identity, or the key in the Tool's `credential` | The AccessPolicy holds on every call |
| **knowledge** | Keep a dataset in step with given documents; answer searches over MCP, in that dataset only | A Knowledge is one Tool |
| **traces** | Give an OpenTelemetry (HTTP) address and the headers to send, secret ones apart; say how it's read back, if it can be | Any store works, and an eval framework that can't read it is refused |
| **sandboxes** | Keep a space for each Org; start, stop and list sandboxes; allow only the named **hosts**; add credentials **outside** the sandbox; report an address only `agent-proxy` can reach; say when a sandbox has crashed. With `suspend`: say it's suspended only once its snapshot is stored safely, and bring a crashed one back to its last | The agent can't leave its allow-list or read its own credential, and a crash loses only what came after the snapshot |
| **code** | Run code apart from the agent, with its own list of hosts. With `direct`, do the gateway's part too: check the token's issuer and audience, the user's role and the agent's grant on every call; take hosts, limits and the user from the controller and the token, never from the call; report which version of the policy is live; log who called | Generated code gets only what the Tool allows, and the AccessPolicy holds whichever way a call comes |
| **history** | Add a record, and refuse a second one under the same name; read a conversation's in order, seeing every record already written; delete a conversation, a user's, an agent's or an Org's | Conversations and runs outlive their sandbox, and can be erased |
| **memory** | Add a memory, find a user's, and delete one, reaching only the Org, Memory and user it's told; show a new one at once, and an expired one never; delete a user's or a whole Memory's | Nobody sees another's memories, whatever the store, and they can be erased |
| **state** | Give a PostgreSQL connection | Runs and decisions survive a restart |
| **model-api** (a Model's provider) | Say its address and how it's signed in to: a fixed key, OAuth, or nothing | Any model gateway can call it |
| **evals** (an Eval's `driver`) | Run a specification as the given test users; report each behaviour's pass rate and every error; say which trace stores it reads | The controller decides, not the framework |

## Token requests

The identity driver doesn't exchange tokens itself: the identity shim does, inside each sandbox. The driver
gives the shim two requests as data, so the shim needs no code for any vendor:

| | Standard token exchange (RFC 8693) | Microsoft Entra ID |
|---|---|---|
| Grant | `urn:ietf:params:oauth:grant-type:token-exchange` | `urn:ietf:params:oauth:grant-type:jwt-bearer`, with `requested_token_use=on_behalf_of` |
| The user's token goes in | `subject_token` | `assertion` |
| The gateway is named by | `audience` | `scope` |

The second request is for the agent itself: client credentials, for the same gateway. The agent's client
credential is added outside the sandbox, as it is today.

## Checked against a second product

A contract written around one product fits only that product. Before a part is fixed, it's compared with a
second one that works differently. Read on 13 Dec 2026; nothing has been run:

| Part | Second product | What it showed |
|---|---|---|
| identity | [Keycloak](https://www.keycloak.org/securing-apps/token-exchange) | Exchange stays within one realm, so an Org with its own realm has its own issuer: an Org's `use.identity`, and `org-issuers` |
| identity | [Entra ID](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-on-behalf-of-flow) | Another grant, and scopes instead of audiences: token requests come from the driver, and the audience is in the Agent's status |
| tools | [Envoy AI Gateway](https://theagentrouter.ai/docs/capabilities/mcp/) | Rules per tool on scopes and claims, and backend keys from Secrets. Its MCP page doesn't mention approvals: hence features |
| sandboxes | [Agent Sandbox](https://agent-sandbox.sigs.k8s.io/docs/getting_started/overview/) | It can pause and resume. Limits by hostname, and credentials added outside the sandbox, weren't found: to settle before a driver |
| traces | [LangSmith](https://docs.langchain.com/langsmith/trace-with-opentelemetry), [Datadog](https://docs.datadoghq.com/llm_observability/instrumentation/otel_instrumentation/), [Phoenix](https://arize.com/docs/phoenix/self-hosting/features/authentication) | All take OpenTelemetry, and the first two read its GenAI conventions, as Langfuse does. Only the headers differ: one `otlp` driver for all |
| traces, read back | [METIS](https://github.com/govtech-responsibleai/metis/blob/v1.0.0b4/packages/core/src/metis/core/traces.py) | It reads Langfuse v4 and nothing else: a framework says which stores it reads |
| memory | [Mem0](https://github.com/mem0ai/mem0/blob/main/server/main.py), [Hindsight](https://github.com/hindsightai/hindsight/blob/main/hindsight-docs/docs/developer/extensions.md) | Mem0's server trusts the `user_id` it's sent, and Hindsight's built-in sign-in is one key for all. So the memory service, not the store, decides whose memories a call reaches |
| code | Substrate, beside [spin-code-sandbox](https://github.com/spinframework/spin-code-sandbox) | One keeps files for minutes of work, the other values for seconds: hence a longest run for each driver. Neither knows who's calling, so a piece of the layer's own stands in front of both |
| models, knowledge, history, state | None yet | — |

## Adding one

1. **Describe it.** In this repository: one file, `src/drivers/<module>/<provider>.py`, with its `DRIVER`. It's found by itself,
   and `src/schema/generate.py` adds it to the catalogue. With it goes a skill, `.claude/skills/driver-<name>/SKILL.md`: what goes wrong with the product, and what isn't checked.
   [The add-driver skill](../.claude/skills/add-driver/SKILL.md) has every step, for people and coding agents. A provider that serves two modules has a file in each,
   with only what concerns that module: together they're one driver, as `substrate` is.
2. **Write it,** once there's a controller: a Python package with the description and the part's operations, registered under the entry
   point `loopstrata.drivers`. The controller loads the drivers installed in its image. A driver made elsewhere
   ships its description in that package.
3. Run the part's conformance tests against the real product. Most matter for what must be **refused**: a
   token for another audience, an agent without the grant, a host that isn't listed.
4. List only the features those tests prove.

**A driver is trusted code.** It runs in the controller and reads its provider's Secret, so install only
those you'd trust with it. Drivers in a process of their own, with only their own Secret, are worth adding
once people want to run drivers they didn't review.
