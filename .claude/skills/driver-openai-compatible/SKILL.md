---
name: driver-openai-compatible
description: The openai-compatible driver, for any model service that speaks OpenAI's API, such as vLLM or an in-house one. Use when working on its sign-in (API key, OAuth or none), tokenUrl, scope or audience.
---

# openai-compatible

Module **model_services**: [openai_compatible.py](../../../src/drivers/model_services/openai_compatible.py).
[Its settings and rules](../../../docs/REFERENCE.md#model_services-openai-compatible), [its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- `config.auth` chooses how the gateway signs in, and so which keys the Secret holds (`keys_by_auth`).
- With `oauth`, the gateway gets a token at `tokenUrl` and renews it. [API.md](../../../docs/API.md#signing-in-to-a-model-provider) explains it to users.

## Watch out for

- The token is the **gateway's**, so the service sees the platform and not the user. Don't pass the user's token on: it was issued for the gateway.
- `tokenUrl` must be https, since the credential is sent to it. Keep that rule and its test.
- `none` is for a server that only the gateway can reach.
- The gateway must be able to sign in this way: its driver's `signs` is checked against `auth`.
- A service that needs settings of its own gets its own driver. This one stays generic.

## Not built or checked

- The driver isn't built, and OAuth at the gateway hasn't been run.
