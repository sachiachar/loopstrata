# How agent-layer works with Substrate

The controller decides what should run, where requests go and who may act; Substrate runs it.
The platform around them (identity, the knowledge base, the gateways, tracing) is configured by the
controller from the same resources, so a new agent or customer needs no change anywhere else.

## The picture

```mermaid
flowchart TB
    git[("git<br/>Org · Agent · Tool · Knowledge<br/>AccessPolicy · EgressProfile<br/>AIGateway · MCPGateway · Model")]
    argo["Argo CD"]
    user(["Signed-in user<br/>AskSachi or another front end"])

    subgraph layer["agent-layer"]
        ctl["controller"]
        proxy["agent-proxy<br/>checks the user's token,<br/>picks or starts the sandbox"]
    end

    subgraph substrate["Agent Substrate"]
        api["ateapi<br/>templates · actors · snapshots<br/>egress policies"]
        router["atenet-router"]
        subgraph sandbox["actor sandbox (gVisor)"]
            shim["identity shim"]
            agent["agent<br/>native or a framework"]
        end
        egress["egress gateway<br/>allow-list, credential injection"]
        store[("snapshots<br/>Object Storage")]
    end

    subgraph platform["platform"]
        idp["Casdoor"]
        aigw["AI Gateway"]
        mcpgw["MCP Gateway"]
        kb["RAGFlow"]
        lf["Langfuse"]
    end

    git --> argo -- "resources" --> ctl
    ctl -- "templates, actors,<br/>egress policies, suspend" --> api
    ctl -- "organizations and clients · datasets ·<br/>projects · gateway configuration" --> platform
    proxy -- "start a session or run" --> api
    user --> proxy -- "mTLS, ate-target-actor" --> router --> shim --> agent
    agent -- "127.0.0.1" --> shim
    shim --> egress
    egress --> idp
    egress --> aigw
    egress --> mcpgw
    egress --> lf
    mcpgw --> kb
    api --- store
```

## Who does what

| Concern | agent-layer | Substrate | Platform |
|---|---|---|---|
| What an agent is | The Agent: archetype, runtime, settings | — | — |
| Customers, their tools and knowledge | Org, Tool, Knowledge: kept in the identity provider, the knowledge base and the gateways | — | Casdoor, RAGFlow |
| Gateway configuration | Rendered from Models, Tools and AccessPolicies; deployed | — | The gateways enforce it |
| Sandboxes | Which to create and when | Isolation (gVisor), limits, scheduling on workers | — |
| State across idle time | When to suspend (`idle:`) | Suspend, resume, snapshots in Object Storage | — |
| Getting a request to an agent | Which actor (`agent-proxy`) | Routing by `ate-target-actor`; waking a suspended actor | — |
| Where an agent may connect | The named egress profile | Enforcing it; injecting the agent's own client credential | — |
| Acting as the user | The identity shim (RFC 8693 exchange) | — | Casdoor issues the tokens |
| Model and tool access | — | — | AI Gateway, Firewall for AI, MCP Gateway, tool rights |
| Whose data it is | — | — | The business API |
| Who may deploy | Review in git (CODEOWNERS on AccessPolicy and EgressProfile); Argo CD applies | `ateapi` admits only the controller and `agent-proxy` | — |
| Traces | The shim adds `traceparent` | — | Langfuse |

## How each archetype maps to Substrate

| Archetype | Template | Actors | Suspended | Reached |
|---|---|---|---|---|
| `service` | One per agent version: image, limits, `AGENT_SETTINGS` | `<agent>--<version>`; two while a new version is gated | Never | `agent-proxy` sends to the oldest ready version |
| `session` | Same, plus a warm snapshot tag | `<agent>--s-<hash of user and session>`, created from the tag on the first message | After `idle:` | `agent-proxy` by session id; the router wakes it |
| `task` | Same | `<agent>--t-<run id>`, one per run | When done; deleted after `retain` | `agent-proxy` starts it for a person, reads `/status` and `/result` |
| `scheduled` | Same | As `task` | As `task` | The controller on `schedule.cron`, or `agent-proxy`'s `/trigger` |

Actors that `agent-proxy` reaches on the agent's port, not 80, go through the router's `CONNECT`
port (8444). Each actor gets an egress policy built from the agent's egress profiles (next section).

## From egress profile to egress policy

The controller builds the policy when it creates an actor, and again when a profile changes:

