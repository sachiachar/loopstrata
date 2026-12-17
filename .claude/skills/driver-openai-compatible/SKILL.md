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

**What's built,** in Go: [modelservices.go](../../../src/controller/drivers/modelservices/modelservices.go) says whether the `url` answers, without a credential. `anthropic` shares it. [What that means](../../../docs/CONTROLLER.md#model).

## Watch out for

- The token is the **gateway's**, so the service sees the platform and not the user. Don't pass the user's token on: it was issued for the gateway.
- `tokenUrl` must be https, since the credential is sent to it. Keep that rule and its test.
- `none` is for a server that only the gateway can reach.
- The gateway must be able to sign in this way: its driver's `signs` is checked against `auth`.
- A wrong path in the `url` isn't noticed: 404 is also what a healthy service can say at its base address.
- The controller must trust the service's certificate too, and not only the gateway. An in-house authority must be in the controller's image. Go also reads `SSL_CERT_FILE` and `SSL_CERT_DIR`. Not tried.
- The check uses no proxy, also if the environment names one. The controller must reach the service directly.
- The check speaks HTTP/1.1 only. A service with nothing but HTTP/2 would look as if it doesn't answer.
- Don't replace the check's own connection with Go's `http.Transport`. That logs what a service sends before it's asked, and leaves a TLS handshake open when the check ends.
- A service that needs settings of its own gets its own driver. This one stays generic.

## Not built or checked

- Signing in and calling a model aren't built: they come with the model gateway's driver. OAuth at the gateway hasn't been run.
- On 18 Dec 2026, the driver sent one GET without a key to `https://api.openai.com/v1`, and took the answer: its status was below 500. The day before, an earlier version of the driver got a 404. [How to try it again](../driver-anthropic/SKILL.md#not-built-or-checked). vLLM and a service in a cluster weren't tried.
