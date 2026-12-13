---
name: driver-casdoor
description: The casdoor driver, for identity. Use when working on sign-in, agents' identity clients, roles, audiences or token exchange with Casdoor.
---

# casdoor

Module **identity**: [casdoor.py](../../../src/drivers/identity/casdoor.py). [Its keys and features](../../../docs/REFERENCE.md#drivers).

## How it does its part

- An Org becomes a Casdoor organization, and its roles are kept there.
- Each agent gets a client, `agent-<org>--<agent>`. The driver reports its id and audience in the Agent's status: never derive them.
- The driver doesn't exchange tokens. It gives the identity shim [two token requests as data](../../../docs/DRIVERS.md#token-requests): a standard
  exchange (RFC 8693) for the user, and client credentials for the agent itself.
- The agent's client credential is added outside the sandbox, as `client_secret_basic` at the token endpoint.

## Watch out for

- Casdoor's admin credential is the most powerful one the controller holds. It stays in the controller's namespace, and is never logged.
- A token is for one audience: one gateway, or a code sandbox reached directly. A wider token breaks the promise that an agent can't go around a gateway.
- Keep the shim free of Casdoor. What differs between identity providers belongs in the token requests: Entra ID already needs another grant.

## Not built or checked

- Designed against **4.34.0**. The exchange ran in the demo; basic authentication with an injected credential hasn't.
- The driver isn't built. The demo's `identity.py`, in another repository, is the code to start from.
