---
name: driver-postgresql
description: The postgresql driver, for state, which keeps runs of Loops and people's decisions. Use when working on use.state, Loop runs, approvals, pauses or how long decisions are kept.
---

# postgresql

Module **state**: [postgresql.py](../../../src/drivers/state/postgresql.py). [Its settings](../../../docs/REFERENCE.md#state-postgresql), [its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- It gives a connection. The controller writes each step of a Loop before taking it, so after a restart it goes on from the last one.
- `agent-proxy` records requests for approval, and who decided what and when.
- The whole connection string is in the Secret's `url` key, so the provider itself has no `url`.

## Watch out for

- Decisions are the audit record: they're added to, never rewritten, and kept for `retain`.
- The connection string has a password. Never put it in a status, a log or an error.
- Only Loops and approvals need it. A platform without them runs without a database: don't let other parts come to depend on it.
- Conversations aren't state. They're in the [history](../driver-s3/SKILL.md).

## Not built or checked

- Nothing is built: no tables, and no version of PostgreSQL chosen. Loops and approvals come in v4 of the [roadmap](../../../ROADMAP.md).
