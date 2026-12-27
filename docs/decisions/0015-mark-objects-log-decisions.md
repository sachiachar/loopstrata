# 0015. Drivers mark what they make, and gateways log what they decide

| Status | Date |
|---|---|
| Accepted | 16 Dec 2026 |

## The problem

Several Orgs can share one product, such as an identity provider or a gateway. Two things can then go wrong:

- **A name is used again.** The Org "acme" leaves, and a new Org takes the same name. It could get the users and the documents of the old one.
- **A call is refused, and nobody can see who was refused, or why.** The agent sends its traces itself. So a bad agent can leave something out.

## The decision

- **A driver puts its owner's uid on each object that it makes.** Kubernetes never uses a uid again. The owner is an Org, or an Agent of it.
- **It leaves all other objects alone.** It never uses, changes or deletes an object with another mark or none.
- **If a product can't keep a mark, a part of the uid goes into the object's name.** If that isn't possible either, the product can't be used for that part.
- **Each part that decides about a call writes a decision log.** These are the gateways, a code sandbox that's reached directly, `agent-proxy` and the identity broker. The log has each refusal, and each allowed call of a Tool's operation that isn't `read`.
- **The log never holds** arguments, prompts, answers, tokens or a user's name.

## What we refused

| Instead | Why not |
|---|---|
| Trust the name, without a mark | Names are used again |
| Make the log optional | Nobody could tell a quiet day from a missing log |
| Use the agent's traces as the log | They're the agent's own words |
| Log every allowed call too | There are many, and most change nothing. The [audit record](0010-audit-record-outside-the-agent.md) has them, if the Org asks for one |

## What follows

**Good**
- A new Org with an old name gets nothing of the earlier one. The condition says `NotOurs`.
- A security owner can see an attack, a missing grant or a wrong policy.

**Bad**
- **To use a place that exists already,** a person must write the Org's uid there first.
- **After a restore from a backup, each resource has a new uid.** A person must confirm each Org's place again.
- **An admin of the product can perhaps change a mark there.** The driver's skill must say who can.
- **A gateway that can't write such a log needs a part of our own in front of it.**
- The log holds a user's id and the time, which are personal data.

**On 27 Dec 2026,** the drivers for Keycloak, agentgateway, Substrate and Langfuse used a mark or a name with the uid. RAGFlow's driver wasn't begun, and nobody had checked where RAGFlow can keep a mark. `agent-proxy` and the identity broker wrote the decision log. agentgateway's driver didn't, and nobody had checked if agentgateway can: [#276](https://github.com/sachiachar/loopstrata/issues/276).

The rules were merged on 16 Dec 2026, before their issue. The issue was open for objections until 24 Dec, and none came.

## Links

- **Issue:** [#32](https://github.com/sachiachar/loopstrata/issues/32). Its third rule is in [0009](0009-secrets-name-their-hosts.md)
- **Pull request:** [#23](https://github.com/sachiachar/loopstrata/pull/23)
- **Details:** [The owner mark](../CONTROLLER.md#the-owner-mark), [The decision log](../DRIVERS.md#the-decision-log), [What a driver must do](../DRIVERS.md#what-a-driver-must-do)
