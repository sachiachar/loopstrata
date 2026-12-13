---
name: driver-otlp
description: The otlp driver, for sending traces to any OpenTelemetry store, such as Datadog, LangSmith or Phoenix. Use when working on trace stores other than Langfuse, or on OTLP headers.
---

# otlp

Module **traces**: [otlp.py](../../../src/drivers/traces/otlp.py). [Its settings](../../../docs/REFERENCE.md#traces-otlp), [its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

- It needs an address and headers. `config.headers` has the ordinary ones, and each key of the Secret is a header too.
- Most stores differ only in their headers, so one driver serves them all.

## Watch out for

- It **only sends**. `read_api` is `None`, so the console can't show these traces and METIS can't grade from them. Evals with `cases` still work.
- It has no `org-projects`: Orgs that share such a store would see each other's traces. Give each a provider of its own, in its `use.traces`.
- A header that holds a key belongs in the Secret, never in `config.headers`.
- A store that should also keep projects or be read back needs a driver of its own. Don't add one store's behaviour here.

## Not built or checked

- The driver isn't built, and no store has been tried with it. Datadog, LangSmith and Phoenix were only [read about](../../../docs/DRIVERS.md#checked-against-a-second-product).
