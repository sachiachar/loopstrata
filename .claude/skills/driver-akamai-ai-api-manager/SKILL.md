---
name: driver-akamai-ai-api-manager
description: The akamai-ai-api-manager driver, for the model and tool gateways. Use when working on Akamai AI and API Manager, gateway deploys, Firewall for AI, limits, budgets or approvals at the gateway.
---

# akamai-ai-api-manager

Module **gateways**, for both `models` and `tools`: [akamai_ai_api_manager.py](../../../src/drivers/gateways/akamai_ai_api_manager.py).
[Its settings](../../../docs/REFERENCE.md#gateways-akamai-ai-api-manager), [its keys and features](../../../docs/REFERENCE.md#drivers).

## How it does its part

- One project for each gateway. The driver renders the whole configuration from Models, Tools, AccessPolicies and Agents, and deploys it with the deploy key.
- Changes within `batch` become one deploy, since each is a full rollout.
- The live gateway reports its configuration's hash in a response header. `GatewaysDeployed` waits for it: a deploy that was accepted isn't yet one that's live.
- Backends inside the cluster are reached through a tunnel, with the `tunnel-token` in its Secret.
- It signs in to model services with an API key or OAuth, so no agent holds a model key.

## Watch out for

- The compatibility date must be **2026-11-06 or later**, for stateless MCP: two requests for each tool call instead of five.
- It doesn't have `org-issuers`: an Org with its own identity provider needs a gateway of its own.
- Firewall for AI is this product's, so its settings are here and not in the API. A code sandbox reached directly skips it.

## Not built or checked

- `approvals` is listed as designed, but **it isn't checked that the product can verify a signed approval**. If it can't, remove the feature: the checks then refuse such policies.
- Not checked: passing the calling agent's identity to backends, which a Memory needs.
- Not built: the hash header, and rendering from resources. The demo's `generate.py` renders from a policy file.
- The time a deploy takes isn't measured.
