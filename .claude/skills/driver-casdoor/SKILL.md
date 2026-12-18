---
name: driver-casdoor
description: The casdoor driver, for identity. Use when working on sign-in, agents' identity clients, roles, audiences or token exchange with Casdoor.
---

# casdoor

Module **identity**: [casdoor.py](../../../src/drivers/identity/casdoor.py). [Its keys and features](../../../docs/REFERENCE.md#drivers).

## How it does its part

- An Org becomes a Casdoor organization, and its roles are kept there.
- Each agent gets a client, `agent-<org>--<agent>`. The driver reports its id and audience in the Agent's status: never derive them.
- The driver doesn't exchange tokens. It gives the [identity broker](../../../docs/IDENTITY-BROKER.md) [two token requests as data](../../../docs/DRIVERS.md#token-requests): a standard
  exchange (RFC 8693) for the user, and client credentials for the agent itself.
- Only the broker holds an agent's client credential. It signs in with `client_secret_basic` at the token endpoint.

## Watch out for

- Casdoor's admin credential is the most powerful one the controller holds. It stays in the controller's namespace, and is never logged.
- A token is for one audience: one gateway, or a code sandbox reached directly. A wider token breaks the promise that an agent can't go around a gateway.
- An agent's client must have
  [no right but to ask for tokens](../../../docs/CONTROLLER.md#security).
- **An organization's name doesn't prove whose it is.** It needs [the owner mark](../../../docs/CONTROLLER.md#the-owner-mark). Never use one with another Org's mark or none: its users could sign in to a new customer's agents.
- Never enable a disabled client again for a new Agent of the same name. Make another, with a new id and a new secret.
- Keep the broker free of Casdoor. What differs between identity providers belongs in the token requests: Entra ID already needs another grant.

## Not built or checked

- Designed against **4.34.0**. The exchange ran in the demo.
- Not checked: where an organization and a client can keep the owner mark, and whether an Org admin, the organization's own administrator, can change it or an agent's client there. Whoever changes a client can act as that agent.
- Not checked: what else a client may call with its credential, and signing in an Eval's test user with a password for one agent's audience.
  [The questions to try first](../../../docs/CONTROLLER.md#to-try-first).
- The driver isn't built. [Keycloak's](../driver-keycloak/SKILL.md) is the pattern for what an Org needs, in Go. The demo's `identity.py`, in another repository, shows the calls to Casdoor.
