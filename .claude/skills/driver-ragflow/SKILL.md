---
name: driver-ragflow
description: The ragflow driver, for knowledge. Use when working on Knowledge resources, datasets, ingestion, chunking or document search with RAGFlow.
---

# ragflow

Module **knowledge**: [ragflow.py](../../../src/drivers/knowledge/ragflow.py). [A Knowledge's settings](../../../docs/REFERENCE.md#knowledge-ragflow),
[its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- Each [Knowledge](../../../docs/API.md#knowledge) is one dataset. The controller gives the documents, and the driver keeps the dataset in step, removals included.
- It's published as the Tool `knowledge-<name>`, with one operation, `search`, which acts as the **agent**.
- How documents are split is RAGFlow's own, so it's in `resource_config`: the schema of a Knowledge's `config`.

## Watch out for

- A search reaches **its own dataset only**, whatever the call says. The dataset comes from the Tool, never from the model.
- **Don't publish RAGFlow's own MCP server** (`/api/v1/mcp`): the call names the datasets, and with none it searches all that the key reaches. Search with `POST /api/v1/datasets/<id>/search`,
  passing on the question and how many results only.
- RAGFlow 1.0 was rewritten in Go and changed its API. Creating a dataset takes `parse_type: 1` and `parser_id`, and refuses `chunk_method`; `naive` is now `general`, and still
  accepted as another name for it.
- Of our methods, only `general` has a token size in its built-in template (`chunk_token_size`, under its chunker's name in `parser_config`). So `tokens` is refused with the others.
- A name that's taken gets a suffix, `name(1)`, for datasets and files alike. Look first, and keep the ids.
- An answer with HTTP 200 can be an error: check `code` in the body too.
- The embedding model changes only while a dataset has no chunks: another model means a new dataset.
- Everyone granted the Tool sees the same documents. What only some may see belongs in another Knowledge.
- Searches must be traced as `tool` and not `retriever`: METIS doesn't read `retriever`, and would judge answers without their sources.
- What an agent learns about a user isn't a Knowledge. That's a [Memory](../../../docs/API.md#memory).

## Not built or checked

- The driver isn't built. The demo has code for RAGFlow, and still records searches as `retriever`.
- RAGFlow has more parsers than `method` offers, such as `presentation` and `one`. They're left out until someone needs them.
- All this was read in 1.1.0's docs and code on 14 Dec 2026, and not run.
- RAGFlow signs in to an embedding model with a fixed key, and the model gateway takes identity tokens: not solved.
- Not checked: where a dataset can keep [the owner mark](../../../docs/CONTROLLER.md#the-owner-mark), so that a new Org never gets an earlier one's documents.
- The contract was compared with WeKnora: [what it showed](../../../docs/DRIVERS.md#what-a-knowledge-base-leaves-to-its-driver).
