---
name: driver-s3
description: The s3 driver, for history and the audit record, which keeps conversations, runs and what agents did in any S3-compatible bucket. Use when working on use.history, use.audit, crash recovery, turn records, retention or erasing a user's conversations.
---

# s3

Module **history**: [s3.py](../../../src/drivers/history/s3.py). [Its settings](../../../docs/REFERENCE.md#history-s3), [its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- `agent-proxy` writes each message before it reaches the sandbox, and each reply before the user gets it. [What happens after a crash](../../../docs/ARCHITECTURE.md#when-a-sandbox-crashes) follows from that.
- [The objects' names](../../../docs/DATA-MODEL.md#names-derived-from-the-resources) make a user's conversations with an agent one folder, so erasing them is deleting it.

- The [audit record](../../../docs/ARCHITECTURE.md#the-audit-record) uses the same driver, in a bucket of its own. Only the audit service has that key.

## Watch out for

- **A record is written once,** with `If-None-Match: *`. Two `agent-proxy` replicas can handle the same turn, and the second write must be refused, not win.
- Turn numbers are padded, so that a listing is in order.
- It holds what people wrote: only the controller and `agent-proxy` have its key, and agents never do.
- If the bucket keeps old versions, deleting isn't erasing. The bucket's own rules must remove them.
- Keep it to what S3-compatible stores share. What only one has is a feature to check, not to assume.
- `BUCKET` and `BUCKET_KEYS` in `base.py` are shared with [okf](../driver-okf/SKILL.md): a change reaches both.

## Not built or checked

- The driver isn't built.
- Not checked: whether a bucket can lock objects against deletion. Without that, an audit record can't prove that nothing was removed.
- **Not checked on Akamai Object Storage: conditional writes.** Its docs don't mention them, and recording a turn once depends on them. Check this first.
