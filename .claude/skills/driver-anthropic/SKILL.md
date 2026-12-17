---
name: driver-anthropic
description: The anthropic driver, a model service. Use when working on Claude models behind the model gateway, or on how the gateway signs in to Anthropic.
---

# anthropic

Module **model_services**: [anthropic.py](../../../src/drivers/model_services/anthropic.py). [Its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- It says where Anthropic's API is and how it's signed in to: a fixed key. The **model gateway** makes the calls.
- Models name it as their `provider`. It isn't in the Platform's `use`.

**What's built,** in Go: [modelservices.go](../../../src/controller/drivers/modelservices/modelservices.go) says whether the address answers, without the key. `openai-compatible` shares it. [What that means](../../../docs/CONTROLLER.md#model).

## Watch out for

- The key is only at the gateway. An agent never holds it, whatever its framework expects: the identity broker replaces a placeholder with an identity token. Not checked: the [contract](../../../docs/AGENT-GUIDE.md#what-every-agent-does) needs the header `Authorization`, and Anthropic's libraries may send `x-api-key` instead.
- The address, `api.anthropic.com`, is fixed in the Go code. The Secret must name that host, and the model gateway's. The description has the host too, in `hosts`, for the command that the console shows. A test compares the two. The driver ignores a `url` on the provider.
- Put no model names here. A model is a [Model](../../../docs/API.md#model) resource, and the service retires them without this repository knowing.
- Claude through another cloud signs in differently. That's another driver, and the gateway's `signs` must include its way.

## Not built or checked

- Signing in and calling a model aren't built: they come with the model gateway's driver.
- On 18 Dec 2026, the driver sent one GET without a key to the real address, and took the answer: its status was below 500. The day before, an earlier version of the driver got a 404. To try it again: `TRY_MODEL_SERVICES=1 go test -count=1 -run TestRealServices -v ./drivers/modelservices`, in `src/controller/` and with `KUBEBUILDER_ASSETS` set.
- Anthropic's own format through the gateway, which Claude Code needs, isn't checked.
