---
name: driver-metis
description: The metis driver, for evals that play and grade whole conversations. Use when working on Evals with conversations, METIS specifications, personas, judges, graders or the eval verdict.
---

# metis

Module **evals**: [metis.py](../../../src/drivers/evals/metis.py). An Eval names it in `conversations.driver`, so it isn't in the Platform's `use`.
[Running an eval](../../../docs/ARCHITECTURE.md#running-an-eval) shows the whole of it.

## How it does its part

- METIS runs in a sandbox of its own. It calls models at the [identity broker](../../../docs/IDENTITY-BROKER.md#as-whom-a-call-is-made) with the placeholder key `none`, and the broker adds `eval-runner`'s token.
- The layer's own runner signs in each persona as the test user its `metadata.user` names, and speaks A2A.
- `reads` lists the trace stores it can grade from, and `model_api` the format it calls models in. Both are checked before anything runs.

## Watch out for

- **A specification can name Python classes to load.** Refuse any whose runner isn't the layer's, or whose graders aren't in `metis.library.graders`. Otherwise changing a specification runs new code.
- **The controller decides, not METIS.** Its report command succeeds whatever the scores: read `report.json` and apply `minPass` and `mustPass`.
- METIS leaves runs that errored out of its rate. Here an error is `Errored`, never passed.
- Its rate is an average over features, which can hide one serious failure. `mustPass` is for those.
- It reads only Langfuse v4, and not `retriever` observations.
- Start without `blocks`: verdicts vary, and neither time nor cost is measured.

## Not built or checked

- **1.0.0b4 exactly**, from its tag: it isn't on PyPI, and betas aren't compatible with each other.
- Never run against an agent. The demo's specification passed its input check, and its runner was tested against mocks.
