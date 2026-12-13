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
- Everyone granted the Tool sees the same documents. What only some may see belongs in another Knowledge.
- Searches must be traced as `tool` and not `retriever`: METIS doesn't read `retriever`, and would judge answers without their sources.
- What an agent learns about a user isn't a Knowledge. That's a [Memory](../../../docs/API.md#memory).

## Not built or checked

- The driver isn't built. The demo has code for RAGFlow, and still records searches as `retriever`.
- The contract hasn't been compared with a second knowledge base.
