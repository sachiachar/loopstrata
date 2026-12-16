---
name: driver-langfuse
description: The langfuse driver, for traces. Use when working on Langfuse projects for each Org, sending or reading traces, the console's trace pages, or what METIS reads.
---

# langfuse

Module **traces**: [langfuse.py](../../../src/drivers/traces/langfuse.py). [Its keys and features](../../../docs/REFERENCE.md#drivers).

## How it does its part

- Each Org has a project of its own (`org-projects`), so several can share one server.
- Agents send OpenTelemetry over HTTP, with its GenAI conventions. Nothing in an agent is Langfuse's own.
- `read_api: langfuse-v4` says how it's read back. An Eval is refused if its framework's `reads` doesn't include it.

## Watch out for

- Server **v4** only, for reading. METIS also needs the Python SDK 4.7.0 or newer in the agent.
- Send the header `x-langfuse-ingestion-version: 4`, or traces can take minutes to appear.
- The secret key is never shown: not to the browser, and not in an error.
- **Agents leave out what was said** ([the guide](../../../docs/AGENT-GUIDE.md#traces)), so a trace may have no input or output. METIS can only grade the sandbox made for its Eval, which puts them in.
- What people said in a trace is customer data. The console doesn't even ask for it when the person may not read it.
- The console has a reader already, [src/console/langfuse.py](../../../src/console/langfuse.py). Its first lines list what agents must send. It's the console's, not this driver.

## Not built or checked

- The driver, which keeps the projects and gives out their keys, isn't built.
- Not checked: where a project can keep [the owner mark](../../../docs/CONTROLLER.md#the-owner-mark), so that a new Org never gets an earlier one's traces.
- [COMPATIBILITY.md](../../../docs/COMPATIBILITY.md#recommended) has the versions that were tested.
