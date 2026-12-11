# How agent-layer works with Substrate

The layer decides what should run, where requests go and who may act; Substrate runs it. The
platform around them (identity, the gateways, tracing) is unchanged: the layer only connects
agents to it.

## The picture

```mermaid
flowchart TB
    subgraph git["git"]
        yaml["agents/&lt;name&gt;/agent.yaml"]
    end
    user(["Signed-in user<br/>AskSachi or another front end"])
    ci(["GitHub workflow<br/>self-hosted runner · OIDC token"])

    subgraph layer["agent-layer"]
        ctl["agentctl<br/>deploy · run · rollback"]
        proxy["agent-proxy<br/>checks the user's token,<br/>picks or starts the sandbox"]
        reaper["idle-reaper"]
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
        lf["Langfuse"]
    end

    yaml --> ci --> ctl
    ctl -- "create, resume, suspend, delete" --> api
    reaper -- suspend --> api
    proxy -- "start a session actor" --> api
    user --> proxy -- "mTLS, ate-target-actor" --> router --> shim --> agent
    agent -- "127.0.0.1" --> shim
    shim --> egress
    egress --> idp
    egress --> aigw
    egress --> mcpgw
    egress --> lf
    api --- store
```

## Who does what

| Concern | agent-layer | Substrate | Platform |
|---|---|---|---|
| What an agent is | `agent.yaml`: archetype, runtime, settings | — | — |
| Sandboxes | Which to create and when | Isolation (gVisor), limits, scheduling on workers | — |
| State across idle time | When to suspend (`idle:`) | Suspend, resume, snapshots in Object Storage | — |
| Getting a request to an agent | Which actor (`agent-proxy`) | Routing by `ate-target-actor`; waking a suspended actor | — |
| Where an agent may connect | The named egress profile | Enforcing it; injecting the agent's own client credential | — |
| Acting as the user | The identity shim (RFC 8693 exchange) | — | Casdoor issues the tokens |
| Model and tool access | — | — | AI Gateway, Firewall for AI, MCP Gateway, tool rights |
| Whose data it is | — | — | The business API |
| Who may deploy | GitHub OIDC token from the deploy workflow | `ateapi` checks it, per atespace | — |
| Traces | The shim adds `traceparent` | — | Langfuse |

## How each archetype maps to Substrate

| Archetype | Template | Actors | Suspended | Reached |
|---|---|---|---|---|
| `service` | One per agent version: image, limits, `AGENT_SETTINGS` | `<agent>--<version>`; two while a new version is gated | Never | `agent-proxy` sends to the oldest ready version |
| `session` | Same, plus a warm snapshot tag | `<agent>--s-<hash of user and session>`, created from the tag on the first message | After `idle:` | `agent-proxy` by session id; the router wakes it |
| `task` | Same | `<agent>--t-<run id>`, one per run | When done; deleted after retention | `agentctl run` starts it, reads `/status` and `/result` |
| `scheduled` | Same | As `task` | As `task` | A CronJob or `/trigger` runs `agentctl run` |

Actors that `agent-proxy` reaches on the agent's port, not 80, go through the router's `CONNECT`
port (8444). Each actor's egress policy is the agent's egress profile. The agent's Casdoor client
secret is injected by the egress gateway (`replaceHeaders` on the token request's `Authorization`
header), so it never enters the sandbox.

## Deploying a service

```mermaid
sequenceDiagram
    participant F as Facilitator
    participant W as deploy workflow
    participant A as ateapi
    participant P as agent-proxy
    participant G as eval gate
    F->>W: agentctl deploy supportagent
    W->>A: template supportagent--v2, actor supportagent--v2, egress policy
    W->>A: resume, wait for /readyz
    W->>G: gate against supportagent--v2 (named directly)
    alt gate passes
        W->>A: delete supportagent--v1
        Note over P: v2 is now the oldest ready version: it gets the traffic
    else gate fails
        W->>A: delete supportagent--v2
        Note over P: v1 never stopped serving
    end
```

No state is kept outside git and Substrate: `agentctl status` reads `ateapi`.

## Starting a session

1. A message arrives at `agent-proxy` with the user's token and a session id. The proxy checks the
   token (issuer, audience `agent-<name>`, expiry).
2. It computes the actor name from the user and session. If the actor doesn't exist, it creates it
   from the agent's warm snapshot tag, so the agent doesn't start cold (the time isn't measured yet).
3. It forwards the message through the router. A suspended actor is woken first.
4. The shim records the user, refuses a token for anyone else, and does the exchanges for the
   agent's calls.
5. `idle-reaper` suspends the actor after `idle:`. Its files are kept for the next message.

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
