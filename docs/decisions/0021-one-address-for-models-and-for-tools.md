# 0021. An agent has one address for models and one for tools, and the broker finds the gateway's

| Status | Date |
|---|---|
| Accepted | 26 Dec 2026 |

## The problem

[The agent contract](../AGENT-GUIDE.md#the-contract) gives an agent one `MODEL_URL` and one `MCP_URL`. A gateway can have an address for each Model and each Tool. agentgateway's driver had both. The agent doesn't know these addresses, so its calls found no route.

For models, somebody must turn one address into the other. For tools, that isn't enough. An agent that lists its tools at one address needs those of all its Tools in one answer.

## The decision

- **The agent contract stays:** one `MODEL_URL`, one `MCP_URL`.
- **For models, the [identity broker](../IDENTITY-BROKER.md) finds the address.** It reads the field `model` in the call. The Org and the agent come from the proof and the sealed id, never from the call.
- **For tools, the gateway serves all Tools of an Org at one MCP address.** It asks only the servers of the Tools that the agent was granted.
- **The gateway's driver says the addresses.** The controller writes them in `routes-<org>`, and the broker reads them there. So the broker knows no gateway product.
- **An agent sees a tool as `<tool>_<operation>`,** with one underscore. A Tool's name can't have an underscore, so the name is clear.
- **The broker tells the gateway if a request calls a tool,** in the header `Loopstrata-Tool-Call`. Such a request gets a long time limit, and any other a short one. The broker never passes on an agent's own header.
- **The broker decides no right.** The gateway refuses a Model or an operation that the agent wasn't granted.

## What we refused

| Instead | Why not |
|---|---|
| Give the agent an address for each Model and Tool | It changes the contract. A new Tool would also need new sandboxes |
| One address for each Org at the gateway, for models too | The gateway must then choose by the call's text. The driver's rules hold for a route, and one route for each Model is easier to check |
| The broker joins the MCP answers of all Tools | It would then speak MCP and keep sessions. The broker is as sensitive as a key store, so it must stay small |
| Two underscores in a tool's name, as the documents said before | agentgateway 1.8.1 joins the names with one, and this can't be changed |

## What follows

**Good**
- An agent needs no change when its Org gets another Model, Tool or gateway.
- A Tool's server that fails or hangs is left out of the list, and the other Tools go on.
- On 27 Dec 2026, this [ran on a real cluster](../../tests/two-customers/README.md#results) for two Orgs, with agentgateway 1.8.1, the controller and the broker. A test agent used both addresses.

**Bad**
- **Each gateway's driver must be able to serve an Org's Tools at one address.** On 31 Dec 2026, only agentgateway's had been tried.
- **The broker reads the body of each call.** For the token alone, it wouldn't need to.
- **An Org's Tools share one object at the gateway.** So a change of one Tool must keep an order, or it breaks the others. agentgateway's driver takes at most 128 Tools for an Org, and 256 rules together.
- **A server that hangs still delays the agents that were granted its Tool.** On 26 Dec 2026, to open a session and list the tools took 21 s.
- **The Tools of an Org should share a form of MCP.** agentgateway 1.8.1 doesn't translate between the form of 2026-07-28 and the earlier ones. An agent can't use a server that speaks only another form.
- **Not tried on 31 Dec 2026:** load, more than two copies of the gateway, an MCP server that somebody else wrote, and a tool call as long as the limit of 5 minutes.

## Links

- **Issue:** [#177](https://github.com/sachiachar/loopstrata/issues/177)
- **Pull request:** [#255](https://github.com/sachiachar/loopstrata/pull/255), and [#275](https://github.com/sachiachar/loopstrata/pull/275) for the run on a cluster
- **Details:** [what the controller gives the broker](../IDENTITY-BROKER.md#what-the-controller-gives-it), [one address for an Org's Tools](../../.claude/skills/driver-agentgateway/SKILL.md#one-address-for-an-orgs-tools), [the driver contract](../DRIVERS.md), [the tests of the address](../../tests/agentgateway/README.md#one-address-for-an-orgs-tools)
