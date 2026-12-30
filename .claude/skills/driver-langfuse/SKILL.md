---
name: driver-langfuse
description: The langfuse driver, for traces. Use when working on an Org's Langfuse, its project and its key, sending or reading traces, the console's trace pages, or what METIS reads.
---

# langfuse

Module **traces**: [langfuse.py](../../../src/drivers/traces/langfuse.py), and the code in [langfuse.go](../../../src/controller/drivers/traces/langfuse/langfuse.go). [Its keys and features](../../../docs/REFERENCE.md#drivers).

## How it does its part

- **Each Org has a Langfuse of its own,** with its own PostgreSQL, ClickHouse, Valkey and bucket. That's how to install it. The Org names it in `traces`, with a key of its own project. Only a licence gives Langfuse an API for projects. So a person makes the project and its key, and the driver checks them. It has no `org-projects`.
- **The driver also accepts one free server for several Orgs,** each with its own project and key. Then whoever runs or breaks into that server reaches every Org's traces. Use it for tests only. Start Langfuse again with the next Org's id in `LANGFUSE_INIT_ORG_ID` and `LANGFUSE_INIT_PROJECT_ID`: each start adds that project, and keeps the others. [Tested](../../../tests/langfuse/README.md#results) with 4.101.0 on 22 Dec 2026.
- **The project's id is the owner mark:** `<org>-<uid>`, with the whole uid of the Org. Langfuse takes an id only from `LANGFUSE_INIT_PROJECT_ID`, when it makes the project.
- **The driver tries to read with the key,** for a day in the year 2000. So a key that can read shows it nobody's traces.
- **It only reads.** It calls `/api/public/projects` and `/api/public/v2/observations`, and changes nothing in Langfuse.
- Agents send OpenTelemetry over HTTP, with its GenAI conventions. Nothing in an agent is Langfuse's own.
- `read_api: langfuse-v4` says how it's read back. An Eval is refused if its framework's `reads` doesn't include it.

## Set it up for an Org

The Org comes first, since the project's id has its uid.

1. Apply the Org, with the address and the `credential` of its Langfuse in `traces`. Its `TracesReady` stays `False` until about a minute after the last step.
2. Read the uid: `kubectl get org acme -o jsonpath='{.metadata.uid}'`.
3. Install Langfuse with `LANGFUSE_INIT_ORG_ID` and `LANGFUSE_INIT_PROJECT_ID`, both `acme-<uid>`. Give the first user with `LANGFUSE_INIT_USER_EMAIL` and `LANGFUSE_INIT_USER_PASSWORD`. **Don't set `LANGFUSE_INIT_PROJECT_SECRET_KEY`:** that key can read.
4. Sign in to Langfuse. Make a key in *Project Settings → API Keys*, with the permissions **Application**.
5. Put it in the Secret that `traces.credential` names, in the controller's namespace, with the keys `public-key` and `secret-key`, and [its host](../../../docs/CONTROLLER.md#where-a-secret-may-be-sent).

## Watch out for

- **A new key can read everything,** unless you choose its permissions. They can't be changed later. 4.85.0 has `Application`, and 4.80.0 doesn't.
- **Take only a 403 that names `traces:read` as proof that a key can't read.** Langfuse gives a 403 for other reasons too. The older addresses, such as `/api/public/traces`, give every key a 404 unless `LANGFUSE_MIGRATION_V4_WRITE_MODE` is `dual`. If a new version of Langfuse words its refusal differently, each Org becomes `KeyCanRead`: test the driver before you upgrade.
- **The rights follow the secret key.** Langfuse accepts it with another key's public key.
- **A key of an organization is refused.** It can make keys that read. Langfuse takes a project's id in the place of the public key, and such a key then looks harmless. So the driver takes only a public key that starts with `pk-lf-`.
- **An `Application` key does more than send traces.** It reads the project's prompts and skills, and sees which SDKs send traces. **It can add a score to any trace of the project.** So an Eval must not trust a score in Langfuse that an agent's key could have written.
- **After a restore from a backup, the Org has a new uid,** and a project's id can't change. The Org then needs a new project. The earlier traces stay in the old one.
- Server **v4** only, for reading. METIS also needs the Python SDK 4.7.0 or newer in the agent.
- Send the header `x-langfuse-ingestion-version: 4`, or traces can take minutes to appear.
- The secret key is never shown: not to the browser, and not in an error.
- **Agents leave out what was said** ([the guide](../../../docs/AGENT-GUIDE.md#traces)), so a trace may have no input or output. METIS can only grade the sandbox made for its Eval, which puts them in.
- What people said in a trace is customer data. The console doesn't even ask for it when the person may not read it.
- The console has a reader already, [src/console/langfuse.py](../../../src/console/langfuse.py). Its first lines list what agents must send. It's the console's, not this driver.

## Not built or checked

- **Making projects with a licence.** The driver could then make each Org's project by API. The project's `metadata` could hold the mark.
- The address and the plain headers that an agent needs, such as `x-langfuse-ingestion-version`. They come with the step that builds agents.
- A collector for a key that can read. Until then, such a key is refused.
- The key with which METIS reads traces for an Eval. It can't be the driver's.
- **An Org gets no key for traces before its sandboxes are ready.** [Its loop](../../../src/controller/loops/org.go) goes step by step. So if Substrate doesn't answer, or doesn't know the controller, `TracesReady` stays `Unknown`, `Waiting`.
- Not tried: Langfuse's Helm chart, two servers that share their stores, and one behind a real proxy. The driver [ran with a real Langfuse](../../../tests/langfuse/README.md#results) 4.101.0 in a cluster, on 22 Dec 2026, and [with the other products](../../../tests/two-customers/README.md#results) on 25 Dec. There, a project in the same Langfuse for each of two Orgs was tried: each trace came in its own only. Two servers, one for each Org, haven't run with the controller. Its unit tests use a stand-in that answers as that version did.
- That no page of Langfuse changes a project's id was read in the code of 4.101.0, not tried.
- [COMPATIBILITY.md](../../../docs/COMPATIBILITY.md#recommended) has the versions that were tested.
