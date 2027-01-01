---
name: driver-okf
description: The okf driver, for memory, which keeps what agents remember about users as Open Knowledge Format files in a bucket. Use when working on Memory resources, recall, remember and forget, or how memories are stored.
---

# okf

Module **memory**: [okf.py](../../../src/drivers/memory/okf.py). [Its settings](../../../docs/REFERENCE.md#memory-okf), [its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- Each memory is a markdown file, `_memory/<org>/<memory>/u-<hash of user>/<id>.md`, in Open Knowledge Format **0.3**. [API.md](../../../docs/API.md#where-its-kept) shows one.
- The **memory service**, a piece of the layer's own, stands in front. It decides from the token whose memories a call reaches, and writes `generated` and `sources` itself.
- `recall` reads all of a user's memories and matches words and tags. There's no index, so `most` limits how many a user may have.

## Watch out for

- **A file is never changed.** A correction is a new memory, then `forget`. That's why it needs no conditional writes: don't add an update.
- `index.md` has the format's version and no list, which every write would have to change.
- The hash of the user is keyed: a plain hash of an email address is easily guessed.
- It may share a bucket with the history. `_memory` can't clash, since no Org's name starts with `_`.
- The format is young. Check its current version before building on it, and write the version in every bundle.
- Search by meaning is another store's driver, with the same three operations.

## Not built or checked

- Neither the driver nor the memory service is built.
- **Not checked on Akamai Object Storage:** that a listing shows the newest write. `recall` depends on it.
- Not checked: the MCP Gateway passing on which agent calls, which `generated` needs.
[x](../nowhere/SKILL.md)
