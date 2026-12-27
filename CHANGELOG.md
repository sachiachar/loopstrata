<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Changelog

What changed in each release, for people who use or follow Loopstrata. The newest release is first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## Unreleased

What is in `main`, and not in a release yet. Most entries are in [changes/](changes/README.md), a file for each pull request, until a release moves them here ([how](CONTRIBUTING.md#the-changelog)).

## 0.2.0 (27 December 2026)

**A customer is set up fully,** with its own sign-in, gateways, tools and rights. The controller did this for two customers on a real cluster, with Keycloak, agentgateway, Langfuse and Substrate. Neither customer reached the other's models, tools or traces. [The results](tests/two-customers/README.md#results) say what was tried.

**Don't use it in production.** Only a small test agent has run, with stand-ins for the model and the tools. `agent-proxy` and the identity broker are begun, but have no published images. Agents for a customer's users are the goal of 0.3.0, in the [roadmap](ROADMAP.md#030).

**Before you upgrade from 0.1.0,** read the entries below that say *Breaking* or *Before you upgrade*. Install [crds/](crds/) and [policies/](policies/) again.

### Added

- A rule that every pull request adds an entry to this changelog.
- A part of the driver for Keycloak. It gives each Org a realm with the Org's roles, and leaves another's realm as it is. It was [tested with a real Keycloak](tests/keycloak/README.md#results), 26.8.3.
- A rule that [every change starts from an issue](CONTRIBUTING.md#from-an-issue-to-a-release), a template for work, and [the plan of releases](ROADMAP.md#releases).
- A Model's `Available` now says whether its service answers, for the drivers `anthropic` and `openai-compatible`. The controller sends no key, so it doesn't say that the key works or that the model exists. The Secret for `anthropic` must name the host `api.anthropic.com`, and the command that the console shows does so.
- [An MCP server](src/assistant/README.md) for AI tools, such as Claude Code: `describe`, `read` and `draft`. It says what kinds and drivers there are, and which of them the controller has code for. For a change it gives the errors, the effect in words, the rights it adds, and who decides each part. It saves nothing ([issue 107](https://github.com/sachiachar/loopstrata/issues/107)).
- [The reader](docs/CONTROLLER.md#the-trimmed-copy) gives back a trimmed copy of a Tool's OpenAPI document, with its hash and its one server. The copy has only the Tool's operations and the components that they reference. The reader writes it again as JSON.
- An install file for agentgateway, [gateway.yaml](src/controller/drivers/gateways/agentgateway/gateway.yaml). A copy that stops finishes its open calls, of up to 5 minutes, and an autoscaler adds and removes copies. With agentgateway's own settings, a copy cut them after 55 s ([#158](https://github.com/sachiachar/loopstrata/issues/158)).
- The controller [keeps the trimmed copy](docs/CONTROLLER.md#keeping-the-copy) of a Tool's OpenAPI document in a ConfigMap of its own namespace. It deletes the copy when the document changes or is refused, and when the Tool is gone.
- [Design pages](docs/design/index.html) explain what is built so far, with diagrams and flows. Open the file in a browser ([issue 169](https://github.com/sachiachar/loopstrata/issues/169)).
- [A joint run](tests/agentgateway/README.md#the-joint-run) of the whole controller with a real agentgateway and a real Keycloak, on a kind cluster. Two Orgs' rights went from their AccessPolicies to the gateway, for Models only ([issue 171](https://github.com/sachiachar/loopstrata/issues/171)).
- An accepted AccessPolicy [records where each call of an OpenAPI Tool goes](docs/CONTROLLER.md#tool): the document's server, and each operation's method and path. They're taken from the trimmed copy that the controller keeps. A new version [waits a minute at most](docs/CONTROLLER.md#waiting-for-a-document) for a document that isn't read yet, and the version before stays in force meanwhile.
- Keycloak's driver can give each agent a client of its own. With it, a user's token becomes a token for one gateway of the agent's Org, and for no other.
- [The identity broker](docs/IDENTITY-BROKER.md), in [src/broker/](src/broker/). It checks which sandbox calls, and opens the request's id. Then it exchanges the user's token, and sends the call to the Org's model or tool gateway. So an agent needs no token. Its tests use stand-ins for Substrate, the identity provider and the gateway. It has no published image yet.
- [Its rights in Kubernetes](policies/identity-broker-rights.yaml). They let it read Holds, and its own namespace.
- agentgateway's driver says where each Model and an Org's Tools are. The identity broker needs these addresses ([#177](https://github.com/sachiachar/loopstrata/issues/177)).
- `agent-proxy`'s [reading of a user's message](docs/AGENT-PROXY.md#the-message), in [src/proxy/message/](src/proxy/message/). It refuses what two programs could read in two ways, and writes the rest again. A file's `raw` must be valid base64, and the proxy never opens a file's `url`.
- [tests/cluster/sandboxes.sh](tests/cluster/README.md#agent-proxys-own-code) runs `agent-proxy`'s way to a sandbox with a real Substrate. It passed: a request whose sandbox died ended after 39 to 43 seconds, and its message arrived once.
- `agent-proxy` is a program now, in [src/proxy/cmd/agent-proxy/](src/proxy/README.md#run-it). It tells the controller [which Holds it refuses for](docs/AGENT-PROXY.md#the-address-for-the-controller), and names one only when nothing that the Hold stops is under way.
- `tests/cluster/proxy-questions.sh` tries agent-proxy's open questions about Substrate on a throwaway cluster, and the proxy's design now has the answers.
- `agent-proxy` [chooses a sandbox](docs/AGENT-PROXY.md#choosing-a-sandbox) and sends it the message, once, in [src/proxy/sandboxes/](src/proxy/sandboxes/). It asks `/healthz` first, and each sandbox again every 15 seconds. Each request has a tunnel of its own. A request ends with `Interrupted` if [its sandbox dies](docs/AGENT-PROXY.md#when-a-request-ends-early), and doesn't wait for 5 minutes.
- `agent-proxy`'s [checks of a user's token and role](docs/AGENT-PROXY.md#tokens), in [src/proxy/](src/proxy/README.md). They use the record `signin-<org>` and the policy in force, so they know no identity product. They were tried with tokens of a real Keycloak 26.8.3.
- `agent-proxy` has [its port for users](docs/AGENT-PROXY.md#what-it-offers-to-clients). It lets only the edge in, checks the token and the role, limits each user, and gives the agent's card. Refusals have A2A's form, and those about a right are in the decision log.
- The first part of `agent-proxy`, in [src/proxy/](src/proxy/README.md): its view of the cluster. It knows Orgs, Agents, Holds and the two records of each Org, and refuses to answer when that is more than 30 seconds old. [policies/agent-proxy-rights.yaml](policies/agent-proxy-rights.yaml) has its rights: it only reads.
- [The request's id](docs/AGENT-PROXY.md#the-requests-id), in [src/requestid/](src/requestid/). `agent-proxy` seals the user's token into it for the identity broker, and signs it. It also names the sandbox, the Org, the Agent and the policy. So `agent-proxy` now sends a user's message to an agent, and gives back the reply. It needs two new flags, `--broker-key` and `--signing-key`.
- The controller gives each `service` Agent [its account](docs/CONTROLLER.md#what-is-built-of-an-agent). It makes a client at the identity provider, and puts the credential in the identity broker's namespace. The Agent's status says whether the policy in force grants what it needs, and whether the live gateways and the broker have it.
- The controller writes [`routes-<org>`](docs/IDENTITY-BROKER.md#what-the-controller-gives-it) for the identity broker: where an Org's gateways are, how to get a token for each, and its agents. This was tested with stand-ins for the products.
- **The first agent ran,** for two customers [on a real cluster](tests/two-customers/README.md#results). A signed-in user's request went through `agent-proxy` to a small test agent, and from there through the identity broker and agentgateway to a model and a tool. The model and the tools were stand-ins. No agent for real work has run yet.
- If an agent's program hangs or ends, [the controller makes its sandbox again](docs/CONTROLLER.md#what-is-built-of-an-agent). It waits until every replica of `agent-proxy` with a fresh view says that the agent doesn't answer.
- Manifests for [`agent-proxy`](src/proxy/README.md#in-a-cluster) and [the identity broker](src/broker/README.md#in-a-cluster). Their images aren't published yet.
- A test on a cluster of [what a suspend ends](tests/cluster/README.md#what-a-suspend-ends): it ended a sandbox's open connections.
- The controller starts a `service` Agent once it has its rights: [what is built](docs/CONTROLLER.md#what-is-built-of-an-agent). It releases a new version beside the one that serves, and switches when the new one answers. It makes a crashed sandbox again.
- The controller limits what each sandbox may reach, before all its other steps for an Agent. A host that's taken away goes also if the Agent isn't `Granted` any more.
- The controller asks each replica of `agent-proxy` [where it sends requests](docs/AGENT-PROXY.md#the-address-for-the-controller), before it deletes an earlier version's sandboxes.
- An agent gets `OTEL_EXPORTER_OTLP_HEADERS`, with the headers that [the platform fills in](docs/AGENT-GUIDE.md#what-youre-given).
- When an agent loses a host or a credential, the controller [replaces its sandboxes](docs/CONTROLLER.md#connections-that-stay-open), since open connections stay open there. The status names them in the new list `status.revisions.current.replacing`. After 15 minutes the controller waits no longer, and that can cut off requests. It was tested with stand-ins for the products.
- For who writes a driver for sandboxes: it has two more calls. `Reaches` says what a sandbox may reach now, and `Stop` suspends one.
- If the identity broker's or the traces' address changes, the controller [rolls](docs/CONTROLLER.md#when-the-platforms-part-changes) each running Agent to new sandboxes. No new version is needed. The old sandboxes serve until all the new ones answer. If these don't start, `RevisionReady` says `RollFailed`.
- With fewer `replicas`, the controller deletes the sandboxes that are too many. It first waits until no request can be under way there.
- A sandbox that crashed three times in 10 minutes is tried again only every 5 minutes. `RevisionReady` then says `Crashing`.
- The [driver for Substrate](src/controller/drivers/sandboxes/substrate/sandboxes.go) makes templates, starts and removes sandboxes, and limits what each may reach. A sandbox gets its egress policy before it runs. [It ran on a real cluster](tests/cluster/README.md#the-driver), with test agents.
- An agent finds the certificate authorities to trust in [three variables](docs/AGENT-GUIDE.md#what-youre-given): `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE` and `NODE_EXTRA_CA_CERTS`.
- One Tool that doesn't go live at a gateway no longer holds up the other changes. Nobody can use it, and it isn't `Published` until it's live ([how](docs/CONTROLLER.md#a-tool-that-doesnt-go-live)). The driver contract has `Live.Left` for it.
- The gateways' loop gives a gateway's driver the checked OpenAPI document of each approved Tool, and where its calls go ([the driver contract](docs/DRIVERS.md)). The controller keeps an old copy of a document [while a gateway may still use it](docs/CONTROLLER.md#keeping-the-copy).
- agentgateway's driver serves Tools with an `openapi` backend. Each gets [a small gateway of its own](.claude/skills/driver-agentgateway/SKILL.md#openapi-tools), which has only the approved operations.
  Set `openapi` in the provider's `config` to switch it on.
- [A run with two customers on a real cluster](tests/two-customers/README.md): the whole controller with a real Keycloak, agentgateway, Langfuse and Substrate. Users signed in, and one customer's users and traces never reached the other's. For Models only ([issue 210](https://github.com/sachiachar/loopstrata/issues/210)).
- [policies/controller-openapi.yaml](policies/controller-openapi.yaml): the namespace of agentgateway's small gateways, the controller's rights there, and [what it may not start](docs/CONTROLLER.md#what-the-admission-policies-refuse).
  Install it if a provider's config has `openapi`. The driver's check refuses a namespace without the label `loopstrata.org/small-gateways: "true"`.
- [The run with two customers](tests/two-customers/README.md#results) has OpenAPI Tools too. On a real cluster, the controller read each Org's document and started the small gateways. Users with different roles then called the Org's own API ([issue 228](https://github.com/sachiachar/loopstrata/issues/228)).
  Each Org's calls stayed its own, and the refused calls reached no API. No agent ran: the test plays it.
- [The reader](docs/CONTROLLER.md#the-tools-of-an-mcp-server) can ask an MCP server which tools it offers, in the form of July 2026 and in the older one. It gives back only the names that a Tool asked for ([issue 244](https://github.com/sachiachar/loopstrata/issues/244)).
- The controller accepts Tools with an `mcp` backend. It asks [the reader](docs/CONTROLLER.md#the-tools-of-an-mcp-server) which tools the MCP server offers, and gives an approved Tool to the gateway ([issue 245](https://github.com/sachiachar/loopstrata/issues/245)).
- An agent reads [the Tool's own words](docs/CONTROLLER.md#tool) in place of the backend's. agentgateway's driver replaces the server's instructions with the Tool's `description`, and an operation's description if the Tool has one. Before, the gateway didn't get these fields ([issue 246](https://github.com/sachiachar/loopstrata/issues/246)).
- [The run with two customers](tests/two-customers/README.md#results) has an MCP server for each Org, a stand-in that speaks both forms of the protocol.
- `agent-proxy` and the identity broker have metrics now, at `/metrics` on port 9090: [the proxy's](docs/AGENT-PROXY.md#logs-and-metrics) and [the broker's](docs/IDENTITY-BROKER.md#metrics). They show refusals, the load, the time that each adds, and how old its view of the cluster is. They name no user. Nothing collects them yet ([#282](https://github.com/sachiachar/loopstrata/issues/282)).
- To collect them, give the collector's namespace the label `loopstrata.org/collects-metrics: "true"`. The NetworkPolicies of both programs let in only such namespaces ([#282](https://github.com/sachiachar/loopstrata/issues/282)).
- An identity driver says [how a user's token is checked](docs/CONTROLLER.md#how-a-users-token-is-checked), as data. The controller writes it for each Org to the ConfigMap `signin-<org>`. It's for `agent-proxy`. Keycloak's record was checked with tokens of a real Keycloak 26.8.3.
- An Agent's status has `port` and `sandboxes`, for the revision that serves and for the candidate: where it listens, and which sandboxes have started ([reference](docs/REFERENCE.md#agent)). `agent-proxy` will send messages only there.
- The driver `langfuse`, for traces: [its skill](.claude/skills/driver-langfuse/SKILL.md) says how to set it up. It checks that a project is the Org's, and that its key can't read traces. It makes neither, since only a licence gives Langfuse an API for that. What it depends on was tried by hand with Langfuse 4.101.0. [A test](tests/langfuse/README.md) runs the controller with a real Langfuse. Langfuse runs on your computer or in the test cluster. The test passed with Langfuse in the cluster.
- The controller judges an Org's `TracesReady`, and puts [the key for traces](docs/CONTROLLER.md#the-key-for-traces) in the Secret `traces` in the Org's namespace. A key that can read traces goes to no Org, with the new reason `KeyCanRead`.
- The driver `agentgateway`, for the model gateway and the tool gateway: [its skill](.claude/skills/driver-agentgateway/SKILL.md). It renders the accepted rules of one part as Kubernetes resources. It deploys them in the Gateway's namespace, and asks each copy of the gateway which rules it uses. Each rule checks the token's issuer and the agent together. So Orgs with issuers of their own can share it (`org-issuers`). What it can't enforce is left out, with the reason. A Tool's backend must be a Service in the Org's own namespace. [A run on kind](tests/agentgateway/README.md) used agentgateway 1.8.1 and two copies. In it, each Org reached only its own grants. In five rounds, each copy refused a removed right before Live said `all`. This isn't proof of an order. Live said `some` while a copy was cut off. A Model at Anthropic's API answered through it, in Anthropic's format.
- The interface of a gateway's driver, in three steps: render, deploy and live, as [issue 33](https://github.com/sachiachar/loopstrata/issues/33) agreed. The types that the steps take and give are provisional.
- [policies/controller-agentgateway.yaml](policies/controller-agentgateway.yaml): the controller's rights in the namespace of an agentgateway Gateway.
- The controller's [gateways' loop](docs/CONTROLLER.md#what-the-gateways-loop-does-now) judges the Platform's `GatewaysDeployed`. It renders each gateway from what was accepted only, and deploys one configuration at a time. A gateway's configuration is live only when the driver says that each copy has it. One Org's change can make a deploy fail. Then the loop leaves out only that change, but still takes away the rights that it removes. A change that only takes rights away is never left out. If such a deploy fails, the loop sends it again, later and later. The records `live-<org>--<provider>` and `live--<provider>` say what's live and what's being deployed. So a restart in the middle of a deploy sends nothing twice. It was tested with a stand-in for the gateway, and stopped after each write.
- [The format of the records](docs/CONTROLLER.md#what-it-stores): JSON with names such as `org`, `token` and `agents`, and a test that fixes them. A Credential in JSON gives only its Secret's name and hosts, never a value.
- `live-<org>--<provider>` holds each policy record once, by its hash, and two at most. So an AccessPolicy of 400 KiB fits twice. An Org's new policy waits in one part while the other part deploys an older one. Meanwhile, that part still takes away what the new policy takes away. The rules aren't in that budget.
- [A gateway that the Platform no longer uses](docs/CONTROLLER.md#what-the-gateways-loop-does-now) gets a configuration without rights. Its records go only when that's live. This is so also for an Org that moves to another gateway, and for a provider whose driver isn't a gateway's any more. `live--<provider>` records where each part's last deploy went: the driver and its settings. If they change, such as agentgateway's `namespace`, the loop first takes the rights away there, with those settings. Only then does it deploy at the new place. If the provider is taken out of the Platform, `GatewaysDeployed` stays `False`. Its message says to put the provider back until its rights are removed.
- The provisional interface `Tokens`: an identity driver tells a gateway how to know an Org's tokens. Keycloak's driver has it.
- The two reasons `Deploying` and `NotLive`.
- [The reader](docs/CONTROLLER.md#reading-what-an-org-points-to), a program without rights and without credentials, opens a Tool's OpenAPI document for the controller. It refuses another Org's Services and the platform's own addresses. For a public name, it also refuses private, loopback and metadata addresses, and the ranges of the required setting `--also-refuse`. This holds through an alias, a redirect, a server in the document, or a name whose address changes. [deployment.yaml](src/controller/deployment.yaml) runs it with a NetworkPolicy. [A script](tests/reader/README.md) tries the two on a kind cluster: the reader's pod can't reach the API server, the node, a metadata address or a namespace that isn't an Org's.
- The controller's loop for [Tools](docs/CONTROLLER.md#tool) sets `OperationsFound`.
- The controller's [loop for AccessPolicies](docs/CONTROLLER.md#accesspolicy). It accepts a version only if the gateways can enforce all of it, and keeps it in `policy-<org>`. A version that's refused leaves the one before in force. If an AccessPolicy is deleted, its rights stay for now. It was tested with a stand-in for the gateway, and stopped after each write.
- A grant holds only for what was accepted. The record has the uid of each Agent and Tool. It also has each Tool's host and [`actsAs`](docs/CONTROLLER.md#tool), and each operation's effect and name at the backend. What's made again, added or changed since gets nothing until the AccessPolicy changes. The message of `Enforceable` names it. The host of an `mcp` backend is held to the record too. A change of only a Tool's `credential` still needs no approval.
- The loop reads the names of Agents and Tools from the API server, and not from its copy in memory. So a name that only that copy lacks is still recorded.
- If `policy-<org>` is lost, the loop [makes it again](docs/CONTROLLER.md#a-lost-record) from a gateway's record. If the records with the present spec differ, it takes none.
- `Published` of an AccessPolicy and of a Tool with an `openapi` backend, from the gateways' records. It's `False` if the gateway refused the change, or if its driver left a part of it out.
- The reason `TooLarge`: a policy of more than 400 KiB, or whose rules [don't fit in a gateway's record](docs/CONTROLLER.md#what-it-stores).
- [The controller's images](src/controller/README.md#the-images): the controller and the reader, from one [Dockerfile](src/controller/Dockerfile). [images.yaml](.github/workflows/images.yaml) publishes them to `ghcr.io` with a provenance attestation, only for a commit on `main` whose checks passed. A release tag publishes the release's images. Once a day, the workflow publishes daily images in packages of their own, if the controller's files changed. Each is tagged with the next release and the date, such as `0.2.0-dev.20261219`. A release deletes the daily images. Pull requests build no image. Each image runs as user 65532, with no shell. Dependabot updates their base images.
- [Decision 0014](docs/decisions/0014-openapi-tools.md) says why each OpenAPI Tool gets a checked document and a small gateway of its own, what we refused, and what's weak in the design ([issue 84](https://github.com/sachiachar/loopstrata/issues/84)).
- [The roadmap](ROADMAP.md#later) now has answers as a stream, over server-sent events, and voice agents, over WebSockets. Neither has a release yet.
  [`agent-proxy`'s design](docs/AGENT-PROXY.md#not-designed) lists what voice must answer first.

### Changed

- The last build step and the first check for a stable version 1 now say what they must prove: Loopstrata installs from git on an empty cluster, and agents answer. They no longer name a demo that isn't in this repository.
- [The roadmap](ROADMAP.md) now says the goals of each release in plain words, and how to see that they're met. It uses the releases' numbers, and names no product.
- **Breaking:** Orgs whose tokens have different issuers can't share a gateway, or a code sandbox reached directly, that accepts only one issuer. Before, the checks missed this if an Org named the shared one in its own `use`. Give such an Org gateways of its own. With Keycloak, this holds for each Org.
- Dependabot no longer proposes a new minor version of the Kubernetes libraries or of controller-runtime. They must move together, so a person moves them.
- Dependabot no longer proposes a new version of Substrate's Go module. Version 1.1.0 needs a pre-release of the Kubernetes libraries, and the controller does not build with it. A person moves the module together with the installed Substrate.
- `check_resource` refuses a namespace that isn't a valid name, such as one with `../` in it. A namespace becomes part of a file's path.
- The console refuses YAML with aliases, or with the same field twice, and says on which line.
- In the console, a draft with several Tools opens each of them to the roles that were chosen, and not only the first. A new agent that every role may use says so in the draft's effect. A policy that the console makes itself is checked before it's shown.
- The [design pages](docs/design/index.html) say that the identity broker is built, and that a test agent called a model and a tool through it.
- The website says that the first drivers are begun: for sign-in, sandboxes, models and gateways. The README says that the controller also handles tools and the gateways' configuration.
- [ARCHITECTURE.md](docs/ARCHITECTURE.md#whats-built-today) says which parts are built, and how each was tested. It now has the reader, and says that the controller also writes Kubernetes objects, such as agentgateway's configuration.
- [ARCHITECTURE.md](docs/ARCHITECTURE.md) names Keycloak for sign-in, and agentgateway as both the model gateway and the tool gateway. It no longer names Casdoor.
- The website opens with a picture of how calls are checked and the commands that start the console, and shows four pages of the real console. It lists the products that plug in, says which drivers are begun, and shows the releases of the roadmap.
- `examples/acme` and the console's demo use Keycloak for sign-in, and agentgateway as the Platform's gateways. The Org `acme` has gateways of its own, with the driver `akamai-ai-api-manager`. agentgateway's driver can't enforce Acme's limits and budgets yet ([issue 119](https://github.com/sachiachar/loopstrata/issues/119)).
- In the demo, an Org that you add uses agentgateway. The checks then say that the `in-house` models aren't available to it, because agentgateway's driver can't sign in with OAuth yet.
- The README's example and the documents use Keycloak for sign-in and agentgateway for the gateways, and no longer Casdoor. ([issue 118](https://github.com/sachiachar/loopstrata/issues/118))
- The website shows how Loopstrata works with the products around it: how it sets up each product from git, and the path of one request. On a phone, the diagram stacks from top to bottom.
- [ROADMAP.md](ROADMAP.md) says what 0.2.0 has. [ARCHITECTURE.md](docs/ARCHITECTURE.md) says that an accepted AccessPolicy's rights reach the gateways' configuration ([issue 134](https://github.com/sachiachar/loopstrata/issues/134)).
- The first picture on the website shows both halves of the design: your teams' resources, which Loopstrata's controller turns into a platform of sign-in, sandboxes, gateways, knowledge and traces; then an agent's run inside it, as the signed-in user, with no key, and with each call checked. It also shows where a call is refused: at the sandbox's edge, or at the gateways.
- The reader refuses a document that no gateway can serve safely. Examples are a header that a model could set and a `$ref` to another document. Another is more than one server, even on one host. The Tool's `OperationsFound` is then `False`, with the new reason `UnsafeDocument`. A copy of more than 960 KiB gives `TooLarge`.
- A document that a Tool accepted before can now be refused. Examples are a document with two servers, such as `/v1` and `/v2`, and one with a path item that's a `$ref`.
- The first picture on the website shows agent-proxy, which checks the user's token and starts the sandbox, and the identity broker, which adds the token outside it. Its two halves, setting up and running, are framed and numbered, and it has fewer labels.
- agentgateway's driver writes only the objects that differ, 16 at a time. It wrote or read each object one after the other. With 4,000 objects, a deploy without one Org took 1.6 s, and 6.7 s before ([#154](https://github.com/sachiachar/loopstrata/issues/154)).
- A change of one Org no longer writes the gateway rules of every other Org. agentgateway's driver gives each Org's rules a hash of their own. The route that says which configuration a copy uses keeps the hash of the whole. With 16,000 objects, a deploy without one Org takes 1.6 s, and took 14 s ([#155](https://github.com/sachiachar/loopstrata/issues/155)).
- The response header `x-loopstrata-config` at agentgateway has the hash of the Org's own part, and no longer that of the whole configuration.
- A deploy of a gateway writes only the `live-<org>--<provider>` records of the Orgs that it changes. The record `live--<provider>` names the others in a new field, `kept`. Before, each deploy wrote every Org's record twice. Records of the version before still work ([#155](https://github.com/sachiachar/loopstrata/issues/155)).
- agentgateway's driver asks up to 16 copies of the gateway at the same time which configuration they have, with one connection for each. It asked one after the other ([#156](https://github.com/sachiachar/loopstrata/issues/156)).
- The website no longer links to the repository, which is private while it's reviewed for open source. It has short extracts of the design instead, and a contact form, which also takes vulnerability reports. llms.txt points to them. The licence, Apache 2.0, is now called planned.
- A change to what is built, or to how it works, also updates the [design pages](docs/design/index.html), in the same pull request ([issue 172](https://github.com/sachiachar/loopstrata/issues/172)).
- An agent's client at Keycloak has a part of the Agent's uid in its id. An Agent that's deleted and made again gets another id, audience and secret. The design now says that a deleted Agent's client is deleted, and not only disabled.
- **All Tools of an Org are at one address at agentgateway,** `/tools/<org>`. Before, each Tool had its own, `/tools/<org>/<tool>`, and that's gone. An agent sees only what it's granted. If one Tool's server fails, the others go on. The descriptions that an agent reads in place of the servers' instructions are those of its own Tools. **An Org's MCP servers need a form of the protocol in common:** with one of only 2025-06-18 and one of only 2026-07-28, a client can lose the Tools of the second ([#177](https://github.com/sachiachar/loopstrata/issues/177)).
- **Models see a tool as `<tool>_<operation>`,** with one underscore instead of two. So the names of a Tool, a Knowledge and a Memory may be one character longer.
- agentgateway's driver leaves out an operation whose name a model API would refuse: longer than 64 characters with the Tool's name, or with a dot in the backend's name.
- `agent-proxy` and the identity broker share one view of the cluster, in [src/controller/follow/](src/controller/follow/). Nothing changes for `agent-proxy`.
- The controller has new rights: it reads an Agent again before it makes anything for it, writes its status, and writes Secrets and ConfigMaps in `loopstrata-broker`. **Install [policies/controller-rights.yaml](policies/controller-rights.yaml) and [policies/identity-broker-rights.yaml](policies/identity-broker-rights.yaml) again before an upgrade.**
- The controller looks at an Agent that serves every 15 seconds, and not every minute. So it notices a crash sooner.
- **Before you upgrade:** the controller needs two new flags, `--identity-broker` and `--agent-proxy`. It doesn't start without them. Install [policies/agent-proxy-rights.yaml](policies/agent-proxy-rights.yaml) again too, and take the new volume from [deployment.yaml](src/controller/deployment.yaml).
- The names of the keys in an Org's Secret `traces` have the store's host in them. So a new store's key can't go to the store before.
- **Before you upgrade:** install [crds/](crds/) again, for the new list.
- A right that's taken away in an AccessPolicy is deployed to the gateways at once. It took about a minute. It no longer waits for other changes, or for a deploy that a cut-off copy keeps open. [Issue 183](https://github.com/sachiachar/loopstrata/issues/183).
- The audience of a gateway's tokens comes from its provider in the Platform: its `audience`, or its name, and then `-models` or `-tools`. Before, it was always `loopstrata-models` or `loopstrata-tools`, and the setting had no effect. A Platform in which two providers get the same audience isn't `Ready`. [Issue 185](https://github.com/sachiachar/loopstrata/issues/185).
- If a Tool doesn't go live at a gateway, the gateways' loop sends the same configuration again, after 30 seconds and then later and later ([how](docs/CONTROLLER.md#a-tool-that-doesnt-go-live)).
- [The driver contract](docs/DRIVERS.md#what-a-driver-must-do): a driver may name a Tool in `Live.Left` once nobody reaches more of it than the deploy gives. Before, nobody could reach it at all.
- The gateways' loop reads each kept OpenAPI document only once, and not at each look.
- A Tool stays live if its OpenAPI document can't be read any more. The gateway goes on with [the last checked copy](docs/CONTROLLER.md#a-document-that-cant-be-read-any-more), and the Tool's `OperationsFound` shows the fault. Before, the Tool went after about 30 seconds ([issue 214](https://github.com/sachiachar/loopstrata/issues/214)).
- [controller-substrate.yaml](policies/controller-substrate.yaml) leaves out the namespace of the small gateways. Before, it refused every new Deployment by the controller, so it could make no small gateway.
- An accepted AccessPolicy records [the kind of each Tool's backend](docs/CONTROLLER.md#tool), and the whole address of an MCP server. If one of these changes, nobody gets the Tool until the AccessPolicy changes. A policy that was accepted before grants no `mcp` Tool: change it once after the upgrade.
- The driver contract: a gateway's `Live` can name an Org's Model that doesn't go live, as `Model <org>/<model>`, and not only a Tool ([#252](https://github.com/sachiachar/loopstrata/issues/252)).
- Limits, budgets and OAuth in agentgateway's driver, and Acme's move to agentgateway, are now in 0.3.0 ([issue 253](https://github.com/sachiachar/loopstrata/issues/253)).
- The tests use Keycloak 26.8.4, which corrects security problems of 26.8.3. The driver and `agent-proxy`'s token checks [passed with it](tests/keycloak/README.md#results). The run with two customers used it too ([#257](https://github.com/sachiachar/loopstrata/issues/257)).
- **Before you upgrade:** move Substrate to 1.1.0, with [its own guide](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/guides/upgrade.md). [What changes for us](docs/COMPATIBILITY.md#from-101-to-110) is short.
- **A sandbox that's larger than every worker** still gets the reason that no worker has room. Substrate 1.1.0 answers with another code for it. Without this change, the status would have blamed the agent's image.
- The three rules for every driver are final: mark objects, log decisions, and send a credential only to the hosts that its Secret names. [Decision 0015](docs/decisions/0015-mark-objects-log-decisions.md) has the first two, and [0009](docs/decisions/0009-secrets-name-their-hosts.md) the third. agentgateway's driver doesn't write the decision log yet ([issue 276](https://github.com/sachiachar/loopstrata/issues/276)).
- **Two Orgs can't share one Langfuse provider any more.** The driver no longer has `org-projects`, which was never true without a licence. Give each Org a provider of its own, in its `use.traces`. The console's *Add an Org* [doesn't ask for one yet](src/console/README.md#add-a-second-org).
- The controller may keep one Secret, `traces`, in an Org's namespace, and may bind the ClusterRole `loopstrata-org`. Install [policies/controller-rights.yaml](policies/controller-rights.yaml) again.
- The controller's Role in `loopstrata-system` may get, list, create, update and delete ConfigMaps.
- A provider whose driver isn't a gateway's makes `GatewaysDeployed` `False`, with the reason `WrongPart`. The drivers' set doesn't check it.
- An Org whose AccessPolicy needs a feature that its gateway lacks, such as `rate-limits`, gets no rights at that gateway. Other Orgs aren't affected.
- A run of a loop that the controller's stop ends isn't logged as an error any more.
- The Go tests in CI may take 25 minutes instead of 15. The loops' tests alone take about 12.
- The controller may write the status of AccessPolicies.
- The gateways' loop uses `policy-<org>` only if it has the Org's owner mark. A refused change in `live-<org>--<provider>` also names its policy record.
- If an Org's rules grow too large for its record, the gateways' loop leaves out that Org's change only. The other Orgs' changes go live.
- The controller's tests wait less for the API server. The Go job in CI may take 30 minutes, and the documented command for the controller's tests has `-timeout 25m`.
- [With Argo CD](docs/CONTROLLER.md#with-argo-cd), Agents and Tools get no health check, and an AccessPolicy goes in a later sync wave than its Agents and Tools. So a Tool that isn't approved, or is broken, stops no wave. Argo CD then shows no health for Agents and Tools. This was read in Argo CD's code, and not tried on a cluster. The health check isn't written yet. The wave of Knowledges, Memories, Evals and Loops isn't settled. Nor is what to do when an earlier wave stops a change of the policy.
- Each pull request now adds its changelog entry as a file of its own, in [changes/](changes/README.md), and not in this file. Two pull requests then don't conflict here. For a release, `src/release/changelog.py` moves the entries into this file.
- [Dependabot's](CONTRIBUTING.md#dependabot) pull requests for new versions of dependencies need no issue and no changelog file. A release adds one entry for them.
- Dependencies are updated.

### Removed

- The `casdoor` driver and its skill. Keycloak is now the only identity driver, and it gives each Org an issuer of its own ([issue 118](https://github.com/sachiachar/loopstrata/issues/118)).

### Fixed

- The 0.1.0 section below now says the same about sign-in as the release notes: it will probably start with Keycloak, not Casdoor.
- A test of the controller's engine failed about 1 time in 10, with "ran 2 times for one change". Its loop read a Model with the controller's rights, which don't allow it. So each run ended with an error, and was tried again a second later. The test now reads with its own rights. Two of its checks couldn't fail before, and now can. [Issue 128](https://github.com/sachiachar/loopstrata/issues/128).
- The website's list of drivers no longer names Casdoor, whose driver is gone ([issue 132](https://github.com/sachiachar/loopstrata/issues/132)).
- A right that's taken away leaves the gateway also when a deploy has too many objects to finish in time. The driver removes what's gone before it writes anything. Before, some routes of an Org that left stayed until a later deploy.
- A copy of a gateway that still has an earlier configuration of the controller's causes no new deploy. The gateways' loop waits for it, and `GatewaysDeployed` names it. After 30 seconds, and then later and later, it sends the live configuration again, in case somebody put the earlier one back ([#156](https://github.com/sachiachar/loopstrata/issues/156)).
- agentgateway's driver leaves out a Model or a Tool of an Org when so many agents may use it that their rule is longer than agentgateway takes. The AccessPolicy then isn't `Published`, and says why. Other Orgs keep theirs. Before, the driver sent the rule as it was ([#157](https://github.com/sachiachar/loopstrata/issues/157)).
- A copy of agentgateway that stops no longer holds back `Published`. Before, a deploy wasn't live until that copy had finished its open calls: up to 5 minutes with the new settings ([#158](https://github.com/sachiachar/loopstrata/issues/158)).
- [CONTROLLER.md](docs/CONTROLLER.md) names the drivers for Langfuse and agentgateway, which the program has. [DATA-MODEL.md](docs/DATA-MODEL.md) says twelve kinds, not eleven.
- A test of a policy that grows too large no longer fails by chance. It looked at the gateway before the Tool was back ([#175](https://github.com/sachiachar/loopstrata/issues/175)).
- Agents' traces are kept: Substrate's router marked most requests as not to be recorded. `agent-proxy` now sends the header `x-client-trace-id`, which stops that.
- An AccessPolicy that goes back to an earlier version isn't `Published` while a copy of the gateway can still have the version in between.
- A test of a sandbox that dies no longer fails by chance. The script read a client's answers before the first one was there ([#191](https://github.com/sachiachar/loopstrata/issues/191)).
- A test of the second controller no longer fails by chance. It took lines that the libraries can log at a normal stop for faults ([#195](https://github.com/sachiachar/loopstrata/issues/195)).
- The test of the whole controller no longer fails by chance. It went on before a Tool's last message was written ([#209](https://github.com/sachiachar/loopstrata/issues/209)).
- The controller reads a Tool's OpenAPI document again only when a spec changes, after a fault, or [every 10 minutes](docs/CONTROLLER.md#what-wakes-a-loop).
  Before, each change of the Platform's status had it read the documents of every Tool of every Org, such as when one Org's rights were deployed at a gateway.
- An OpenAPI Tool is `Published` only once each copy of agentgateway reaches its small gateway, and agentgateway has the keys of the Org's issuer. Before, calls could fail for up to 25 s after that. A Tool that's taken away and comes back at once stays `NotLive` until DNS has its new address, which can take a minute ([#224](https://github.com/sachiachar/loopstrata/issues/224)).
- The test of the whole controller no longer fails by chance when a Tool's last message takes up to 30 seconds. It waited 20 seconds ([#226](https://github.com/sachiachar/loopstrata/issues/226)).
- The test of a gateway that refuses every configuration no longer fails by chance. It moved the clock before the controller had saved the time of the next try ([#227](https://github.com/sachiachar/loopstrata/issues/227)).
- agentgateway ended each tool call after 10 seconds, although an agent may wait for minutes. Its driver now sets a limit of 5 minutes, the longest request, for a Tool and for its small gateway. The next deploy replaces each small gateway once, since its file changes.
- A Model or an MCP Tool isn't called live while agentgateway has no keys for its Org's tokens. The AccessPolicy's `Published` is then `False`, with the new reason `KeysMissing`. Before, it could be `True` while each valid token got 401. Other Orgs go on as usual ([#252](https://github.com/sachiachar/loopstrata/issues/252)).
- The identity broker counts a body until the answer ends. Before, it stopped when the gateway began to answer, but the body was still in memory. So many long answers could take more than [the limit for all bodies](docs/IDENTITY-BROKER.md#limits) ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- One Org can't take all of the identity broker's memory for bodies any more. With several Orgs, each gets half at most. `--body-memory` must now have room for two of the largest bodies ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- If another role or agent gets an operation while another Tool of the Org moves, agentgateway's driver keeps it for those who had it and still have it. Before, nobody could use it until the move had ended ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- The identity broker passes on a gateway's `Retry-After` ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- The daily images are built also when a merge comes shortly before: [images.yaml](.github/workflows/images.yaml) waits for the commit's checks, and a new merge to `main` no longer cancels them.
- The documents, the design pages and the website's summary for AI tools say that the controller has the loop that starts agents, and that the identity broker exists.
- The [decision files](docs/decisions/README.md) 0008 and 0012 say "Accepted": their issue closed on 26 December 2026. The skill of agentgateway's driver says what ran with one address for all of an Org's Tools.

### Security

- The controller checks each trimmed copy again, and doesn't trust the reader. It applies the same rules, and must get the same bytes. An answer that has no copy, or one that fails, gives `NoAnswer`.
- The reader reads the keys of an OpenAPI document by their exact names. Before, a key such as `operationid` could hide that two operations have the same `operationId`.
- A server's address in the copy has nothing of the query in the document's own address. That query can be a token.
- An Org's team can't turn an approved operation into another call any more by changing its OpenAPI document, such as a `GET` into a `DELETE`. Nobody gets such an operation until the AccessPolicy changes. After the upgrade, change each AccessPolicy that grants an OpenAPI Tool once: a record from before grants none of its operations.
- Loopstrata is now designed for Substrate 1.1.0, whose sandboxes use gVisor `20261207.3`. The gVisor releases of 1.0.1 have published flaws: together they let an image become root on the node. [COMPATIBILITY.md](docs/COMPATIBILITY.md#the-gvisor-release) has the lowest release that we accept, `20261130.0`.
- The record of an earlier identity provider goes before all other steps. It also goes if the Org's place at the provider is another's.

## 0.1.0 (17 December 2026)

The first release. It has the API, its checks, a console over a simulated platform, and the first part of the controller.

**No agent runs on it yet.** Only one driver is begun, and it does a small part of its work. Don't use it in production. Version 1 of the [roadmap](ROADMAP.md) will be the first that runs agents.

### Added

**The API**
- Twelve kinds in the group `loopstrata.org/v1alpha1`: Platform, Org, Model, EgressProfile, AccessPolicy, Tool, Knowledge, Memory, Agent, Eval, Loop and Hold. [REFERENCE.md](docs/REFERENCE.md) has every field and rule.
- The [CRDs](crds/), to install the kinds in a Kubernetes cluster.
- Checks that resources are valid and fit together. They refuse addresses outside the Org, hosts that aren't full names, and the platform's reserved names.
- Budgets in tokens or in money, with prices, a currency and a warning.
- Two sets of examples: [acme](examples/acme/), with only what version 1 of the roadmap accepts, and [demo](examples/demo/), with what comes later.

**Drivers: descriptions, and a part of the first one**
- [The driver contract](docs/DRIVERS.md), so that another vendor's product can plug in.
- A part of the driver for Agent Substrate. It gives each Org its space in Substrate, and lets that space read the Org's own labelled Secrets. It was [tried on a cluster](tests/cluster/README.md#the-driver), with Substrate 1.0.1.
- Descriptions and settings for the products below. Apart from that part for Agent Substrate, the code that would use them isn't built.

| For | Products |
|---|---|
| Identity | Casdoor, as a description only. Its driver isn't planned first: see below |
| Model and tool gateways | Akamai AI and API Manager |
| Model services | Anthropic, and any service with an OpenAI-compatible API |
| Sandboxes | Agent Substrate |
| Generated code | Akamai Functions, Agent Substrate |
| Knowledge | RAGFlow |
| Memory | OKF |
| Evals | Metis |
| Traces | Langfuse, and any store that accepts OTLP |
| State | PostgreSQL |
| History and the audit record | S3-compatible storage |

**Sign-in will probably start with Keycloak, not Casdoor.** [Issue 54](https://github.com/sachiachar/loopstrata/issues/54) proposes it, and is open for comments until 24 December 2026. Nothing for Keycloak is in this release.

**The controller: step 1 and a part of step 2, of [ten](docs/CONTROLLER.md#the-order-to-build-it-in)**
- [The program](src/controller/README.md), in Go, with loops for Platform, Org, Model and EgressProfile. They were tested on a real API server, with stand-ins for the products.
- The same checks as in Python. Both languages share their test cases.
- A Deployment with two replicas. It needs Agent Substrate in the cluster. No image is published. It ran in a cluster once, on 17 December 2026.

**Security**
- [Admission policies](policies/) that limit who may write status, Secrets, Holds and Loopstrata's kinds. One also limits what the controller may change in Agent Substrate.
- The rights of the controller and of a Platform admin, kept as small as possible.

**The console**
- [A web console](src/console/README.md) to define agents, approve their rights, follow a release and stop an agent. The platform behind it is simulated.
- Two ways to start: a demo, or an empty platform to set up.
- Views for a Platform admin and an Org admin.
- Traces from a Langfuse server, if you connect one.

**The design and its documents**
- The design of [the controller](docs/CONTROLLER.md), [the identity broker](docs/IDENTITY-BROKER.md), [`agent-proxy`](docs/AGENT-PROXY.md) and [the audit record](docs/ARCHITECTURE.md#the-audit-record). The last three aren't built.
- [A guide](docs/AGENT-GUIDE.md) for people who build agents, and [thirteen architecture decisions](docs/decisions/README.md).
- [A test broker](tests/broker/README.md) and [a throwaway cluster](tests/cluster/README.md), to try the design on Agent Substrate. They ran on LKE on 17 December 2026. [The results](tests/cluster/README.md#results) say what was tested.

### Known limits

- No Org gets ready, because the drivers for sign-in and the gateways are missing.
- The API is `v1alpha1`, so it can still change in ways that break your files. Some [decisions](https://github.com/sachiachar/loopstrata/issues?q=is%3Aissue+label%3Adecision) are open for comments.
- The controller reads the other eight kinds, and does nothing with them.
- The controller deletes nothing yet. [What happens until then](docs/CONTROLLER.md#deleting-and-cleaning-up).
- The console has no sign-in. Run it only on your own computer.
