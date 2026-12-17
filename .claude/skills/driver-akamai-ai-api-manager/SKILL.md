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
- It doesn't have `org-issuers`: an Org with its own identity provider, or [an issuer of its own](../../../docs/DRIVERS.md#an-issuer-for-each-org), needs a gateway of its own.
- Firewall for AI is this product's, so its settings are here and not in the API. A code sandbox reached directly skips it.

- **Masking** is two policies of the product underneath, Zuplo. At the model gateway: `ai-gateway-dlp-inbound`, whose `inbound` is our `prompt` and `outbound` our `answer`; it masks streamed answers,
  and blocks what it can't read. At the tool gateway: `data-loss-prevention-outbound`, which **skips `text/event-stream`** unless `contentTypes` has it. MCP servers may answer that way, so the driver must add it.
- Our `monitor` is their `log`. `types` are their ids and groups. The model gateway's policy fails on a name it doesn't know, when a request comes: check the names before a deploy.
- **Its budgets let calls through when the counter is down,** by default (read in Zuplo's docs). Switch that off: a budget that stops nothing isn't one.
- It has prices of its own. Give it each Model's `price`, or the cost isn't the one that people see in git.
- Run masking before Firewall for AI, so that what's masked isn't sent to it.
- Masking an `answer` masks the arguments of tool calls too. An agent that looks things up by email stops working if emails are masked.
- `firewall` and `masking.prompt` and `.answer` do nothing on a provider that's used for `tools` only, nor `toolResult` on one for `models` only. Nothing reports it yet.

## Not built or checked

- **Firewall for AI needs a configuration's id and an API key of its own,** and the driver asks for neither. Its rules, and whether each blocks or only alerts, are set in Akamai Control Center, so it isn't
  clear that `firewall.prompt` and `firewall.answer` can each be set from here.
- Not checked: that Akamai's edition has the masking policies. They were read in Zuplo's docs on 14 Dec 2026, and not run.

- `cost-budgets` and `usage` are listed as designed. Not checked: that Akamai's edition has Zuplo's budgets in money, and that it can count the calls of some users against another budget.
- `approvals` is listed as designed, but **it isn't checked that the product can verify a signed approval**. If it can't, remove the feature: the checks then refuse such policies.
- Not checked: how to know that every node has a new configuration. One answer with the new hash doesn't show it.
- Not checked: whether it can write [the decision log](../../../docs/DRIVERS.md#the-decision-log), with the reason and the policy's hash.
- Not checked: limiting the tunnel to the Services that published Tools name. Without that, a Tool could reach another Org's.
- Not checked: passing the calling agent's identity to backends, which a Memory needs.
- Not built: the hash header, and rendering from resources. The demo's `generate.py` renders from a policy file.
- The time a deploy takes isn't measured.
