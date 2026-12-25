---
name: driver-agentgateway
description: The agentgateway driver, for the model gateway and the tool gateway. Use when working on agentgateway, on how a gateway's rules are rendered, deployed and confirmed on each copy, or on how a gateway checks an agent's token, its grant and the user's role.
---

# agentgateway

Modules **gateways**, parts `models` and `tools`: [agentgateway.py](../../../src/drivers/gateways/agentgateway.py). [Its settings](../../../docs/REFERENCE.md#gateways-agentgateway), [its features](../../../docs/REFERENCE.md#drivers).

## How it does its part

**Built in part,** in Go: [the driver](../../../src/controller/drivers/gateways/agentgateway/agentgateway.go), against agentgateway **1.8.1**. It has the three steps that [issue 33](https://github.com/sachiachar/loopstrata/issues/33) agreed. [The gateways' loop](../../../docs/CONTROLLER.md#what-the-gateways-loop-does-now) calls them. The two [ran together](../../../tests/agentgateway/README.md#the-joint-run) on kind on 25 Dec 2026, for Models only.

| Step | What the driver does |
|---|---|
| **Render** | Makes the rules of one part as Kubernetes objects, in one JSON list. The same input gives the same bytes. The hash covers them and the version of each Secret, but no secret |
| **Deploy** | Writes them in the Gateway's namespace, and removes its own objects that the list doesn't have. The routes that answer with the hash come last, and only if every other write and removal succeeded. It doesn't wait |
| **Live** | Asks each copy of the gateway, at the pod's own address, which configuration it uses. It says `all` only when each running copy answered with the new hash |

For each Org that uses the provider, it writes:

| Object | Name | What it does |
|---|---|---|
| A route and a policy | `<provider>.<part>.<org>` | Answers at `/.loopstrata/<part>/<the Org's uid>` with the hash, without a token. Live asks there. The path has the uid, so that nobody can try names to find which Orgs the gateway serves |
| A route and a policy, for each Model that an agent is granted | `<provider>.models.<org>.<model>` | Path `/models/<org>/<model>`. Only a token of the Org's issuer and the gateway's audience, and only the agents granted that Model |
| A backend for each Model | `<provider>.models.<model>` | The service's address, and the Model's name there, fixed. A Secret of that name holds the key |
| A backend, a route and a policy, for each Tool | `<provider>.tools.<org>.<tool>` | Path `/tools/<org>/<tool>`. The route checks the issuer and the agent. The backend checks, for each operation, the agent's grant and a role that may use it |

- **Each rule checks the issuer and the agent together:** `jwt.iss == "<issuer>" && jwt.azp in [...]`. That's why it has `org-issuers`.
- Every object has the labels `loopstrata.org/owner` (the uid of the Org, or of the Model), `loopstrata.org/gateway` (the provider) and `loopstrata.org/part`.
- An object of the driver's name without its labels stays as it is. Deploy says `NotOurs`, and doesn't write that Org's routes.
- An object with the driver's labels and the mark of an earlier owner, such as a Model deleted and made again, is removed. The next deploy writes the new one.
- A Tool's backend must be a Service in the Org's own namespace. The gateway resolves the name itself, and sends the backend the user's token.
- The issuer's keys, and a model service that takes a key, need https, or http to a Service in the cluster.
- What it can't enforce is left out, with the reason: see [Not built or checked](#not-built-or-checked). Leaving out takes rights away, and never gives one.
- Every response of an Org's route has the header `x-loopstrata-config`, with the hash.

**Set up agentgateway first.** The driver makes no Gateway and no pod:
1. Install agentgateway 1.8.1, and make a namespace for the Gateway. The default is `loopstrata-gateways`.
2. Make a Gateway of the class `agentgateway`, with one HTTP listener, which takes routes from its own namespace only.
3. Make the policy below, with the Gateway's name. The driver's `Check` refuses the provider without it.
4. Apply [controller-agentgateway.yaml](../../../policies/controller-agentgateway.yaml), with the namespace changed if you use another.
5. Keep the Gateway's certificates and agentgateway's own Secrets in another namespace. The controller can get any Secret in this one by name.
6. Don't let Orgs' teams create Services. An `ExternalName` Service in an Org's namespace could send its Tool's calls to another Org.

**To move to another namespace or Gateway,** keep the first Gateway and the controller's rights there. The loop takes the rights away there first, with the settings of the last deploy ([how](../../../docs/CONTROLLER.md#what-the-gateways-loop-does-now)). Remove them when `GatewaysDeployed` is `True`.

```yaml
# Refuses every call that no route of the driver allows. agentgateway joins it with each route's rules.
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: loopstrata-deny, namespace: loopstrata-gateways }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: gateway }]
  traffic:
    authorization: { action: Allow, policy: { matchExpressions: ["false"] } }
```

## Watch out for

These come from [the runs on 17 and 18 Dec 2026](../../../tests/agentgateway/README.md#results): the first with rules made by hand, the second with the driver's own rules.

- **A rule on the agent's name alone isn't enough.** Several issuers in one gateway only make a token valid: none is tied to a rule. A client that Acme's realm named `agent-globex--a` passed such a rule.
- **Kubernetes' status isn't proof.** One copy, cut off from agentgateway's controller for a minute, allowed a removed right for 857 seconds. All that time the policy said `Accepted`, the Gateway `Programmed` and the pod `Ready`. Only that copy's own answer showed it. So never confirm from status.
- **After an Org's first deploy, a copy can answer 401 for a moment.** In the joint run, a valid token was refused first, and allowed at a later try. We think that the copy hadn't fetched the realm's keys yet. That wasn't checked.
- **Open calls go on.** A model's stream and a tool call that were open when a right was taken away ran to their end. New calls were refused at once.
- **Never use `Deny`.** agentgateway's docs say a `Deny` whose expression fails allows the call. The driver uses `Allow` only. A missing claim makes an expression fail, and the call is refused.
- **Only `Strict` for tokens.** The modes `Optional` and `Permissive` let a call without a token through.
- **A tool call that's refused answers 400,** with the JSON-RPC error -32602, and not 403. A tool that isn't allowed is left out of the list.
- **A route can reach a copy before its policy.** agentgateway doesn't say in which order a copy gets the objects. The policy `loopstrata-deny` then refuses the calls.
- **A limit on a claim that a token lacks counts nothing.** It needs a default, such as `default(jwt.x, "nobody")`. The driver has no limits yet.
- **The model's name is fixed in its backend.** Without it, an agent granted one model of a service could ask that service for another.
- **So is the path.** Without `path` in the backend, agentgateway 1.8.1 sent the call's own path, such as `/models/acme/m1/v1/chat/completions`, to the model service.
- **And so is the format.** An AI backend takes each call as OpenAI's completions unless `policies.ai.routes` names another type for the path's end. Without it, a call to Anthropic's API in Anthropic's format got an answer in OpenAI's, on 18 Dec. A call in OpenAI's format at `/v1/chat/completions` is still translated.
- **agentgateway's controller writes each object's status,** also when a policy's route goes. So a delete with the `resourceVersion` that a list gave can fail. Deploy reads the object again, and removes it only if it's still the driver's.
- **A copy cut off from the controller for a minute** needed about 115 s after its network came back to get the new rules, on 18 Dec. On 17 Dec, one needed 796 s.
- The admin port, 15000, listens on the pod's loopback only. The driver doesn't use it.

## Not built or checked

- **Run against the real product** on 18 and 25 Dec 2026, with a stand-in issuer, and on 25 Dec with Keycloak and the controller's loops: [the results](../../../tests/agentgateway/README.md#results). That day also [on LKE](../../../tests/two-customers/README.md#results), with two nodes and the tokens of users. Not with TLS or more than two copies.
- **Live asks each Org's route, and not each rule.** That a copy has the new hash at those routes doesn't prove it has every other object of the deploy. In five rounds on 18 Dec, each copy refused a removed right before it answered with the new hash. That isn't proof of an order.
- **The decision log isn't built.** The contract needs it. Whether agentgateway's access log can hold its fields isn't checked.
- **The backend gets the caller's token as it came,** for the tool gateway's audience. So a backend could call the gateway as that user and agent. The driver takes only a Service in the Org's own namespace as a backend, until a token for the backend's own audience exists. That needs a decision: [still open](../../../docs/CONTROLLER.md#still-open).
- **An `ExternalName` Service isn't refused.** The driver can't read Services, and the gateway follows the alias. Reading the Service, or naming it in the backend as a reference, needs a decision.
- **A copy that stays behind isn't replaced,** though [issue 55](https://github.com/sachiachar/loopstrata/issues/55) agreed it. It needs rights on the gateway's pods, which need a decision. Until then, use a Hold, as [issue 33](https://github.com/sachiachar/loopstrata/issues/33) says.
- **Without an Org, Live says `unknown`.** No route then answers with the hash, so a copy cut off from agentgateway's controller can keep the last Org's routes. A route of the provider's own needs an owner mark, such as the Platform's uid, which the driver isn't given.
- **A model's key is found by its backend's name.** The controller can't list Secrets. If somebody else deletes the backend first, the key stays.
- Left out, with `NotSupported`: an Org whose AccessPolicy needs a feature such as limits or budgets; Tools with another backend than `mcp`; Tools that act as the agent; a key for a backend; a Model in another format than `openai-chat` or `anthropic-messages`; a path in a model service's address.
- Left out, with `CannotSignIn`: a model service that takes OAuth.
- Left out, with `HostNotAllowed`: a model service whose Secret doesn't name the gateway's host or the service's own; a model service that takes a key over http outside the cluster; a Tool's backend that isn't a Service in the Org's own namespace.
- Tried once outside the cluster: Anthropic's API, over TLS, in its own format ([the results](../../../tests/agentgateway/README.md#results)). Not tried: TLS to a backend inside the cluster, streaming, OpenAPI tools ([issue 84](https://github.com/sachiachar/loopstrata/issues/84)), a gateway with more than two copies, and the time a deploy takes under load or with many Orgs.
- The API server may add defaults to an object. Deploy then writes it again at each deploy. Not seen on 18 Dec: a second deploy changed none of 19 objects.
- The driver doesn't limit which hosts the gateway reaches. A NetworkPolicy on the gateway's pods must. `Check` doesn't look for one.
- **With the gateways' loop.** The joint run showed the one on `anthropic`. The others were read in the code on 19 Dec 2026, and not run:
  - The loop gives only Tools with an `openapi` backend, and this driver leaves those out. So no Tool reaches agentgateway until [issue 84](https://github.com/sachiachar/loopstrata/issues/84).
  - Live never names a Tool in `Left`. A small gateway for each Tool will need it ([issue 197](https://github.com/sachiachar/loopstrata/issues/197)). It may then name a Tool only [once nobody can reach it](../../../docs/CONTROLLER.md#a-tool-that-doesnt-go-live).
  - The loop gives a Model of `anthropic` with no `url` an empty address, and this driver leaves it out with `NotSupported`. The loop has no way yet to pass the address that the model service's driver knows.
  - When no Org is in the configuration, Live says `unknown`. The loop then takes the deploy as live after the driver's wait, and says that it's a guess.
