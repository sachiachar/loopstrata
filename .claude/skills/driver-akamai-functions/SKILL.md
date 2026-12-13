---
name: driver-akamai-functions
description: The akamai-functions driver, for running generated code at the edge with Akamai Agent Sandbox (spin-code-sandbox). Use when working on code.run, codeSandbox settings, WebAssembly limits or the direct route on Akamai Functions.
---

# akamai-functions

Module **code**: [akamai_functions.py](../../../src/drivers/code/akamai_functions.py). [Its keys and features](../../../docs/REFERENCE.md#drivers).

## How it does its part

- It runs the open-source [spin-code-sandbox](https://github.com/spinframework/spin-code-sandbox), which Akamai Agent Sandbox is built on. So that product needs no driver of its own.
- A **front component** of the layer's, in Rust, stands before it. It sets the sandbox's id, the allowed hosts and whether values are kept, from the Tool and the token.
- `keep: session` keeps values in a key-value store for that session, not files.

## Watch out for

- **The sandbox's own endpoints don't authenticate callers,** and take the hosts and sandbox id from the call. They stay private, whichever route is used.
- A run has at most 30 s and less than 96 MB. Python has NumPy and not pandas. For longer work or files, use [substrate](../driver-substrate/SKILL.md).
- With `route: direct`, the front component does all of the gateway's part: issuer, audience, role and grant on every call, and it says which policy version is live.
- A right that was taken away isn't gone until the sandbox has the new policy too.

## Not built or checked

- **Tested** in the demo through the gateway: sandbox 0.1.0, Spin 4.0.2.
- `direct` is listed as designed. Its checks in the front component **aren't built**, and what it saves isn't measured.
- What Akamai's product (a tech preview) adds to the open-source sandbox isn't checked.
