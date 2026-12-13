---
name: driver-anthropic
description: The anthropic driver, a model service. Use when working on Claude models behind the model gateway, or on how the gateway signs in to Anthropic.
---

# anthropic

Module **model_services**: [anthropic.py](../../../src/drivers/model_services/anthropic.py). [Its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- It says where Anthropic's API is and how it's signed in to: a fixed key. The **model gateway** makes the calls.
- Models name it as their `provider`. It isn't in the Platform's `use`.

## Watch out for

- The key is only at the gateway. An agent never holds it, whatever its framework expects: the shim replaces a placeholder with the agent's identity token.
- Put no model names here. A model is a [Model](../../../docs/API.md#model) resource, and the service retires them without this repository knowing.
- Claude through another cloud signs in differently. That's another driver, and the gateway's `signs` must include its way.

## Not built or checked

- The driver isn't built.
- Anthropic's own format through the gateway, which Claude Code needs, isn't checked.