1. **Collect** the profiles the agent names, from git.
2. **Fill in** `${...}` from the Platform and the Org's gateways, and `{agent}` with the agent's name.
3. **Check**, and refuse to deploy on any failure:
   - every host is a hostname: no IP addresses, no `localhost`, nothing under `.svc` or
     `.cluster.local` unless the profile is marked `internal: true` by the security owner;
   - no wildcard (`*.example.com`) on a rule that adds a credential, since every matching host
     would receive it;
   - `https` only; plain `http` is allowed only with `internal: true`;
   - every credential's Secret exists in the agents' secrets namespace.
4. **Merge** the rules into one list. The same host in two profiles with different credentials is
   an error.
5. **Translate** each rule into Substrate's `EgressRule`:

   | Profile | Substrate egress policy |
   |---|---|
   | `https: { hosts, ports }` | `https: { hostnames, ports }` (port 443 unless given) |
   | `credential: { header, prefix, secret: <name>/<key> }` | `effects.replace_headers: { header, prefix, credential_uri: ate-secret://k8s.io/default/<secrets namespace>/<name>/<key> }` |
   | `http: { hosts }` (`internal` only) | `http: { hostnames }` |

6. **Apply** it with `CreateActorEgressPolicy` on a new actor, or `UpdateActorEgressPolicy` on
   every running actor of the agent.

Substrate's egress gateway then terminates each HTTPS connection, checks its hostname against the
policy, and adds the credential when the request carries that header. Everything else is
refused. Because it matches names rather than addresses, gateways behind a CDN's shared
addresses can be allowed precisely, which a Kubernetes NetworkPolicy can't do. For the credential
to be read, the Secret's namespace must be granted to the atespace in Substrate's
`k8s-credential-provider-namespace-policy`, limited to Secrets labelled
`agent-layer.io/credential: "true"`.

## Running generated code

```mermaid
sequenceDiagram
    participant A as agent (sandbox)
    participant S as identity shim
    participant M as MCP Gateway
    participant C as code sandbox
    A->>S: code.run(code, input) to 127.0.0.1/mcp
    S->>M: the same call, with the user's token exchanged for the MCP Gateway
    M->>M: user, agent and role granted code.run? (AccessPolicy)
    M->>C: run, as this user and agent, in this session
    C->>C: own sandbox and allow-list
    C-->>M: output
    M-->>S: output
    S-->>A: output
```

The agent's egress profile never names the code sandbox, and the code never runs in the agent's
sandbox. The data the code works on is what the agent passes in: anything the user may see, since
the agent fetched it with the user's token.

## Releasing a service

```mermaid
sequenceDiagram
    participant D as Agent's team
    participant G as git + Argo CD
    participant C as controller
    participant A as ateapi
    participant E as eval gate
    D->>G: commit the Agent with a new image
    G->>C: Agent changed
    C->>C: identity, grants, gateways ready?
    C->>A: template and warm snapshot for revision 2, actor supportagent--v2
    C->>A: resume, wait for /readyz
    C->>E: gate against supportagent--v2 (named directly)
    alt gate passes
        C->>A: delete supportagent--v1
        Note over C: v2 now takes the traffic (agent-proxy sends to the oldest ready revision)
    else gate fails
        C->>A: delete supportagent--v2
        Note over C: v1 never stopped serving, and GatePassed is false, with the failures
    end
```

No state is kept outside git and Substrate: the Agent's status is read from `ateapi`. To roll back,
revert the commit.

## Starting a session

1. A message arrives at `agent-proxy` with the user's token and a session id. The proxy checks the
   token (issuer, audience `agent-<name>`, expiry).
2. It computes the actor name from the user and session. If the actor doesn't exist, it creates it
   from the agent's warm snapshot tag, so the agent doesn't start cold (the time isn't measured yet).
3. It forwards the message through the router. A suspended actor is woken first.
4. The shim records the user, refuses a token for anyone else, and does the exchanges for the
   agent's calls.
5. The controller suspends the actor after `idle`. Its files are kept for the next message.

## What the agent must provide

| | |
|---|---|
| `GET /healthz` | 200 once the process is up |
| `GET /readyz` | 200 once it can get a token and reach both gateways; Substrate's wake-up probe |
| A2A | `/.well-known/agent-card.json`, `/message:send` (`service`, `session`) |
| `/status`, `/result` | `task`: running, done or failed; the result files |
| `SIGTERM` | Finish or drop in-flight work within 10 s; the sandbox may be suspended |
| `AGENT_SETTINGS` | Read its settings from this variable (JSON) |
| `MODEL_URL`, `MCP_URL` | Call these (the shim), never a gateway directly |

The runtime images provide all of this for framework agents.
