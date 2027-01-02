<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Compatibility and dependencies

What Loopstrata needs, and which versions it's designed against. Versions were checked live on
11 Dec 2026. "Checked" means read in the project's docs or code, "tested" means run. On 17 Dec 2026, Substrate and [our test broker](../tests/broker/README.md) ran together
[on LKE](../tests/cluster/README.md#results), and agentgateway and Keycloak [on kind](../tests/agentgateway/README.md#results). On 25 Dec 2026, Keycloak, agentgateway, Langfuse and Substrate ran together [on LKE](../tests/two-customers/README.md#results), with the controller. On 26 Dec, they did so again, with OpenAPI Tools and the reader. Nothing else below has run together on a cluster yet.

The products here are the ones the design is written against. Another can replace any provider with its own
driver, if it can do what [DRIVERS.md](DRIVERS.md) asks of one.

## Required

The layer doesn't work without these.

| Dependency | Version | Why | Status |
|---|---|---|---|
| [Agent Substrate](https://github.com/agent-substrate/substrate) | **1.1.0** exactly | Runs every sandbox; the layer calls its API (`ateapi`) | Checked (docs and code). Tested on LKE: sandboxes, egress policies, proof of the sandbox, the router. Of the layer's own calls, those for an Org, and those for templates, sandboxes and egress policies, are [built and tested there](../tests/cluster/README.md#the-driver), with test agents |
| Kubernetes | **1.37 or newer** | Substrate's workload identities need `ClusterTrustBundle`, `ClusterTrustBundleProjection` and `PodCertificateRequest`, on by default from 1.37 | Tested: 1.37.4 and 1.37.1 on LKE |
| Worker kernel | **Linux 6.7 or newer**, or 6.6.23 and later | Substrate's image cache mounts with `lowerdir+` through `fsconfig` | Tested: LKE 1.37.4 had 6.12.118 on 17 Dec 2026, with containerd 2.4.2 |
| Sandbox | **gVisor**, release [`20261130.0` or newer](#the-gvisor-release) | MicroVMs need `/dev/kvm` on the nodes, which no Linode doc promises | gVisor tested on LKE. MicroVMs: checked |
| CNI | One that enforces `NetworkPolicy` | Substrate's default-deny egress | Tested: standard LKE has Calico, and it stops a call |
| Snapshot storage | S3-compatible (Akamai Object Storage) | Suspend, resume and warm snapshots | Checked in docs. Suspend, resume and warm snapshots tested with storage inside the cluster, and not with Akamai's. Large multipart copies not tested |
| Identity provider | OIDC with RFC 8693 token exchange, client_secret_basic at the token endpoint; Keycloak **26.8.4** | Users' tokens, and the [identity broker's](IDENTITY-BROKER.md) exchanges. Each Org gets a realm | [Tested](../tests/keycloak/README.md#results) for what an Org needs: its realm and roles. Also for an agent's client and its exchange, with the driver alone. The broker was tried with a stand-in only. The demo's exchange ran with another product |
| AI Gateway | OpenAI-compatible chat completions, accepting identity tokens | Every model call | Tested in the demo (Akamai AI and API Manager) |
| Model services | Anthropic's API, or any with OpenAI's. No version is pinned | The gateway calls them for the agents. The controller asks only [whether they answer](CONTROLLER.md#model) | That check was tested on 18 Dec 2026, from a laptop and without a key: `api.anthropic.com` and `api.openai.com/v1` both answered, with a status below 500. The day before, with an earlier version of the check, it was 404. Nothing signed in or called a model. Not tested: a service inside a cluster |
| MCP Gateway | MCP over streamable HTTP, accepting identity tokens | Every tool call, except to a code sandbox with `route: direct` | Tested in the demo |
| or agentgateway | **1.8.1**, Apache 2.0 | Both gateways, in the cluster: the first gateway driver with code | Checked in its code at v1.8.1. Rules made by hand were [tested](../tests/agentgateway/README.md#results) on kind on 17 Dec 2026, with Keycloak 26.8.3. The driver's own rules were tested on kind on 18 Dec 2026, with a stand-in issuer. On 25 Dec 2026, [the whole controller ran with it](../tests/agentgateway/README.md#the-joint-run), with Keycloak 26.8.3 |
| Argo CD | 3.5.3 (Helm chart `argo-cd` 10.9.2) | Applies the resources and installs the controller, `agent-proxy` and Substrate | Used by the demo |
| The controller's identity at `ateapi` | Its service account's pod certificate (mTLS), owner of the Orgs' atespaces (`authz.bootstrapOwners`) | Creating atespaces, sandboxes and egress policies | Tested on LKE for atespaces. An account that isn't an owner was refused |
| [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime) (Apache 2.0) | 0.25.3 | What the [controller](CONTROLLER.md#why-go) is built on | Built with it, and tested on a Kubernetes 1.37.0 API server. The program also ran once [in a cluster](../tests/cluster/README.md#the-driver). Substrate 1.1.0 uses a pre-release itself |
| Substrate's Go package, `go.ate.dev/substrate` (Apache 2.0) | 1.1.0, as Substrate | The client for `ateapi` | Built with it. The driver ran with it [on LKE](../tests/cluster/README.md#the-driver) on 27 Dec 2026, and so did `agent-proxy`'s way to a sandbox |

On Akamai Cloud this means **standard LKE 1.37**. LKE Enterprise offers 1.36 at most today, so it
can't run Substrate yet.

## Required for `session` and `task` agents

`service` agents don't need it.

| Dependency | Version | Why | Status |
|---|---|---|---|
| An S3-compatible bucket | Akamai Object Storage | The provider in `use.history`: each turn and run, so that they outlive the sandbox | Not built. Its docs promise that a read sees the newest write |
| Conditional writes there (`If-None-Match: *`) | — | A turn is recorded once, even with several `agent-proxy` replicas | **Not checked**: Akamai's docs don't mention them |

## Required for an audit record

Only if an Org has an [`audit`](API.md#audit).

| Dependency | Version | Why | Status |
|---|---|---|---|
| An S3-compatible bucket of its own | Akamai Object Storage | The provider in `use.audit` | Not built. Not checked: conditional writes, as above, and whether it can lock objects against deletion |
| The audit service | New | The only part that can read the record | Not built |

## Needed to protect what's exposed

Agents run without these. [ARCHITECTURE.md](ARCHITECTURE.md#protecting-whats-exposed) says what each is for.

| Dependency | Version | Why | Status |
|---|---|---|---|
| Firewall for AI, and its key | Akamai | `firewall`, at the model gateway | Read. The gateway's [policy](https://zuplo.com/docs/policies/ai-gateway-akamai-firewall-inbound) needs a configuration's id and an API key, which the driver **doesn't ask for yet** |
| Masking at the model gateway | Zuplo, which Akamai AI and API Manager is built on | `masking.prompt`, `masking.answer` | Read in [Zuplo's docs](https://zuplo.com/docs/policies/ai-gateway-dlp-inbound): it masks streamed answers too. **Not checked** that Akamai's edition has it |
| Masking at the tool gateway | The same | `masking.toolResult` | Read. [This policy](https://zuplo.com/docs/policies/data-loss-prevention-outbound) skips event streams unless told not to, and then holds back the whole result |
| Bot protection at the edge | Akamai Bot Manager, or another | Bots and floods in front of `agent-proxy` | Read in part: its technical docs need an account. Nothing was found about A2A clients |

## Required for Memories

| Dependency | Version | Why | Status |
|---|---|---|---|
| An S3-compatible bucket | Akamai Object Storage | The provider in `use.memory`, with the `okf` driver. It may be the history's bucket. It needs a read, and a listing, to see the newest write, but no conditional writes: no file is ever changed | Not built. Its docs promise the first; a listing isn't checked |
| Open Knowledge Format | [0.3](https://github.com/open-knowledge-format/open-knowledge-format) | How each memory is written | Read, not built. It's young, so its version is in every bundle |
| The MCP Gateway passing on the user's token, and which agent calls | — | Whose memories a call reaches, and who wrote one | The user's: as for the demo's orders API. The agent's: not checked |

## Required for Loops and approvals

Nothing else needs these.

| Dependency | Version | Why | Status |
|---|---|---|---|
| PostgreSQL | Not chosen | The provider in `use.state`: runs of Loops and people's decisions, which can wait for days and are the audit record | Not built |
| The MCP Gateway verifying a signed approval | — | Irreversible calls in unattended runs | Not checked on Akamai AI and API Manager |
| Business APIs that refuse a repeated idempotency key | — | An approval is used once | The demo's cart API has one for checkout; the orders API isn't checked |
| Business APIs that accept an agent's own identity | — | Tools with `actsAs: agent` | Not built: the demo's orders API checks a user |

## Recommended

The layer runs without them, with less.

| Dependency | Version | For |
|---|---|---|
| A trace store that takes OpenTelemetry over HTTP | Langfuse server 4.x, with a project for each Org. Several Orgs can share a server. The driver needs keys with the permissions `Application`: 4.85.0 has them, 4.80.0 doesn't. Or it needs a gateway in front that lets only two calls through: agentgateway 1.8.1 ran in front of it. [4.101.0 ran with the driver](../tests/langfuse/README.md#results). The demo uses 4.38, with the Python SDK 4.16.0. Others through `otlp`, not tested | Seeing what agents did |
| An A2A client | Anything that sends the user's token for the agent's `status.audience` | Users reaching `service` and `session` agents |

## Evals

`cases` Evals need nothing more. `conversations` Evals, with the `metis` driver, need:

| Dependency | Version | Why | Status |
|---|---|---|---|
| [METIS](https://github.com/govtech-responsibleai/metis) (MIT) | **1.0.0b4** exactly, from its tag: it isn't on PyPI | Plays people, and grades the conversations | Beta, with no compatibility between betas, and files written by one may not load in v1. The demo's specification passes its input check (spike 2); never run against an agent |
| Langfuse | Server v4; Python SDK 4.7.0 or newer in the agent | The only store METIS reads. It reads the traces once a conversation has been quiet for 30 s | The demo has server 4.38 and SDK 4.16.0 |
| Knowledge searches traced as `tool` | — | METIS doesn't read `retriever` observations | The demo records `retriever`: to change |
| A runner that signs in as test users | New | METIS's own sends one credential for a whole run | The demo's is tested against mocks, for `/ask`; A2A is new |
| A judge of another model family than the agent's | — | A model is lenient with itself | The checks refuse the same Model, not the same family |
| Time and cost per run | Not measured | Deciding whether a METIS Eval may block | — |

## The gateway driver: Akamai AI and API Manager

What the `akamai-ai-api-manager` driver needs to render and deploy a model or tool gateway.

| Dependency | Version | Why | Status |
|---|---|---|---|
| One project per gateway, with a deployable environment | Existing: `demoagent-ai-gateway`, `demoagent-mcp-gateway` | Where each rendered configuration is deployed | Used by the demo |
| A deploy key for both projects | — | The controller deploys; today the gateway workflow does | Used by the demo's workflow |
| The demo's configuration generator | `acme/ai-and-api-manager/generate.py` | Rendering, from the resources instead of `policies/tools.yaml` | Exists; reading resources is new |
| Compatibility date 2026-11-06 or later | — | MCP 2026-07-28 (stateless): two requests per tool call instead of five | Tested locally (the demo's spike 3) |
| Budgets in money, a warning and usage reports | New | `cost-budgets` and `usage` | Read in [Zuplo's docs](https://zuplo.com/docs/ai-gateway/usage-limits.md) on 15 Dec 2026, which the product is built on. **Not checked** that Akamai's edition has them. They let calls through when the counter is down, unless told not to |
| A tunnel to the cluster | The demo's tunnel | The MCP Gateway reaching business APIs and the knowledge base inside the cluster | Used by the demo |
| A response header carrying the configuration's hash | New | Knowing the deployed version (`Deployed`) | Not built |
| Time to deploy | Not measured | `GatewaysReady` waits for it | The demo's spike 3 left it open |

## The gateway driver: agentgateway

What the `agentgateway` driver needs. [Its skill](../.claude/skills/driver-agentgateway/SKILL.md) has the set-up.

| Dependency | Version | Why | Status |
|---|---|---|---|
| agentgateway, with its kinds `AgentgatewayPolicy` and `AgentgatewayBackend` | **1.8.1** | The driver writes the rules as these, and as `HTTPRoute`s of the Gateway API | Checked in its code at the tag. The driver's own tests use stand-ins for these kinds. [The run on 18 Dec 2026](../tests/agentgateway/README.md#results) used the real ones, with the Gateway API 1.7.0. So did [the run on 26 Dec 2026](../tests/agentgateway/README.md#one-address-for-an-orgs-tools), with one address for an Org's Tools |
| A Gateway of the class `agentgateway`, and the policy `loopstrata-deny` | Made by the operator, with [gateway.yaml](../src/controller/drivers/gateways/agentgateway/gateway.yaml) | The driver makes no Gateway and no pod. The policy refuses a call that no route of the driver allows | `Check` asks for both. Tested on an API server with stand-ins, and with agentgateway 1.8.1 |
| A counter that all copies share, only for limits and budgets | Installed by the operator, with [counter.yaml](../src/controller/drivers/gateways/agentgateway/counter.yaml): Envoy's `ratelimit` at f69b44c, and Valkey 9.2.2 | The driver asks it in `Check`, and gives it no configuration | [Run on LKE](../tests/agentgateway/README.md#limits-on-a-cluster) on 29 Dec 2026, with Kubernetes 1.37.4 and the driver alone. On 31 Dec 2026, also [with the controller's loops](../tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies) |
| The controller's rights in the Gateway's namespace | [controller-agentgateway.yaml](../policies/controller-agentgateway.yaml) | Writing the rules, copying model services' keys, listing the copies | Tested on an API server, and with agentgateway 1.8.1. The controller can get any Secret in that namespace by name. So keep the Gateway's certificates and agentgateway's own Secrets in another namespace |
| For `openapi` Tools: a namespace for the small gateways, with its rights and admission policies | [controller-openapi.yaml](../policies/controller-openapi.yaml) | Each such Tool gets a small gateway of its own, which the controller starts | Tested on an API server, and on 25 Dec 2026 [with agentgateway 1.8.1](../tests/agentgateway/README.md#openapi-tools) on LKE. The cluster's network must enforce NetworkPolicies |
| A route on each copy that answers with the configuration's hash | Each Org's `/.loopstrata/<part>/<the Org's uid>`, or `/.loopstrata/<part>` without any Org | Knowing that each copy has the newest rules. Kubernetes' status isn't proof | Tested with stand-ins for the copies, and on 18 Dec 2026 with two real copies, one of them cut off from agentgateway's controller |
| Time to deploy | — | `GatewaysReady` waits for it | All copies had six changes within 1.2 s of `kubectl apply`, with rules made by hand. On 18 Dec, the driver's deploy took 0.17 to 0.30 s, and Live said `all` at its first question |
| The decision log | — | Required by the contract | Not built: [issue 276](https://github.com/sachiachar/loopstrata/issues/276). Whether agentgateway's access log can hold its fields isn't checked |
| A copy that stays behind is replaced | — | [Issue 55](https://github.com/sachiachar/loopstrata/issues/55) agreed it | Not built. It needs rights on the gateway's pods, which need a decision. Until then, use a Hold, as [issue 33](https://github.com/sachiachar/loopstrata/issues/33) says |
| A Tool's backend | A Service in the Org's own namespace | The gateway resolves the name itself, and sends the backend the user's token | A public name, or a name of two labels, is refused with `HostNotAllowed`. An `ExternalName` Service isn't refused: don't let Orgs' teams create Services |

## Tools and the code sandbox

| Dependency | Version | Why | Status |
|---|---|---|---|
| AccessPolicy with per-agent grants | Today's `policies/tools.yaml`, as a resource | The controller checks an Agent's `needs` are granted | Format exists; the resource and the check are new |
| A Tool's `codeSandbox` settings | New | The generated code's own host allow-list, how long its data is kept, its time limit | Not built: the code tool reads one allow-list from its configuration today |
| Code sandbox on Akamai Functions | [`spinframework/spin-code-sandbox`](https://github.com/spinframework/spin-code-sandbox) 0.1.0, Spin 4.0.2, a Rust front component | `code.run`: 30 s a run, under 96 MB. It's the open-source sandbox of [Akamai Agent Sandbox](https://www.akamai.com/products/akamai-agent-sandbox), a tech preview | Tested (spike 8 in the demo). What the product adds to it isn't checked |
| Code sandbox reached without the gateway (`route: direct`) | — | Saves a hop | Not built: its front component must check the token, the role and the grant first. What it saves isn't measured |
| Code sandbox on Substrate | 1.1.0, as for agents | `code.run`: 15 minutes a run, files across turns | Not built: the code service and the code image. A small test image started from a warm snapshot in [about 0.6 s](../tests/cluster/README.md#results) |

## Archetypes and runtime images

| Runtime image | `service` | `session` | `task` | `task` with a `schedule` | Needs |
|---|---|---|---|---|---|
| None (the agent meets [the contract](AGENT-GUIDE.md#the-contract) itself) | v1 | v2 | v2 | v3 | Any language. The demo's agent uses Python 3.12 and the A2A surface of `asksachi-sdk` 0.1.3 |
| Harnesses | — | — | v2 | v3 | AI Gateway in the format the harness speaks (Claude Code: Anthropic Messages, **not checked**) |
| Pydantic AI, ADK | v3 (passing the request's id on) | v3 | v3 | v3 | A custom model base URL, MCP over HTTP |
| LangGraph, OpenAI Agents, Claude Agent SDK | Later | Later | Later | Later | As above; per framework, a spike first |

`v1`–`v4` are the versions in the [roadmap](../ROADMAP.md). "—" means it doesn't fit: a harness takes a goal,
not a conversation. Framework versions are pinned when a runtime image is built, checked live then.

A Loop's stages are `task` agents. Loops and approvals come in v4.

## The Substrate features the layer uses

If a Substrate release changes one of these, the layer has to change too.

| Feature | Used for |
|---|---|
| `ateapi`: atespaces, ActorTemplates, actors (create, resume, suspend, revert, delete) and their `CRASHED` state, synchronous suspend (`DURABILITY_MODE_SYNCHRONOUS`), snapshot tags | Everything the controller and `agent-proxy` do |
| `ateapi` authentication and per-atespace authorization (`authz.bootstrapOwners`) | Only the controller, `agent-proxy` and the code service may change actors |
| Egress policies (`Create`/`UpdateActorEgressPolicy`): `https` and `http` rules with hostnames, `replace_headers` with `credential_uri` | Egress profiles; a changed profile applied to running actors |
| `actorJwt` in an egress policy, and Substrate's issuer (`ate-idp-server`) | Proof of which sandbox calls [the identity broker](IDENTITY-BROKER.md) |
| Kubernetes Secrets credential provider and its namespace policy | Where a profile's credential and the traces' key are read from |
| `atenet-router`: `ate-target-actor`, the `CONNECT` port (8444), `ingressAllowedSPIFFEIDs` | `agent-proxy` reaching an agent's port; only the proxy may connect |
| Wake-up probe (`/readyz`) | Knowing an actor is ready; waking it on the next request |
| Container env values ≤ 32 KiB | `AGENT_SETTINGS` |

### What Substrate does that the design works around

Read in the docs and code of 1.1.0 on 27 Dec 2026, and not run unless it says so. What ran before that day ran with 1.0.1:

| It | So |
|---|---|
| Makes a template's warm snapshot from a sandbox without an egress policy, unless the preview feature `GoldenEgressPolicy` is on | [A `service` starts cold](CONTROLLER.md#sandboxes-of-a-service). The same must be solved for `session` |
| Reads the list of which atespace may read which namespace's Secrets again after a change, but doesn't tell the controller | [A new Org restarts its credential provider](CONTROLLER.md#org) |
| Says never to use an atespace's name twice | The name has part of the Org's uid |
| Allows egress, and adds credentials, for a whole host and not a path | [The agent's client must have no other right](CONTROLLER.md#security) at the identity provider |
| Has no watch on actors | The controller lists them every 15 seconds |
| Leaves open connections as they are when an egress policy takes their host away. **Run** on 17 Dec 2026, and with 1.1.0 on 27 Dec 2026 | [The controller replaces the sandboxes](CONTROLLER.md#connections-that-stay-open) |
| Keeps an egress policy at the gateway for 10 seconds, under the sandbox's name. A fetch can add 4 seconds | [The controller waits 15 seconds](CONTROLLER.md#the-old-policy-lasts-a-little-longer) before it starts a sandbox again |
| Ends a request through the router after 5 minutes, unless `--route-timeout` is longer. **Run** on 17 Dec 2026 | [The longest request](CONTROLLER.md#settings) is 5 minutes, and the flag is set longer |

### The gVisor release

gVisor keeps a sandbox apart from its node, and the sandboxes of all Orgs share nodes. **No sandbox may start with a gVisor release older than `20261130.0`.**

On 8 December 2026, researchers published [four flaws](https://xint.io/blog/4-vulnerabilities-that-enabled-a-gvisor-escape) in the releases `20261019.0` to `20261109.0`. Together they let an image that an attacker controls become root on the node. `20261130.0` is the first release that stops this.

| Substrate | gVisor for new sandboxes |
|---|---|
| 1.0.1 | `20261102.0`, or `20261026.0`. Both have the flaws |
| 1.1.0 | `20261207.3`. The two older ones are disabled |

- **An admin can add a `SandboxConfig` with another release.** Nothing of ours refuses it yet. `kubectl get sandboxconfigs -o yaml` shows them all.
- The researchers also reported a way around the fix for one of the flaws. We don't know if `20261207.3` has a fix for that. We didn't try the flaws.

### From 1.0.1 to 1.1.0

[Its release notes](https://github.com/agent-substrate/substrate/releases/tag/v1.1.0) have all changes. These touch us:

| Change | So |
|---|---|
| A worker may connect only to the egress gateway and to DNS | Nothing changes. All that an agent sends goes through its egress policy already, its traces too |
| A `credentialUri` must be in canonical form: a lower-case scheme, no `.` or `..`, no `?` or `#` at the end, at most 1024 characters | Nothing changes. The driver writes `ate-secret://k8s.io/default/<namespace>/<Secret>/<key>`, which is |
| A sandbox that was suspended with an older gVisor wakes without its memory, and keeps its files | It starts again, as after a crash. That matters for `session` agents, which aren't built: what they had only in memory is lost |
| The credential provider reads a changed list without a restart | [It's still restarted](CONTROLLER.md#org). The restart could go once the provider can say which list it uses |
| All worker pools are replaced twice during the upgrade. A sandbox that isn't suspended within 30 minutes crashes | Follow [Substrate's guide](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/guides/upgrade.md). What our controller does meanwhile wasn't tried |
| Its Go package asks for a pre-release of the Kubernetes libraries | Our `go.mod` files keep the release, with `replace` |

## What isn't supported

- **MicroVM sandboxes:** they need nested virtualization the platform doesn't offer.
- **LKE Enterprise, or any Kubernetes before 1.37.**
- **Calling `ateapi` from a laptop:** it stays inside the cluster.
- **Model or API keys in an agent:** models and tools take identity tokens only, at the gateways or a code sandbox reached directly.
- **Agents that need inbound connections other than HTTP:** the router tunnels HTTP(S) only.

## Checks before relying on a cluster

1. `kubectl api-resources --api-group=certificates.k8s.io` lists `podcertificaterequests` and
   `clustertrustbundles`.
2. `uname -r` on a worker node is 6.7 or newer, or 6.6.23 and later.
3. A `service` agent answers through `agent-proxy` on its own port.
4. A suspended `session` actor wakes on a request and the agent starts.
5. The identity broker gets a token from Keycloak for an agent's call, and the sandbox never holds it.
6. An irreversible call in an unattended run is refused without an approval, and with one for other
   arguments.
7. A METIS Eval runs against a live agent; run it three times on one revision and compare the rates.
8. `kill -9` a `session` agent in the middle of a turn: the user is told, and the next message is answered with the whole
   conversation known. Do it again by deleting the worker's node.
9. Two writes of one object with `If-None-Match: *`: the second is refused.
10. Two users of one agent: what it remembers for the first, it can't recall for the second, even when asked to by name.
11. With `route: direct`, the code sandbox itself refuses: a token for the gateway, an agent without `code.run`, a user without the role, and a right
    taken away a moment ago.
12. A sandbox can't reach `ateapi`, Argo CD or any host that's neither the platform's own nor in its egress profiles.
