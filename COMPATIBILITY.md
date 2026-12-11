# Compatibility and dependencies

What agent-layer needs, and which versions it's designed against. Versions were checked live on
11 Dec 2026. Nothing below has run together on a cluster yet: "checked" means read in the
project's docs or code, "tested" means run.

## Required

The layer doesn't work without these.

| Dependency | Version | Why | Status |
|---|---|---|---|
| [Agent Substrate](https://github.com/agent-substrate/substrate) | **1.0.1** exactly | Runs every sandbox; the layer calls its API (`ateapi`) | Checked (docs and code) |
| Kubernetes | **1.37 or newer** | Substrate's workload identities need `ClusterTrustBundle`, `ClusterTrustBundleProjection` and `PodCertificateRequest`, on by default from 1.37 | Checked |
| Worker kernel | **Linux 6.8 or newer**, or a backport of OverlayFS `lowerdir+` | Substrate's image cache mounts with `lowerdir+` through `fsconfig` | Checked in Substrate's code; LKE's kernel not yet |
| Sandbox | **gVisor** | MicroVMs need `/dev/kvm` on the nodes, which no Linode doc promises | Checked |
| CNI | One that enforces `NetworkPolicy` | Substrate's default-deny egress | Checked; standard LKE has Calico |
| Snapshot storage | S3-compatible (Akamai Object Storage) | Suspend, resume and warm snapshots | Checked in docs; large multipart copies not tested |
| Identity provider | OIDC with RFC 8693 token exchange, client_secret_basic at the token endpoint; Casdoor **4.34.0** | Users' tokens, the shim's exchanges, the injected client credential | Exchange tested in the demo; basic auth with injection not tested |
| AI Gateway | OpenAI-compatible chat completions, accepting identity tokens | Every model call | Tested in the demo (Akamai AI and API Manager) |
| MCP Gateway | MCP over streamable HTTP, accepting identity tokens | Every tool call | Tested in the demo |
| Argo CD | 3.5.3 (Helm chart `argo-cd` 10.9.2) | Applies the resources and installs the controller, `agent-proxy` and Substrate | Used by the demo |
| The controller's identity at `ateapi` | Its service account's pod certificate (mTLS), owner of the Orgs' atespaces (`authz.bootstrapOwners`) | Creating sandboxes and egress policies | Checked in Substrate's docs |

On Akamai Cloud this means **standard LKE 1.37**. LKE Enterprise offers 1.36 at most today, so it
can't run Substrate yet.

## Recommended

The layer runs without them, with less.

| Dependency | Version | For |
|---|---|---|
| Langfuse | Server 4.x (4.38 tested), Python SDK 4.16.0 | Traces; without it, OpenTelemetry export only |
| A front end | AskSachi, or anything that sends the user's token for audience `agent-<name>` | Users reaching `service` and `session` agents |
| METIS 1.0.0b4 | Beta | Multi-turn evals from traces |

## The gateway driver: Akamai AI and API Manager

What the `akamai-ai-api-manager` driver needs to render and deploy an AIGateway or MCPGateway.

| Dependency | Version | Why | Status |
|---|---|---|---|
| One project per gateway, with a deployable environment | Existing: `demoagent-ai-gateway`, `demoagent-mcp-gateway` | Where each rendered configuration is deployed | Used by the demo |
| A deploy key for both projects | — | The controller deploys; today the gateway workflow does | Used by the demo's workflow |
| The demo's configuration generator | `acme/ai-and-api-manager/generate.py` | Rendering, from the resources instead of `policies/tools.yaml` | Exists; reading resources is new |
| Compatibility date 2026-11-06 or later | — | MCP 2026-07-28 (stateless): two requests per tool call instead of five | Tested locally (the demo's spike 3) |
| A tunnel to the cluster | The demo's tunnel | The MCP Gateway reaching business APIs and the knowledge base inside the cluster | Used by the demo |
| A response header carrying the configuration's hash | New | Knowing the deployed version (`Deployed`) | Not built |
| Time to deploy | Not measured | `GatewaysReady` waits for it | The demo's spike 3 left it open |

## Tools and the code sandbox

| Dependency | Version | Why | Status |
|---|---|---|---|
| AccessPolicy with per-agent grants | Today's `policies/tools.yaml`, as a resource | The controller checks an Agent's `needs` are granted | Format exists; the resource and the check are new |
| A Tool's `codeSandbox` settings | New | The generated code's own host allow-list, how long its data is kept, its time limit | Not built: the code tool reads one allow-list from its configuration today |
| Code sandbox on Akamai Functions | `spinframework/spin-code-sandbox` 0.1.0, Spin 4.0.2, a Rust front component | `code.run`: 30 s a run, under 96 MB | Tested (spike 8 in the demo) |
| Code sandbox as a Substrate actor | — | Long jobs, files across turns | Planned |

## Archetypes and runtimes

| Runtime | `service` | `session` | `task` | `scheduled` | Needs |
|---|---|---|---|---|---|
| `native` | v1 | v2 | v2 | v3 | Python 3.12, the A2A surface (`asksachi-sdk` 0.1.3) |
| `harness` | — | — | v2 | v3 | AI Gateway in the format the harness speaks (Claude Code: Anthropic Messages, **not checked**) |
| `pydantic-ai`, `adk` | v3 (with request ids) | v3 | v3 | v3 | A custom model base URL, MCP over HTTP |
| `langgraph`, `openai-agents`, `claude-agent-sdk` | Later | Later | Later | Later | As above; per framework, a spike first |

`v1`–`v3` are the plan's phases in the README. "—" means it doesn't fit: a harness takes a goal,
not a conversation. Framework versions are pinned when a runtime is built, checked live then.

## The Substrate features the layer uses

If a Substrate release changes one of these, the layer has to change too.

| Feature | Used for |
|---|---|
| `ateapi`: atespaces, ActorTemplates, actors (create, resume, suspend, delete), snapshot tags | Everything the controller and `agent-proxy` do |
| `ateapi` authentication and per-atespace authorization (`authz.bootstrapOwners`) | Only the controller and `agent-proxy` may change actors |
| Egress policies (`Create`/`UpdateActorEgressPolicy`): `https` and `http` rules with hostnames, `replace_headers` with `credential_uri` | Egress profiles; the agent's client credential kept outside the sandbox; a changed profile applied to running actors |
| Kubernetes Secrets credential provider and its namespace policy | Where that credential is read from |
| `atenet-router`: `ate-target-actor`, the `CONNECT` port (8444), `ingressAllowedSPIFFEIDs` | `agent-proxy` reaching an agent's port; only the proxy may connect |
| Wake-up probe (`/readyz`) | Knowing an actor is ready; waking it on the next request |
| Container env values ≤ 32 KiB | `AGENT_SETTINGS` |

## Substrate 1.1

1.1.0 is at release candidate 2 (10 Dec). Upgrading from 1.0.x is supported, but these changes
touch the layer:
- Worker egress is limited to the egress gateway and DNS, so all traffic, OpenTelemetry included,
  must go through the egress profile. The layer already works this way.
- A `credentialUri` must be in canonical form: no uppercase scheme, no `.` or `..` segments, no
  trailing `?` or `#`, at most 1024 characters.
- A custom gVisor SandboxConfig needs gVisor 20261026.0 or newer.

The layer moves to 1.1 after its final release, once the checks below pass on it.

## What isn't supported

- **MicroVM sandboxes:** they need nested virtualization the platform doesn't offer.
- **LKE Enterprise, or any Kubernetes before 1.37.**
- **Calling `ateapi` from a laptop:** it stays inside the cluster.
- **Model or API keys in an agent:** model and tool access go only through the gateways.
- **Agents that need inbound connections other than HTTP:** the router tunnels HTTP(S) only.

## Checks before relying on a cluster

1. `kubectl api-resources --api-group=certificates.k8s.io` lists `podcertificaterequests` and
   `clustertrustbundles`.
2. `uname -r` on a worker node is 6.8 or newer.
3. A `service` agent answers through `agent-proxy` on its own port.
4. A suspended `session` actor wakes on a request and the agent starts.
5. The egress gateway injects the Casdoor credential and the agent gets a token.
6. A sandbox can't reach `ateapi`, Argo CD or any host outside its egress profile.
