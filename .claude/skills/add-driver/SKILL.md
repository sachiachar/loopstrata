---
name: add-driver
description: How to add a driver to this repository, or a module or optional feature for one. Use when asked to support another product, vendor or provider, such as an identity provider, gateway, model service, knowledge base, memory store, code sandbox, bucket, database, trace store or eval framework.
---

# Add a driver

A driver connects one product to one or more modules of the platform. Adding one changes **no kind and no field**: if it seems to need that, stop at step 2.

Only parts of `keycloak`, `substrate`, `agentgateway`, `langfuse`, `anthropic` and `openai-compatible` are built, so today most drivers are only their **description**: what the checks, the catalogue and the console need to know about it. Never write that it works.
Its operations come later, in Go ([CONTROLLER.md](../../../docs/CONTROLLER.md#where-the-code-goes)).

## 1. Is a new driver needed?

- Read [the catalogue](../../../docs/REFERENCE.md#drivers). A generic driver may already do: `openai-compatible` for models, `otlp` for traces, `s3` for history.
- Is the product built on one that's there? Akamai Agent Sandbox is the same open-source sandbox as `akamai-functions`, so it has no driver of its own.
- A new driver starts as an issue ([CONTRIBUTING.md](../../../CONTRIBUTING.md)). Ask the user whether there is one. Don't open it yourself unless they ask.

## 2. Compare the product with the contract

Find its part in [what a driver must do](../../../docs/DRIVERS.md#what-a-driver-must-do). Then read the product's **current** documentation or code, not what you remember of it. For each thing
the contract asks, note yes, no or unknown, with a link and the version you read.

| You find | Then |
|---|---|
| It can't do something **required** | Stop, and tell the user. Can a piece of the layer's own stand in front, as the memory service does? Never weaken the contract |
| It can't do something **optional** | Leave that feature out. Resources that need it are refused, with the reason |
| It can do more than the contract | A setting, if an operator needs it. Not an API field |
| The contract only fits the first product | That's a change to the contract: propose it in an issue, and keep it out of this change |

Always ask: **who decides whose data a call reaches?** It must be the layer, from a verified token. Never the product on trust, and never the call itself.

## 3. Describe it

One file, `src/drivers/<module>/<provider>.py`, named after the driver with `_` for `-`. It's found by itself.

```python
from model import obj, string

from ..base import API_KEY, describe

DRIVER = describe(
    "Example Store", "What it is, in one plain sentence.",
    keys=API_KEY,                     # sets of keys its Secret may hold; none if it needs no Secret
    features=["org-projects"],        # only what it can enforce
    read_api=None,                    # what this module, traces, needs besides
    config=obj("Its settings.", {
        "region": string("Where it runs.", default="eu"),
    }))
```

- Read `describe()` and the shared key sets in [base.py](../../../src/drivers/base.py), and a neighbour in the same folder.
- **Some modules need more.** `issuer_per_org` for identity, if each Org's tokens have [an issuer of their own](../../../docs/DRIVERS.md#an-issuer-for-each-org), `most` for memory, `languages` and `longest` for code, `auth` for model services, and `hosts` if the address is fixed in the code, `signs` for a model gateway, `read_api` for traces, `reads` and `model_api` for
  evals, `resource_config` for knowledge. Copy what the neighbour gives.
- `url=False` if it has no address of its own to give.
- Never put a secret in `config`. A key that only sometimes applies goes in `keys_note`.
- Give every setting a description, a limit and, where there's a sensible one, a default. Add a rule (`rules=[(cel, message)]`) for settings that depend on each other.
- A comment says what's only designed, and points to COMPATIBILITY.md.
- **Two modules, one product:** a file in each, with only what concerns that module. Their title, `url` and keys must agree, and no setting may be in both.

## 4. Test it

In [test_model.py](../../../tests/schema/test_model.py):
- a Platform that uses it passes;
- each rule of its settings **refuses** what it should;
- for each feature it lacks, a resource that needs it is refused. `test_what_a_driver_cannot_do_is_refused` shows how.

Also test that each write gives [one line in the log](../../../docs/CONTROLLER.md#the-log-of-changes), that a second call gives none, and that no line has a secret. Do the same for [the debug line of each call](../../../docs/CONTROLLER.md#to-find-a-fault-in-a-driver).

**Write the code so that a newcomer can follow it:**

- Start the package with a comment that says what the product does for us, and which file has what.
- Give each function a comment. Say what it does, and why if that isn't plain.
- Give a long task numbered steps, and a function for each large one.
- Make all calls to the product in one function. It calls `drivers.Called`, so each call is in the debug log.

## 5. Write its skill

`.claude/skills/driver-<name>/SKILL.md`, one for each driver even if it serves two modules. Use [driver-okf](../driver-okf/SKILL.md) as the pattern, with the same three headings. It holds
what the code can't say: how it does its part, what goes wrong, and what isn't known. Link to the catalogue for settings, keys and features, and don't copy them.
[test_skills.py](../../../tests/drivers/test_skills.py) fails without it.

## 6. Document it

- [COMPATIBILITY.md](../../../docs/COMPATIBILITY.md): its version, why, and an honest status. "Checked" means read; "tested" means run.
- [DRIVERS.md](../../../docs/DRIVERS.md#checked-against-a-second-product): what comparing it showed, if it's the part's second product.
- [API.md](../../../docs/API.md) only if people now have a choice they must understand.
- REFERENCE.md is generated: don't edit it.

## 7. Check, and say what's left

Run the commands in [AGENTS.md](../../../AGENTS.md#commands), the console's tests too: its setup page builds its form from your description. Then tell the user what
is checked, what isn't, and what must be tried on the real product before the driver is built. When it is built, its conformance tests decide which features stay.

## A new module or feature

Rare, and both change the contract, so they need an issue that stays open for a week ([GOVERNANCE.md](../../../GOVERNANCE.md)).

**Feature:** add it to `FEATURES` in `base.py`, refuse what needs it in the check of its kind in [references.py](../../../src/schema/references.py) and [references.go](../../../src/controller/checks/references.go), add a row to the table in DRIVERS.md, and test the refusal.

**Module:** add it to `MODULES` in `base.py`, and its part to `PARTS` in [model.py](../../../src/schema/model.py) (and to `ORG_PARTS` if an Org may have its own). Give it a folder with its first driver, a
row in "What a driver must do", and the references it needs checked. Compare it with a second product before you settle it.
