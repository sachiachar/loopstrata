<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# `agent-proxy`, version 1

`agent-proxy` is the only way in to an agent. It checks who asks, chooses a sandbox, and passes on the message without the user's token.

**Status: design, and most of its path of a request.** Only [its view of the cluster](#its-view-of-the-cluster), [the checks of tokens and roles](#tokens), [the reading of a message](#the-message), [the way to a sandbox](#choosing-a-sandbox), [the request's id](#the-requests-id), [the port for users](#what-it-offers-to-clients) and [`/state`](#the-address-for-the-controller) are built, in [src/proxy/](../src/proxy/README.md) and [src/requestid/](../src/requestid/). The program sends a user's message to an agent and gives back the reply. [The identity broker](IDENTITY-BROKER.md) that opens the id is built too. **On 27 Dec 2026 both [ran on a cluster](../tests/two-customers/README.md#results) with the controller:** a test agent of two Orgs called a model and a tool as the signed-in user. The model service and the tools' servers were stand-ins there, and no real agent ran yet. The controller writes the two records that the view reads, [`signin-<org>`](#what-the-controller-gives-it) and [`policy-<org>`](#who-may-use-an-agent). Of the other parts, only small tests of Go's own libraries were run. Substrate was read in its docs and code, 1.0.1 on 16 Dec 2026 and 1.1.0 on 27 Dec, and A2A 1.0 in its specification. A few things were tried on a cluster on 17 Dec 2026: the text says so there. On 25 Dec 2026 a test client took the proxy's part there. Numbers marked **(guess)** aren't measured.
Choices that a person must still confirm are in [To decide](#to-decide). The text describes the recommended one.

| To learn | Read |
|---|---|
| What happens to a request | [The path of a request](#the-path-of-a-request), [Tokens](#tokens), [Choosing a sandbox](#choosing-a-sandbox), [The request's id](#the-requests-id) |
| What clients see | [What it offers to clients](#what-it-offers-to-clients) |
| How it stops an agent | [Its view of the cluster](#its-view-of-the-cluster), [Holds](#holds) |
| What the controller gets | [The address for the controller](#the-address-for-the-controller) |
| How to run it | [Rights](#rights), [Limits](#limits), [Replacing it](#replacing-it), [Settings](#settings) |
| How to build it | [Where the code goes](#where-the-code-goes), [Testing it](#testing-it), [To try first](#to-try-first) |

## What it is, and what it isn't

| It does | It doesn't |
|---|---|
| Check each user's token, and the role that may use the agent | Sign people in. The front end does, at the identity provider |
| Refuse what's [held](API.md#hold) | Check a call to a model or a tool. The [gateways](ARCHITECTURE.md#protecting-whats-exposed) do |
| Send each message to one sandbox, once | Start, stop or replace a sandbox. The controller does |
| Seal the user's token for the [identity broker](IDENTITY-BROKER.md) | Exchange tokens, or hold an agent's credential |
| Send the [audit service](ARCHITECTURE.md#the-audit-record) its records | Keep a message, a conversation or a list of requests |
| Limit floods that reach it | Replace [the edge](ARCHITECTURE.md#the-edge) |

**Version 1 is for `service` agents only.** An Agent with another archetype gets `NotReady`. Sessions, runs, webhooks and people's decisions need rights at `ateapi` and a store. They come [later](../ROADMAP.md).

## The path of a request

```mermaid
sequenceDiagram
    participant C as client
    participant P as agent-proxy
    participant L as audit service
    participant R as Substrate's router
    participant A as agent (sandbox)
    C->>P: POST /acme/my-agent/message:send, with the user's token
    P->>P: 1. is my view fresh? 2. token, and Org 3. limits 4. role 5. Hold
    P->>P: 6. read the whole message, write it again, make a trace's id
    P->>L: 7. the request (only if the Org has an audit)
    P->>R: 8. choose a sandbox, and open a tunnel
    P->>R: GET /healthz
    R->>A: GET /healthz
    P->>P: 9. seal the id for this sandbox. The last look: view, Hold, policy
    P->>R: 10. the message, once
    R->>A: POST /message:send
    A-->>P: the reply
    P->>L: 11. the result (only if the Org has an audit)
    P-->>C: 12. the reply
```

1. **Fresh.** If [its view](#its-view-of-the-cluster) is more than 30 seconds old, it refuses.
2. **Token.** It takes the Org and the agent from the address, and checks [the token](#tokens) for them. It never takes the Org from the message.
3. **Limits.** It counts the request against [the limits](#limits), also if it's refused later. So a user without a role can't flood it.
4. **Role.** It finds [who may use the agent](#who-may-use-an-agent).
5. **Hold.** It refuses if a Hold stops the agent or its Org, or if one of them is being deleted. It also refuses an Org with an `audit` that isn't `AuditReady`. Without an `audit`, it doesn't look at that condition. This comes after the role, since the answer has the Hold's reason.
6. **Message.** It reads all of it, up to the size limit, before it sends anything. It [checks it, and writes it again](#the-message). It gives the request a new trace's id, and takes none from the client.
7. **Record.** Without an answer from the audit service within [its time](#streaming-and-time), it refuses.
8. **Sandbox.** It [chooses one](#choosing-a-sandbox), opens a tunnel to it, and asks it `/healthz` there.
9. **Seal.** It makes [the id](#the-requests-id), and then takes [the last look](#the-last-look).
10. **Send.** It writes the request to the sandbox [once](#never-twice).
11. **Record.** [The result](#the-audit-record) is recorded before the user gets the reply. If that fails, the user gets `NotRecorded` instead.
12. **Answer.** It [checks the reply, and writes it again](#the-reply). The user gets that, with [its own headers](#headers).

An error at each step has [a name](#what-it-answers-when-it-refuses).

**Built,** in [src/proxy/serve/](../src/proxy/serve/), except steps 7 and 11. An Org with an `audit` gets `NotReady` for each message.

### The last look

Steps 6 to 8 can take a minute. Meanwhile the view can get old, or a Hold can appear. And the router wakes a suspended sandbox for any request. So the proxy opens the tunnel first. Then it looks at its view again, **immediately before it writes the first byte of a request to a sandbox.** That holds for `/healthz` too:

| It looks for | If not |
|---|---|
| A view that's at most 30 seconds old | `NotReady` |
| No Hold that stops this request, no deletion of the Agent or its Org, and an Org that's `AuditReady` if it has an `audit` | `Held`, `NotReady` |
| The same Agent's uid, and a policy that still allows this user. A health check has no user | `NotGranted`, `RoleMissing` |
| The same `signin-<org>` as at step 2 | `NotReady` |
| The sandbox still in [the list to choose from](#choosing-a-sandbox) | Choose again |

**Built,** in [src/proxy/sandboxes/](../src/proxy/sandboxes/). Only one function in the code can write to a sandbox, and the look is in it.

**No lock is held while it writes.** Otherwise one sandbox that reads nothing would stop every request of the replica, and a Hold too. Instead, each request and each health check is on a list of what's under way, from the choice of its sandbox until its end:
- The view doesn't change during a look. So either the look sees a Hold, or the Hold comes after it and finds the request on the list.
- [`/state`](#the-address-for-the-controller) names a Hold only when nothing that the Hold stops is on that list. It says `refusesAll` only when nothing on the list can still be sent.
- To write the headers may take 1 second, and the message 30 seconds **(guesses)**. After that it's `Interrupted`.

## Tokens

**Built,** in [src/proxy/tokens/](../src/proxy/tokens/) and [src/proxy/view/](../src/proxy/view/): the checks, the keys, and who may use an agent. [Evals' way in](#an-evals-way-in) isn't built.

### What the controller gives it

`agent-proxy` must know no identity product. So the identity driver says how to check a token, as it does for [token requests](DRIVERS.md#token-requests). The controller writes this to a ConfigMap `signin-<org>` in its own namespace, under the key `record`.

```json
{
  "format": 1,
  "orgUid": "3f9c21ab-...",
  "issuer": "https://login.example.net/realms/acme",
  "keys": "https://login.example.net/realms/acme/protocol/openid-connect/certs",
  "algorithms": ["RS256"],
  "org": { "from": "claims.iss", "is": "https://login.example.net/realms/acme" },
  "user": "claims.sub",
  "roles": "claims.realm_access.roles",
  "person": "!claims.preferred_username.startsWith('service-account-')"
}
```

The expressions are CEL, as drivers' rules are. The ones here are Keycloak's, and the addresses are made up. **The controller writes this record** at the step [`IdentityReady`](CONTROLLER.md#org) of an Org. The proxy's checks use it.
A [fixed record](../tests/fixtures/signin-record.json) shows if the format changes. The tests of both sides use it.

On 25 Dec 2026, [a test](../tests/keycloak/README.md#results) checked tokens of a real Keycloak with this record: the signature, the issuer, the Org, the user, the roles and the person. The audience wasn't checked there. The proxy's own checks were [then tried](../tests/keycloak/README.md#results) with an audience that the test set up.

**A missing record refuses the Org. So does one with another Org's uid, or with a `format` that the proxy doesn't know.** This holds for `policy-<org>` too.

### What it checks

The checks run in this order. Each failure is `NotSignedIn`, and the answer doesn't say which. No good `signin-<org>` is such a failure too.

| Check | Rule |
|---|---|
| **Where it is** | One `Authorization: Bearer` header. Two are refused, and so is a token in the address |
| **Size** | At most 8 KiB, since it must fit in [the id](#the-requests-id). A longer one is refused before it's read |
| **Algorithm** | One in `algorithms`, and the one that the key is for. Never `none`, and never one with a shared secret |
| **Signature** | By a key of this Org's issuer. A key's address in the token itself is ignored |
| **Issuer** | Equal to `issuer` |
| **Audience** | Contains the Agent's `status.audience`. So a token for another agent or for a gateway is refused |
| **Time** | `exp` and `iat` are required, and are at most [an hour](#settings) apart. Each, and `nbf`, may be wrong by 60 seconds |
| **Org** | `org.from` gives `org.is`. Orgs can share an issuer, so the issuer isn't enough |
| **Person** | `person` is true, and `user` isn't empty. This refuses a token that an agent's client got for itself |
| **Roles** | `roles` gives a list of names. It may be empty |

- **An expression that fails refuses the token.** A claim that's missing never counts as a yes.
- **An Org or an agent that doesn't exist gives `NotSignedIn` too.** Every answer that depends on the address comes after these checks. So no answer shows which Orgs and agents exist. Its time can: only a real Org's token costs a signature check.
- **A role or a user that's removed at the identity provider counts until the token ends.** That's an hour at most. A Hold is the fast way.

### Keys, and their rotation

- **It reads each issuer's keys at the start and every 10 minutes.** A key that the issuer removed is then refused.
- **A new replica isn't ready until it has asked each issuer once.** Before that, it would refuse good tokens. An issuer that doesn't answer counts as asked, after 10 seconds at most. So it stops no other Org. An Org that comes later never makes a replica unready.
- **A token with a key that it doesn't know is refused.** The proxy then reads the keys again in the background, at most once in 10 seconds for each issuer. So just after a rotation, a user may have to try again. With a real Keycloak, the new key counted after 10 seconds.
- **If the issuer doesn't answer, it keeps the keys for an hour at most.** After that, or if it never had any, nobody of that Org can sign in, and [a metric](#logs-and-metrics) shows why. Other Orgs aren't affected.
- **It follows no redirect,** and trusts public certificate authorities and those in [its settings](#settings). It takes only public keys for signatures, with a name. An RSA key needs at least 2048 bits. The address comes from the Platform, which [the security owner approves](ARCHITECTURE.md#what-a-platform-admin-cant-do-alone).

### Who may use an agent

It looks in [`policy-<org>`](CONTROLLER.md#what-it-stores), the policy in force. It never reads the AccessPolicy. The key is `record` here too. `spec` is the AccessPolicy's, in full:

```json
{
  "format": 1,
  "orgUid": "3f9c21ab-...",
  "hash": "9b1d07...",
  "agents": { "my-agent": "77aa01c2-..." },
  "tools": {
    "orders": {
      "uid": "c1d2e3f4-...",
      "backend": "openapi",
      "host": "orders.acme.svc",
      "server": "http://orders.acme.svc/v1",
      "actsAs": "user",
      "operations": {
        "get_order": { "effect": "read", "backendName": "get_order", "method": "GET", "path": "/orders/{id}" },
        "issue_refund": { "effect": "irreversible", "backendName": "refunds.issue", "method": "POST", "path": "/refunds" }
      }
    }
  },
  "spec": {}
}
```

`actsAs` and `operations` are [whose identity the Tool's backend sees, and what each operation does](CONTROLLER.md#tool): its effect, its name at the backend, and the method and path of its call. `backend` is its kind, and `server` is where the calls go. Each is as it was when the policy was accepted. Only a Tool with an `openapi` backend has `method` and `path`. They're missing if its document wasn't read by then, and so is its `server`. The `server` of an `mcp` backend is its whole address. A record from before 26 Dec 2026 can lack `backend`. This record has [a fixed one](../tests/fixtures/policy-record.json) too.

| The policy in force has | Who may use it |
|---|---|
| No good record | Nobody: `NotReady` |
| No entry for this agent, or one that was accepted for [another uid](CONTROLLER.md#accesspolicy) | Nobody: `NotGranted` |
| An entry with `roles` | A user with one of them. Others get `RoleMissing` |
| An entry without `roles` | A user with any role in the Org's `spec.roles` |

### An Eval's way in

**Evals come in at [the controller's port](#the-address-for-the-controller) only,** as `POST /<org>/<agent>/message:send`. The controller doesn't go through the edge. It proves who it is as for `/state`, with its own token in `Authorization`. That alone lets it name a revision. Two more headers come with each question:

| Header **(new)** | Holds |
|---|---|
| `Loopstrata-User` | The test user's token |
| `Loopstrata-Template` | The template to test: `current.template` or `candidate.template` in the Agent's status. Another is refused. The message goes to a sandbox in [that revision's list](#choosing-a-sandbox) |

- **On the users' port, a request with one of these headers is refused** with `BadMessage`. So nobody outside can name a revision.
- **The test user's token gets every check above,** the role included. An Eval tests what a user can do.
- **Through a Hold on the Agent, it reaches the candidate only** ([why](API.md#hold)). With `current.template` the answer is `Held`: the Eval would wake what was stopped. A Hold on the Org stops both.
- **If one of the headers is missing or wrong, the question is refused.** It's never ignored: the Eval would then test the wrong revision.
- **[Limits for each user](#limits) don't hold here.** The controller limits Evals itself.

## Choosing a sandbox

**Where the names come from.** The Org's `status.scopes.sandboxes` gives the atespace. `status.revisions.current.sandboxes` gives the names of the sandboxes that the controller has started and that answered `/readyz`. The proxy needs no list from `ateapi`.

**It never makes the names from `replicas`.** Substrate creates a sandbox suspended, and the router starts it for the first request. A health check would then start a sandbox before the controller does: without a place in [the queue](CONTROLLER.md#who-goes-first), and perhaps before its egress policy is set.

**How it reaches one.** Agents listen on a port of their own. So it opens a tunnel at the router's port 8444 with `CONNECT`, and names the revision's port, `status.revisions.current.port`, there. **Without a port or a name in the status, it answers `NotReady`.** It never takes `spec.port` instead: while a release runs, that can be the next revision's. The header `ate-target-actor: <atespace>/<sandbox>` goes on the `CONNECT`: Substrate ignores one inside the tunnel.
**It proves who it is with a pod certificate of its own namespace.** The router's `--ingress-allowed-spiffe-ids` must name its account, such as `spiffe://cluster.local/ns/<namespace>/sa/agent-proxy`. [On a cluster](../tests/cluster/README.md#agent-proxys-questions), the router then let it in, and refused another account of that namespace.
Substrate checks nothing more: each account on that list can reach every sandbox of every Org. So only the proxy keeps the Orgs apart here, and the list must stay short.
**Each request has a tunnel of its own,** and so has each regular health check. It's HTTP/1.1. It carries `/healthz`, then one message, and is closed. So nothing that's left of one user's reply can reach another user. And a replica at rest keeps no tunnel open: the router allows 1,024 for each of its replicas ([Substrate's issue 4316](https://github.com/agent-substrate/substrate/issues/4316), read, not run).
The proxy writes nothing into a tunnel before it has read the router's whole answer to `CONNECT`. If that isn't a 2xx, it closes the connection.

**Which one:**
1. Leave out those that [don't answer `/healthz`](#health-checks-of-agents), and those at [their limit](#limits). If some answer, but all of those are at their limit, answer `LimitReached`.
2. Take the one with the fewest requests under way from this replica. If several are equal, take any.
3. Open a tunnel to it within 5 seconds, and ask `/healthz` in it. It has 5 seconds to answer **(guesses)**. If one of them fails, go to the next sandbox.
4. If the agent closes the tunnel after `/healthz`, or sends more than the answer, open a new tunnel for the message.
5. If none is left, answer `NotReady`.

**No request waits in a queue.** If all sandboxes are at their limit, the client gets `LimitReached` at once, and can ask again.

**Why it asks first.** The router accepts a tunnel before it looks for the sandbox. So a tunnel that opens proves nothing. A message that fails inside it may or may not have reached the agent. `/healthz` can be asked again without harm, and a message can't.

### Never twice

**Once the first byte of a message is written to a tunnel, no other sandbox gets it.** If the answer doesn't come, the user gets `Interrupted`, and decides. The agent may have acted.

**A sandbox that dies in the middle can give no error.** On a cluster we killed the worker of a sandbox that had a message. The message wasn't sent again. But the connection stayed open without a word, until the client gave up after 5 minutes. Meanwhile, a new `/healthz` to the same sandbox failed after some seconds at most.
So the proxy doesn't only wait for the reply: [some signs](#when-a-request-ends-early) end the request.

**It doesn't use Go's `http.Client` for sandboxes.** That client opens connections, repeats requests and follows redirects by itself. After a 302 it sends `Loopstrata-Request` to the host that the agent chose: we ran this with Go 1.27.5. The proxy writes the request to the tunnel itself, and reads the answer with `ReadResponse`. **Only a 200 with JSON is a good answer.**

Other programs on the way can send a request again by themselves:

| Where | How it's prevented |
|---|---|
| Substrate's router | It sets no retries, but Envoy obeys `x-envoy-retry-on` from a caller that looks internal. A client can look so with `X-Forwarded-For`. [Neither is passed on](#headers) |
| The edge | [It must not repeat a `POST`](ARCHITECTURE.md#the-edge) |
| The client | Nothing here prevents it. A message that's sent again runs again |

**It refuses an answer that two programs could read in two ways,** with `AgentFailed`. That's one with `Transfer-Encoding` beside `Content-Length`, a `Trailer`, a `Content-Encoding`, or a status below 200.

### When a request ends early

A request whose message was sent ends before its reply in these cases:

| What happens | The user gets |
|---|---|
| [Three health checks](#health-checks-of-agents) of its sandbox fail, one after another | `Interrupted` |
| The sandbox's name leaves `current.sandboxes`, and its last health check failed. The revision is still the same one | `Interrupted` |
| The name leaves that list and comes back, under the same revision: it's another sandbox now | `Interrupted` |
| [A Hold](#holds), or the Agent or its Org is deleted | `Interrupted`, with the Hold's reason |
| The longest request is over | `TooSlow` |

**That a name leaves the list isn't enough.** The status doesn't say why it left. After a release, or with fewer `replicas`, the old sandbox still answers what it has. An old view ends nothing either.

So if a sandbox dies, its user waits for about 30 to 55 seconds, and not for 5 minutes. That's worked out from the times below. [On a cluster](../tests/cluster/README.md#agent-proxys-own-code) it was 39 to 46 seconds, in four tries.

### Health checks of agents

It asks `/healthz` of each sandbox in its list every 15 seconds, with 5 seconds to answer. [ARCHITECTURE.md](ARCHITECTURE.md#an-agent-that-hangs-or-exits) says why.

- **After three failures, a sandbox gets no message.** One good answer brings it back. When its name leaves the list, its failures are forgotten: the next sandbox with that name is another one.
- **A request that takes too long doesn't count as a failure.** Otherwise one user with slow questions could take the sandbox away from all others.
- **If one replica of the proxy can't reach a sandbox, the fault can be the replica's.** So the controller replaces a sandbox only when every fresh replica says that it doesn't answer.
- **The router wakes a suspended sandbox for any request, `/healthz` too.** We [saw it on a cluster](../tests/cluster/README.md#results). So these checks go only to sandboxes in `current.sandboxes`. They stop while the agent is held or the view is old. The check [just before a message](#choosing-a-sandbox) goes where the message goes: for an Eval also to the candidate, and through a Hold on the Agent.
- **The controller takes a name off that list before it suspends, deletes or makes the sandbox again.** So after a Hold too, only the controller starts it.
- **A replica can see that change late,** usually by less than a second. Its check can then start a sandbox out of turn. That sandbox reaches nothing until it has its egress policy, so this costs a place and gives no right.

## The request's id

The header `Loopstrata-Request` tells the broker for whom a call is. The value is text in five parts, with dots between them:

```
1.<broker's key>.<proxy's key>.<sealed>.<signature>
```

| Part | Is |
|---|---|
| `1` | The format |
| The two keys | Their names: the first 8 characters of the SHA-256 of the public key, in hexadecimal |
| Sealed | JSON, encrypted with [HPKE](https://www.rfc-editor.org/rfc/rfc9180): X25519, HKDF-SHA256, AES-256-GCM. Its `info` is `loopstrata request, 1: ` and the first three parts, with their dots. So nobody can give a sealed part other keys' names |
| Signature | Ed25519, over all the text before its dot |

Both binary parts are base64url without padding. Go has all of this in its standard library, from 1.26.

| In the JSON | Holds |
|---|---|
| `sandbox` | `<atespace>/<name>`. The broker compares it with Substrate's proof |
| `token` | The user's token, as it came |
| `trace` | The trace's id |
| `org`, `agent` | Their uids. The broker compares them with those of the sandbox's agent. One that's deleted and made again under the same name has another uid |
| `policy` | The hash of the AccessPolicy by which the role was checked. It's for the audit record, and the broker refuses nothing because of it |
| `issued` | When the id was made, in Unix seconds |
| `jti` | A random name of the id: 16 bytes in hexadecimal. It's for the audit record |
| `expires` | When this request must end: its start and [the longest request](CONTROLLER.md#settings), in Unix seconds |
| `eval` | `candidate` or `current`, only for [an Eval](#an-evals-way-in) of that revision. The audit record then leaves out what was said. With `candidate`, the broker lets the calls [through a Hold on the Agent](IDENTITY-BROKER.md#a-call-step-by-step) |

**Why it's signed.** A public key isn't a secret, so anyone who has the broker's could seal an id. An agent could then choose its own trace's id or `eval`, with a token that a user gave it. The audit record would be wrong. With the signature, only the proxy can make an id.

**When the broker refuses an id.** The agent gets the same error each time. The reason is for [the decision log](DRIVERS.md#the-decision-log) only. It refuses an id that:
- isn't in this form, is over 12 KiB, or has a field that the broker doesn't know;
- names a key that the broker doesn't have, or has a wrong signature;
- was made for another sandbox, Org or Agent;
- has expired;
- was made more than 60 seconds in the broker's future;
- is valid for more than the longest request.

An agent can use an id for many calls until it expires. So the broker doesn't refuse a `jti` that it has seen.

**The keys are in PEM files,** as OpenSSL 3 writes them. A file with the wrong kind of key is refused. So is a public key of small order: with one, anyone could open or sign an id.

```sh
openssl genpkey -algorithm x25519 -out broker.key       # the broker's
openssl pkey -in broker.key -pubout -out broker.pub     # for the proxy: --broker-key
openssl genpkey -algorithm ed25519 -out signing.key     # the proxy's: --signing-key
openssl pkey -in signing.key -pubout -out signing.pub   # for the broker
```

**Built,** in [src/requestid/](../src/requestid/): to seal and to open. The proxy uses the first, and [the broker](IDENTITY-BROKER.md) the second. They [ran together on a cluster](../tests/two-customers/README.md#results).

**How large it is.** A token of 8 KiB gives about 11.5 KiB: 11,722 bytes at most in our test. Some web servers accept 16 KiB for all headers together, so the token's limit must not grow.
On 25 Dec 2026 we sent a header of 11.5 KiB to eleven web servers with their default settings. [Four refused it](../tests/cluster/README.md#long-headers): Gunicorn, Tomcat, Jetty and nginx. They took 7 KiB. An agent on one of these must raise its limit. The tokens of Keycloak in our tests were about 1.3 KB, which gives a header far below that.

**A new key for the broker:**
1. Give the broker the new private key, beside the old one.
2. Give the proxy the new public key. It has only one, and uses it at once.
3. When all replicas use it, wait for the longest request. Then remove the old private key.

**A new key for the proxy:**
1. Give the broker the new public key, beside the old one.
2. Give the proxy the new private key.
3. When all replicas sign with it, wait for the longest request. Then remove the old public key from the broker.

If the old key was stolen, remove its public key at once. The calls of requests under way then fail.

## What it offers to clients

Each agent has its [endpoint](DATA-MODEL.md#names-derived-from-the-resources), `https://<host>/<org>/<agent>`. Below it are A2A 1.0's addresses, in the HTTP and JSON form:

| Address | Answer |
|---|---|
| `POST /message:send` | The agent's reply |
| `GET /.well-known/agent-card.json` | [The card](#the-agent-card) |
| `POST /message:stream`, `GET /extendedAgentCard` | `UnsupportedOperationError` |
| `/tasks/<id>` and what's below | `TaskNotFoundError`: a `service` keeps no tasks |
| `GET /tasks` | `UnsupportedOperationError` |
| Anything else, `/trigger` too | 404 |

- **These answers come after [the token's checks](#what-it-checks),** the 404 too. They also come after steps 3 to 5, so a Hold refuses the card as well.
- **Each address has one spelling.** An encoded letter, two slashes or upper case in the Org's or the agent's name reaches nothing. The answer is `NotSignedIn`, as for an agent that doesn't exist.
- **It speaks HTTP/1.1 only.** The edge can offer HTTP/2 to clients.
- **It writes the address for the sandbox itself,** and passes on nothing of the client's: no path, no query.
- **`A2A-Version` must be `1.0`.** A2A says that a missing one means 0.3. So both a missing and another version give `VersionNotSupportedError`. A client may also name it in the address, as `?A2A-Version=1.0`: A2A allows that. The card needs no version, since a client reads it to learn that.

### The message

Two programs can read one JSON text in two ways. With a key that's there twice, one takes the first value and another the last. Go's older JSON package also takes `Metadata` for `metadata`. So the proxy **never sends the client's own bytes:** it writes the message again from what it checked. It sends that, and records that.

It does so value by value, and keeps only the new text. As Go objects, 1 MiB of small values took 46 MiB in our test. **This is built,** in [src/proxy/message/](../src/proxy/message/). To rewrite a message took 1 to 5 MiB in all, and 10 MiB for a file in the URL form of base64.

**The proxy checks the form of a message, not what it says.** To look for harmful text or personal data is a job for the model gateway.

| In the message | Then |
|---|---|
| `Content-Type` isn't `application/json` or `application/a2a+json`, or the text isn't valid JSON in UTF-8 | Refused |
| No `message`. No `messageId`, `role` or `parts` in it, or an empty one | Refused |
| A field with a value of another type than A2A's. A `null` counts as no field, except as `data` | Refused |
| A `role` other than `ROLE_USER` | Refused: an agent could take the text for its own words |
| A part without exactly one of `text`, `raw`, `url` and `data` | Refused |
| A part's `raw`, a file's content, that isn't valid base64 | Refused. Valid base64 is passed on in the standard form, with padding |
| A part's `url`, a file's address | Passed on. **The proxy never opens it.** An agent can open it only if an [egress profile](API.md#egressprofile) allows the host |
| A key twice in one object, at any depth | Refused |
| One of A2A's names in another spelling, such as `Metadata` or `return_immediately` | Refused |
| A wish for push notifications, or to return at once | Refused: nothing here could bring the result later |
| A key that starts with `loopstrata.org/`, in any case, in a `metadata`: the request's, the message's or a part's | Refused: these names are ours |
| A part's `text` with [hidden characters](#hidden-text) | Refused |
| `contextId`, the conversation's id | The agent gets [another one](#the-conversations-id), of this user only. Over 256 bytes, it's refused |
| `taskId` and `referenceTaskIds` | Left out: a `service` agent keeps no tasks, and nothing here knows whose a task is |
| A key that A2A 1.0 doesn't have, and `tenant` | Left out. A2A says to ignore unknown keys. The Org comes from the address |
| What's inside `metadata` and a part's `data` | Passed on with the same values. Numbers keep their text |

- **Over a [limit](#limits) of size, values, levels or the `contextId`'s length,** the answer is `TooLarge`. What's left out counts too. For each other refusal here it's `BadMessage`.
- **Another spelling** is one in another case, or with `_` or `-`. Letters that Unicode takes for a Latin one, such as `ſ` for `s`, count as that letter.
- **A larger file doesn't fit.** Base64 makes a file a third longer, so about 750 KB is the most. A way for larger files isn't designed.

Go's `encoding/json/jsontext` refuses a key that's there twice, and keeps a number's text. We ran this with Go 1.27.5.

### The reply

An Org's team writes the agent, so a reply is as untrusted as a message. **The proxy never passes on the agent's own bytes.** It checks the reply value by value, and writes it again. The user gets that text. The audit record will hold the same text, once it's built. [Decision 0017](decisions/0017-rewrite-what-passes-the-proxy.md) says why.

**This is built,** in [src/proxy/message/](../src/proxy/message/). The rows of [the message's table](#the-message) hold here too, except these:

| In the reply | Then |
|---|---|
| Not exactly one of `message` and `task` | Refused |
| A `message` with another `role` than `ROLE_AGENT`. In a task's `history`, `ROLE_USER` is good too | Refused |
| A `task` without an `id` or a `status`. A `state` that A2A doesn't have. An artifact without an `artifactId` or `parts` | Refused |
| A part's `url`, a file's address, also in an artifact or in the `history` | Refused: the user's app could open it, and the host would learn who asks. A `service` agent gives a file as `raw` |
| `pushNotificationConfig` or `taskPushNotificationConfig` | Refused |
| A key that starts with `loopstrata.org/`, in any `metadata`: also a task's and an artifact's | Refused |
| A key that A2A 1.0 doesn't have | Left out |

- **For each refusal the answer is `AgentFailed`,** also over a [limit](#limits). The log has the reason in a few fixed words, such as `reserved key`, and nothing of the reply.
- **It checks the form, and not what the agent says.** Harmful or wrong text in good form passes. A firewall for AI judges that, at the model gateway or at the edge.
- **Each `contextId` becomes [the user's own](#the-conversations-id),** whatever the agent wrote there. A `message` or a `task` without one gets it.
- **A task's `id` passes as the agent wrote it.**
- **It doesn't check that a task has ended.** [The guide](AGENT-GUIDE.md#service-and-session-answering-messages) asks for that.
- **A `session` agent needs one of our keys,** `loopstrata.org/last-turn`. The proxy doesn't serve such agents yet. When it does, it must read this key and take it out, so that the user never gets it.
- **It rewrites 8 replies at once at most,** and no more than it has processors. The others wait. A reply of 4 MiB took 3 to 40 ms on a laptop, and up to 19 MiB of memory in all.
- **On a cluster, on 30 Dec 2026,** the reply of an agent with a real model passed: one short `message`. A user's message with [hidden text](#hidden-text) got `BadMessage`. A bad reply, a `task` and a large reply were tried only in the tests on a computer.

### The conversation's id

A2A's `contextId` names a conversation. The client chooses it, so Ben can send Ada's. An agent that keeps something for each `contextId` would then show Ada's conversation to Ben. So for a `service` agent, the proxy gives each user ids of their own:

```mermaid
flowchart LR
    ada["Ada: order-42"] --> proxy["agent-proxy"]
    ben["Ben: order-42"] --> proxy
    proxy --> a["agent: e97872d1-…"]
    proxy --> b["agent: 5b0c4e19-…"]
```

- **The agent gets an HMAC-SHA256** of the Org's uid, the Agent's uid, the user's id and the client's `contextId`. The user's id comes from the checked token. The result has the form of a UUID.
- **It's always the same one** for the same user, Agent and `contextId`, at each replica. The proxy keeps no list.
- **In the reply, the user gets their own `contextId` back.** They never see the agent's.
- **If the client sends none, the proxy makes a new one.** The user gets it with the reply, and sends it with the next message. If the agent made one, the user would send that back, and the agent would get another.
- **So the agent must take the `contextId` that it gets.** A2A lets an agent refuse a client's. Such an agent can't work here.
- **What's in `metadata` isn't checked.** A conversation's id there passes as it is.

**The key is a file with 32 random bytes in hexadecimal,** the same for all replicas:

```sh
openssl rand -hex 32 > context.key      # the proxy's: --context-key
```

The proxy reads it only when it starts. **Don't replace it without need:** with another key, each agent loses its users' conversations. It's not derived from the signing key, since that one [can be replaced](#the-requests-id). Who has the key can't get in: they could only work out which `contextId` an agent has for a user.

**Built,** in [contexts.go](../src/proxy/message/contexts.go). For a `session` agent, how its `contextId` is set isn't designed.

**On a cluster, on 30 Dec 2026,** two users asked an agent with a real model, each with the `contextId` `order-42`. Each got `order-42` back. By its size, each message had an id in the form of a UUID when it went to the agent. That the two ids differ was seen only in the tests on a computer. So was a message without a `contextId`. No agent that keeps something for a conversation has run.

### Hidden text

Unicode's block Tags, U+E0000 to U+E007F, has a copy of each ASCII character. People see nothing of them, and a model can read them as letters. So a text could give a model an order that nobody sees.

- **The proxy refuses them in the `text` of a part,** in a message and in a reply.
- **An Agent's `card` can't have them.** The API server refuses such an Agent. If one is there from before, the proxy gives no card, and answers `NotReady`.
- **Other places aren't checked:** `data`, `metadata`, a file, its name, and an artifact's name and description.
- **Nothing else is refused.** U+200C and U+200D are hidden too, but Persian, scripts of India and many emoji need them.
- **Three flags are lost:** the emoji of England, Scotland and Wales use these characters. A text with one of them is refused.

### The agent card

It's made from the Agent's `card`, and the same for every reader:

| In the card | From |
|---|---|
| `name` | The Agent's name |
| `description`, `skills` | `card`. A2A wants an `id`, a description and tags for each skill. Where `card` has none, use the skill's name, and no tags |
| `version` | The number of the current revision |
| `supportedInterfaces` | The endpoint, `HTTP+JSON`, version 1.0 |
| `capabilities` | `streaming: false`, `pushNotifications: false` |
| `securitySchemes` | A bearer token. The issuer is named |
| `defaultInputModes`, `defaultOutputModes` | `text/plain` |

**To read it, a client needs the same token and role as for a message.** Most A2A cards are public. Here the card would show a customer's name and what its agents do. A front end doesn't need it to sign in: it's [set up with the issuer and the audience](API.md#what-isnt-a-resource).

### What it answers when it refuses

Errors have [A2A's form](https://a2a-protocol.org/latest/specification/#116-error-handling). For our own, `domain` is `loopstrata.org`, and `reason` is the name in capitals, such as `ROLE_MISSING`. A Hold's reason is in `metadata`, as `holdReason`. An agent's own error, if it's one word, is there as `agentError`.

| Name | Status | When | In [the decision log](DRIVERS.md#the-decision-log) |
|---|---|---|---|
| `NotSignedIn` | 401, with `WWW-Authenticate: Bearer` | [A token check](#what-it-checks) failed | Yes |
| `NotGranted`, `RoleMissing` | 403 | [The policy](#who-may-use-an-agent) | Yes |
| `Held` | 403 | A Hold. The answer has the Hold's `reason`, and not who created it | Yes |
| `LimitReached` | 429, with `Retry-After` | [A limit](#limits) | Yes |
| `BadMessage`, `TooLarge` | 400, 413 | The message isn't as [it must be](#what-it-offers-to-clients), comes too slowly, or is over a limit | No |
| `NotReady` | 503 | No revision serves, no sandbox answers, or the view is old. The audit service isn't ready, or doesn't take the request. The time ended before the message was sent | No |
| `Interrupted` | 502 | The connection to the sandbox broke, or a Hold or a deletion ended the request. With a Hold, the answer has its `reason` | No |
| `TooSlow` | 504 | The longest request is over | No |
| `AgentFailed` | 502 | The agent, or the router, gave another answer than 200, or a reply that isn't as [it must be](#the-reply) | No |
| `NotRecorded` | 502 | The audit service didn't take the result. **Not built** | No |

- **Those with "No" aren't decisions about a right,** so [metrics](#logs-and-metrics) count them.
- **The text of an error from the sandbox is never passed on.** It can come from the router and name a sandbox, or quote personal data. If an agent's error is [one word](AGENT-GUIDE.md#personal-data), that word is passed on.
- **The last four mean that the message was sent, so the agent may have acted.** Their text says so. Every other name means that it wasn't sent, and never comes after step 10.

### Streaming, and time

**Version 1 doesn't stream to the user.** [The contract](AGENT-GUIDE.md#the-contract) asks an agent only for `/message:send`. An Agent has no field to say that it can do more. Streams between the agent and a model aren't affected.

| Limit | Default |
|---|---|
| To receive the headers, and then the whole message | 10 s, 30 s **(guess)** |
| The audit service's answer, for each record | 5 s **(guess)**. After that it counts as not taken |
| The whole request, from its headers to its last byte | [The longest request](CONTROLLER.md#settings): 5 min, which is also the most |
| Substrate's `--route-timeout` | Must be longer. It's 5 min too unless set, and [on a cluster](../tests/cluster/README.md#results) the router cut a request at 300 s. So set it to the longest request and 30 s |
| Silence that the edge and load balancers must allow | The longest request. A reply can come after minutes without a byte |

**With Substrate 1.1.0, the longest request can't be more than 5 minutes.** The router also ends a `CONNECT` tunnel after 5 minutes without a byte. That's Envoy's default, no flag of the router changes it, and `--route-timeout` is only for what's inside the tunnel. Without streaming, silence is normal.
The agent would have acted, and the user would get `Interrupted`. So the proxy doesn't start with a longer setting. On a cluster with 1.0.1, a silent request ended after 301 seconds, also with `--route-timeout` at 10 minutes.

When the time is over, or the client goes away, it closes the request to the sandbox. The agent may still finish its work. The audit record gets [the result](#the-audit-record) all the same.

**Later,** for `/message:stream`: pass on each piece at once, without a size limit. Record what was sent when the stream ends. [Use `EnableFullDuplex`](IDENTITY-BROKER.md#what-the-test-broker-showed-already).

### Headers

Both directions have a list of what may pass. The rest is removed, so a header that nobody thought of does no harm.

| | Passed on | Added |
|---|---|---|
| **To the agent** | `Accept-Language`, up to 256 bytes. `A2A-Version`, always `1.0` | `Content-Type: application/json` and the same `Accept`, whatever the client sent. `Loopstrata-Request`, `traceparent`: `00-<trace's id>-<a new span's id>-01`, and `x-client-trace-id` |
| **To the client** | `Content-Type`, if it's JSON. Another type is `AgentFailed` | `Loopstrata-Trace` **(new)**: the trace's id, to name in a complaint. `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` |

With `00` at the end of `traceparent`, an agent with OpenTelemetry's [default sampler](https://opentelemetry.io/docs/specs/otel/trace/sdk/#built-in-samplers) would send no traces.

**Substrate's router needs one more header for that:** `x-client-trace-id`, with the trace's id. Without it, Envoy in the router ended every `traceparent` with `00`, in 20 of 20 requests on a cluster. It does that when Substrate's telemetry is on, by its own sampling of 1 in 100. With the header, all 20 ended with `01`.

The router sends a `POST` with the type `application/grpc` to the agent as HTTP/2. That's one more reason why the client's `Content-Type` isn't passed on.

All agents share one host. So a cookie or a web page from one agent could harm another's users. Neither can pass.

## Its view of the cluster

**Built,** in [src/proxy/view/](../src/proxy/view/), and tested on a real API server with [the proxy's own rights](#rights). [The last look](#the-last-look) and [`/state`](#the-address-for-the-controller) use it.

It watches five things, and keeps them in memory:

| It watches | For |
|---|---|
| Orgs | The atespace, the roles, whether there's an `audit`, `AuditReady`, deletion |
| Agents | The uid, the audience, the template, the port and the sandboxes of its revisions, the card, deletion |
| Holds | What to refuse |
| `policy-<org>` | Who may use an agent |
| `signin-<org>` | How to check a token |

**A watch doesn't prove that it's up to date.** It can be silent because nothing changed, or because it's broken. So every 10 seconds the proxy also asks for a list, with a timeout of 5 seconds:
- all Holds, in full. There are few;
- the metadata only of the other four. It reads again each object whose `resourceVersion` isn't the one it has. Only the first list has the objects in full.

Each list is a consistent read: it leaves out `resourceVersion`, so the API server answers with its newest state.

**The view never goes back.** A slow list can arrive after the watch brought a newer Hold, and a late event after a newer list. So the proxy [compares each `resourceVersion`](https://kubernetes.io/docs/reference/using-api/api-concepts/#resource-versions), within one kind:
- It ignores an event that's older than the last list, or than the object that it has.
- A list doesn't remove, replace or bring back what a newer event changed or deleted. So the proxy remembers a deletion until a newer list is applied.
- **A list that's older than the one before fails the round.** That can happen if the API server is restored from a backup. The proxy then refuses everything until its replicas are restarted.

**What it can't read is never a yes.** A Hold that it can't read stops the whole Org. An Org, an Agent or a record that it can't read counts as missing.

**The age of the view is the time since the last complete round of lists began.** A round is complete when all of it is read and applied. Its *beginning* counts, since a Hold can be created while it runs. Two clocks measure it, and the longer time counts: Go's own can stand still while a computer sleeps, and the one on the wall can be set back.

| The age | Then |
|---|---|
| Up to 30 s | It serves |
| More, or no round was complete yet | It refuses each request that isn't sent yet with `NotReady`, on open connections too. `/readyz` fails. It sends no health checks to agents |

Each request looks at the age itself, at step 1 and at [the last look](#the-last-look). Nothing has to notice the time and switch something off.

**Requests that were sent go on when the view gets old.** If only this replica is cut off, the controller still sees a Hold and suspends the sandboxes. If the API server is down, nobody can create a Hold. The [broker](IDENTITY-BROKER.md#how-its-guarded) refuses new calls in both cases.

## Holds

1. When a Hold appears, it refuses new requests for that agent or Org with `Held`.
2. It **ends those under way** with `Interrupted`, except [an Eval's of the candidate](#an-evals-way-in) if the Hold is on the Agent. The controller suspends the sandboxes next, so they couldn't finish. The user gets a reason at once, and not a silence.
3. It stops the regular health checks, and waits for those under way.
4. Only then does it tell the controller that it refuses for this Hold. After that, this replica sends nothing more to the sandboxes that the Hold stops.

**That isn't enough to keep them asleep.** The router goes on with a start after the proxy has closed its request or stopped waiting for `/healthz`. It tries again for 5 seconds (`--parked-request-budget`), and never cancels its last try. Such a late try can wake a sandbox that the controller has just suspended. So the controller
[looks twice](CONTROLLER.md#holds) before it says `Stopped`, and goes on looking while the Hold is there.
We saw it on a cluster on 25 Dec 2026. One of the two replicas of `ateapi` stood still. A `/healthz` was closed after 2 seconds, and the sandbox was suspended through the other replica. The first replica went on 18 seconds after the close, and the sandbox woke at once. **So it can also be later than 15 seconds:** as long as a replica can stand still.

The watch brings a Hold at once. If the watch is broken, the next list does, after 15 seconds at most.

**An Agent or an Org that's being deleted** is refused in the same way, with `NotReady` for new requests.

## The address for the controller

**Built,** in [src/proxy/state/](../src/proxy/state/): `GET /state`, and the check of the controller's token. [The controller asks it](../src/controller/proxies/proxies.go) before it deletes a sandbox, and to find an agent that hangs. The two [ran together](../tests/two-customers/README.md#results). [Evals' way in](#an-evals-way-in) isn't built.

On a port of its own it takes [Evals](#an-evals-way-in), and answers `GET /state`:

```json
{
  "replica": "agent-proxy-7c9f-x2x8q",
  "age": 4,
  "refusesAll": false,
  "holds": [{ "org": "acme", "name": "my-agent-stopped", "uid": "..." }],
  "agents": [{
    "org": "acme", "agent": "my-agent", "uid": "...",
    "template": "my-agent--v3-a1b2c3",
    "sandboxes": [{ "name": "my-agent--v3-a1b2c3", "failingFor": 41 }]
  }]
}
```

| Field | Means |
|---|---|
| `age` | The age of the view, in seconds. A very large number if no round was complete yet |
| `refusesAll` | The view is old, so it refuses for every Hold, seen or not. It's `true` only when no health check is under way, and no request can [still be sent](#the-last-look). Also, no round of lists is under way: its lists could be from before a new Hold |
| `holds` | The Holds that it refuses for, when no request and no health check that they stop is under way. A Hold on a Loop is never here: the proxy knows no Loops |
| `template` | The revision that new requests go to. None if no revision serves |
| `sandboxes` | Those that it sends users' requests to, so never the candidate's |
| `failingFor` | Only after three failures: the seconds since the first. The controller ignores failures from before it [put the name on the list](CONTROLLER.md#when-the-platforms-part-changes) |

**With an old view, `holds` and `agents` are empty.** What the proxy knows then may be wrong. So only `age` and `refusesAll` count.

It never says what a request holds, or whose it is.

**How each side proves who it is:**

| | By | The other side checks |
|---|---|---|
| The proxy | The certificate that Substrate's signer `podidentity.podcert.ate.dev/identity` gives its pod | The SPIFFE id `spiffe://cluster.local/ns/loopstrata-proxy/sa/agent-proxy`. The same certificate opens the router |
| The controller | A service account token for the audience `agent-proxy` | It checks the signature with [the API server's public keys](https://kubernetes.io/docs/tasks/configure-pod-container/configure-service-account/#service-account-issuer-discovery), which it keeps. The subject is the controller's service account |
| Substrate's router | A certificate from the signer `servicedns.podcert.ate.dev/identity` | The name `atenet-router.ate-system.svc`, against that signer's ClusterTrustBundle. It's mounted in the proxy's pod |

The controller checks the certificate before it sends its token. A network policy lets only the controller connect. It asks each pod by its IP address, those that end too, and not the Service.

**The proxy doesn't ask the API server about the token.** A replica that's cut off from it must still be able to say that it refuses. It reads the public keys every 10 minutes, and again for a key that it doesn't know, at most every 10 seconds. If it can't read them, it keeps the last ones.

## Rights

**In Kubernetes.** Its service account is `agent-proxy`, in a namespace of its own, `loopstrata-proxy`. It writes nothing. [policies/agent-proxy-rights.yaml](../policies/agent-proxy-rights.yaml) has these rights:

| Where | It may |
|---|---|
| Orgs, Agents, Holds, everywhere | Get, list, watch |
| ConfigMaps in the controller's namespace | Get, list, watch. RBAC can't limit a list to some names, so it can read `live-…` and `openapi-…` too. No secret is in any of them. The [copies of OpenAPI documents](CONTROLLER.md#keeping-the-copy) can have 960 KiB each. So its watch must leave out those with the label `loopstrata.org/document` |
| The API server's public keys for service accounts | Read. Kubernetes allows that to every service account by default |
| Secrets | None through the API. Its own signing key and the key for conversations' ids are files in its pod |

**At Substrate.** It has no rights at `ateapi`. The router lets in the SPIFFE ids in `--ingress-allowed-spiffe-ids`.

- **The router lets an allowed client reach every sandbox of every Org.** So what keeps Orgs apart here is the proxy's own code. The atespace comes from the Org's status, and the Org from an address that the token was checked for.
- **List the proxy's id, and no other.** Substrate's quickstart lists `atenet-client`, for `kubectl ate proxy`. Whoever can get that certificate would reach every agent without a token, a role or a Hold.

**What somebody gets who breaks into it:** the messages and tokens that pass, and a way to every sandbox. They get no agent's credential, and can't open an id that was sealed before. So the pod has no shell, writes no files, and no person may go into it.

## Limits

[The edge](ARCHITECTURE.md#the-edge) stops large floods. These limits stop one user or one agent from using up the proxy. They're [settings](#settings), and not rights: what a model call may cost is in the [AccessPolicy](API.md#budgets).

| Limit, in each replica | Default **(guess)** |
|---|---|
| A message | 1 MiB, 10,000 values, 100 levels |
| A reply | 4 MiB, 40,000 values, 100 levels. Over them, it's `AgentFailed` |
| A `contextId` | 256 bytes. A reply can have it once for each message in its history |
| All headers of a request, or of a sandbox's answer | 32 KiB |
| The body of an answer to `/healthz` | 1 KiB |
| For each user and agent | 10 under way, 60 a minute |
| For each sandbox | 50 under way |
| For the replica | 200 under way. Each can need 5 MiB for its message and reply, so that's 1 GiB of memory. To [rewrite the replies](#the-reply) takes up to 150 MiB more |

**Built,** except the edge's part.

- **Each replica counts for itself.** With two replicas, a user can have twice as many. A shared count would need a store, and a flood doesn't need an exact one.
- **A user counts as soon as the token is checked,** and before the role. Requests without a valid token cost one signature check each, and the edge must limit them.
- **If there are several Orgs, each may have at most half of a replica's places.** So one Org's flood leaves room for the others.

## Replacing it

**Built.** A test stops the program during a request, and the user still gets the reply. Another test replaces two replicas one by one under load, and no request fails.

When a replica gets `SIGTERM`:
1. `/readyz` fails. It serves for 15 more seconds, until no load balancer sends it new connections.
2. It accepts no new connection, and closes idle ones. A request on an open connection is answered, and the connection then closes.
3. It waits for the requests under way, at most the longest request.
4. Until the end it watches Holds, and answers the controller. Then it exits.

So set `terminationGracePeriodSeconds` to the longest request and 30 seconds. Run at least two replicas on different nodes, with a PodDisruptionBudget of one away.

**Substrate's router isn't so patient.** When Substrate replaces a router, it cuts a request that's still open about 28 seconds later: 13 seconds of `--drain-delay`, then a window of 15 seconds that no flag changes. [Its manifest](https://github.com/agent-substrate/substrate/blob/v1.1.0/manifests/ate-install/atenet-router.yaml) has one replica by default. At installation, use two or more, so that new requests find one. Its manifest also advises to raise `--drain-timeout` and `terminationGracePeriodSeconds` together. **That doesn't help.** In its code, `--drain-timeout` makes only the step after that window longer.
On a cluster, requests were cut 34 to 35 seconds after the replacement began, and after 35 and 43 seconds with `--drain-timeout` at 6 minutes. So a Substrate upgrade cuts each request that takes longer. The user gets `Interrupted`. Do it when few people ask.

## Records, logs and metrics

### The audit record

For an Org with an [`audit`](ARCHITECTURE.md#the-audit-record), it sends two records for each request that gets to step 7:

| Record | Sent | Holds |
|---|---|---|
| The request | At step 7 | The trace's id, the time, the agent, the user's id, the policy's hash |
| The result | When the request ends, however it ends, also if the client has left | The trace's id, the time, how it ended, and whether the message was sent. If it was: to which revision, and the policy's hash then |

With `record: conversations`, the first also has the message and the second the reply, except for an Eval.

- **A request without a result** means that the proxy died, or that the service didn't take the second record. Nobody can say then if the agent acted.
- **A request that's refused before step 7 isn't in this record.** [The decision log](#the-decision-log) has it, if it's a decision about a right.
- **The audit service isn't designed yet** in this detail: its address, and how the proxy proves who it is there. Until it exists, the proxy refuses each Org that has an `audit`, with `NotReady`.

### The decision log

It writes [the entries](DRIVERS.md#the-decision-log) to its standard output, one JSON object in a line, with `"log": "decision"`. For `operation` it writes `message:send` or `card`. It logs refusals only: to use an agent changes nothing by itself. Each refusal is an entry of its own. **Built.** The program writes all else that it logs to its standard error.

### Logs and metrics

**Both are built.** Nothing collects them yet, and no alert exists: [the hosted platform](https://github.com/sachiachar/loopstrata-platform/issues/21) has to add them.

| It logs | It never logs |
|---|---|
| One line for each request: time, Org, agent, sandbox, trace's id, status, how long, sizes | A message or a reply, or a part of one |
| Changes of its view: a Hold that it applies, an old view, a new key's name | A token, an id, or a claim of one |
| Problems with an issuer, the router or the audit service: the kind of error | The user's id, except in the decision log. An IP address, or the client's `User-Agent` |

Each metric's name begins with `loopstrata_proxy_`:

| Metric | Name | Alert when |
|---|---|---|
| The age of the view | `view_age_seconds` | It's more than 20 s for 1 minute |
| Requests, by Org, agent and answer | `requests_total` | `NotReady` or `NotRecorded` rises |
| Requests under way by Org, and the most that a replica takes | `requests_under_way`, `requests_under_way_limit` | It's near the limit. With several Orgs, half of it is one Org's limit |
| How long requests take, for messages and for cards | `request_duration_seconds` | It's near the longest request |
| Time that the proxy adds before step 10. It includes the time in which the client sends the message | `added_seconds` | — |
| `NotSignedIn`, by Org | `requests_total`, with that answer | It rises: an attack, or a wrong setting |
| Issuers whose keys it can't read. The log has their addresses | `issuers_unread` | There's one for 10 minutes |
| Sandboxes that don't answer | **Not here:** the controller learns it from [`/state`](#the-address-for-the-controller) | [The controller's alert](CONTROLLER.md#what-to-watch) |

A good reply has the answer `Answered`. The other answers are [the names of the refusals](#what-it-answers-when-it-refuses). Each replica counts for itself, and begins again at zero. The usual metrics of a Go program are there too.

Metrics and `/readyz` have a port of their own, without a token. A network policy lets in only the metrics' collector and the kubelet. The collector's namespace has the label `loopstrata.org/collects-metrics: "true"`. To check a token, the proxy would need rights to create, and the API server. `Org` is empty if the address names one that doesn't exist, and the agent is empty without a good token: otherwise anybody could make metrics without end.

## Settings

| Setting | Default |
|---|---|
| Its host, and the certificate for it | None: required |
| How the edge proves who it is: the authority of its client certificate, or `private` for a [private link](ARCHITECTURE.md#the-edge) | None: required, and it doesn't start without one |
| Its ports: for users, for the controller, and for metrics and `/readyz` | 8443, 8444, 9090 |
| The longest life of a user's token | 1 hour |
| The longest request. The controller has the same one | 5 min. It doesn't start [with more](#streaming-and-time) |
| The broker's public key | None: required |
| Its own signing key | None: required |
| The key for [conversations' ids](#the-conversations-id) | None: required |
| The router's address | `atenet-router.ate-system.svc:8444` |
| Its certificate for the router and the controller, and the router's trust bundle | Mounted from [Substrate's signers](#the-address-for-the-controller) |
| The audit service's address | None: an Org with an `audit` is refused |
| More certificate authorities for issuers | None |
| The service account that may use [the controller's port](#the-address-for-the-controller) | `controller` in `loopstrata-system` |
| Every [limit](#limits) | Above |

**Built so far, each as a flag:** `--controller-address`, `--health-address`, `--router`, `--certificate`, `--router-authorities`, `--controller-namespace`, `--controller-account`, `--host`, `--host-certificate` and `--host-key`, `--broker-key` and `--signing-key`, `--context-key`, `--user-address`, `--edge-authority`, `--token-life`, `--longest-request`, `--issuer-authorities`, and of the limits `--per-sandbox`, `--per-user`, `--per-user-minute` and `--per-replica`. `--kubeconfig` is for a run outside a cluster.

It reads keys, certificates and trust bundles again when their files change: Substrate's certificates live for 24 hours at most. It reads the other settings, and the key for conversations' ids, only when it starts. The controller checks nothing here, so install both from the same values.

## Where the code goes

```
src/proxy/                 a Go module of its own
  cmd/agent-proxy/         starts it: settings, the three ports, how it ends
  view/                    the watches, the lists, the age, and who's held
  tokens/                  an issuer's keys, and the checks
  message/                 reads a user's message, and writes it again
  serve/                   the path of a request, the answers, the card, the limits
  sandboxes/               tunnels, the choice, health checks
  state/                   the address for the controller
src/requestid/             seals and opens the id. The broker uses it too
```

- **Go,** as for [the controller](CONTROLLER.md#why-go) and the test broker. An HTTP server, HPKE and Ed25519 are in the standard library.
- **Three dependencies:** client-go, cel-go and [go-jose](https://github.com/go-jose/go-jose) 4. Go-jose has the Apache 2.0 licence, checked on 16 Dec 2026. Check the others' when they're added.
- **It imports nothing of the controller's** except the generated types of our kinds, and the two small packages that these need: `status` and `catalogue`. A test checks this.
- **`src/requestid/` is one package for both programs,** so they can't disagree about the format. A fixed id with its keys, and one of each [record](#what-the-controller-gives-it), in `tests/fixtures/` show if a format changes.

## Testing it

Only the last row needs a cluster. The others use a real API server (envtest), a made-up issuer, and a program that plays the router. **Built so far:** *Tokens*, *Who may use it*, *The message*, *The conversation's id*, *The id*, *Headers* and *Addresses*. Also *Freshness*, for the view alone. *Framing* is built. So are *Once* and *The last look*, from the choice of a sandbox on, and of *Certificates* those for the router. *A release* and *Replaced* are built: a program plays the controller and the load balancer. *Limits* is built too. *Holds* is built without Evals, and *The controller's address* without the network policy.

| Test | Passes if |
|---|---|
| **Tokens** | Each row of [the checks](#what-it-checks) has a token that fails only there. Each is refused with the same answer. So are a made-up Org, and an Org whose issuer is down. So is a `signin-<org>` that's missing, of another uid, or of an unknown format. Keys that change and an expression that fails are cases too |
| **Who may use it** | Each row of [the table](#who-may-use-an-agent). An Agent that's deleted and made again gets nobody in. Another Org's user is refused |
| **Once** | The sandbox dies at each moment of a request: before the message, in it, after it, in the reply. An agent that counts gets each message once at most. The same with a client that sends `x-envoy-retry-on` and `X-Forwarded-For`. A 302, 303, 307 or 308 is never followed, for a message or for `/healthz` |
| **Framing** | A sandbox sends bytes after its answer, to `/healthz` or to a message: the next request never sees them. Each answer with [two meanings](#never-twice) is refused. At rest, no tunnel is open |
| **Freshness** | Cut off from the API server, it refuses within 30 seconds, on a connection that was open before. So it does if the watch is silent and the lists fail. A Hold that only a list shows is applied. A slow list that ends after the watch brought a Hold, a deletion or a new policy doesn't undo it. Nor does a late event undo a list |
| **The last look** | The view gets old at each moment between step 1 and step 10: while the message is read, in the audit service, while the tunnel opens, in `/healthz`. Nothing more reaches the sandbox. The same for a new Hold, a deletion, and a role that's taken away. `refusesAll` is never `true` before a request that still gets through |
| **Holds** | `/state` names a Hold only after the last request and health check have ended. An Eval of the candidate goes through one on the Agent, and so does its health check. An Eval with `current.template` gets `Held`. A Hold on the Org stops both |
| **Evals' way in** | On the users' port, each of the two headers is refused. On the controller's port, so is a request without the controller's own token |
| **Sandboxes that aren't started** | `replicas` goes from 1 to 3, and a sandbox crashes and is made again. No request and no health check names one before it's in `current.sandboxes`. The new one doesn't inherit the old one's failures |
| **The message** | Each row of [the table](#the-message), at each level. The agent and the audit service get the same text, and it isn't the client's. With `application/grpc`, nothing is sent. 1 MiB of small values needs little more memory than its text |
| **The reply** | Each row of [its table](#the-reply), in a message, a task's status, an artifact and the history. The user gets our text, and not the agent's. [Hidden characters](#hidden-text) are refused in both directions, and Persian, Hindi and emoji pass |
| **The conversation's id** | Two users with the same `contextId`: the agent gets two. One user gets the same one again. Ben sends the one that the agent has for Ada: the agent gets a third one. The user gets their own back, in each place of a reply |
| **The id** | Opened with another key, for another sandbox, Org or Agent, too late, changed, or signed by another or a removed key: refused. So is one from the future, and one that's valid for too long. The largest token fits |
| **Headers** | A list of made-up headers, in both directions: none passes. The user's token is in no request to the sandbox. `traceparent` ends with `01`, also at an agent on a cluster |
| **Addresses** | `..`, encoded slashes, double slashes, upper case and a query never reach another agent or address |
| **A release** | One replica sees the switch late. Under load, no request fails. The same for fewer `replicas`, and for sandboxes that are [replaced under the same template](CONTROLLER.md#connections-that-stay-open) |
| **Replaced** | Replicas are replaced one by one under load. No request fails |
| **The controller's address** | Without a token, with another service account's, and from another pod: refused |
| **Certificates** | Each is replaced before it ends, and no request fails. A router with another name or signer gets nothing |
| **Limits** | One user's flood is refused, and another user of the same agent is answered. One Org's flood leaves room for another's. So does a user's without a role |
| **Records** | With the audit service stopped, no message reaches an agent. Each way that a request can end gives a second record, also when the client has left. Each error after step 10 has one of the four names. After a test with made-up personal data, the logs have none of it |
| **On a cluster** | The questions below |

## To try first

Before it's written, on a real cluster with Substrate. [The test broker](../tests/broker/README.md) can play the agent.

**Tried on 17 Dec 2026,** with Substrate's own client, `atenet-client`. [The results](../tests/cluster/README.md#results) have more:
- `CONNECT` through the router reaches an agent that listens on port 8080 only. Port 80 of the same sandbox gives 503.
- A request to port 8080 wakes the sandbox when it's suspended.
- With the default `--route-timeout`, the router ends a request after 300 seconds.

**Tried on 25 Dec 2026,** with a client in a namespace of its own. [How, and all numbers](../tests/cluster/README.md#agent-proxys-questions):

| Question | Answer | What follows |
|---|---|---|
| Does `CONNECT` through the router work with a pod certificate of another namespace? | Yes, if the router's list has its account | [How it reaches one](#choosing-a-sandbox) |
| Is a message delivered once at most when its worker dies in the middle? | Yes, in two tries. But the client got no error in 5 minutes | [Question 12](#to-decide) |
| Does a reply arrive after 4 minutes and 50 seconds of silence? What comes after 6 minutes, with `--route-timeout` at 10? | The first arrives. The second is cut at 5 minutes | [The longest request](#streaming-and-time) stays at 5 minutes |
| Can the router wake a sandbox that was just suspended? | Yes, 19 seconds after the request was closed | [Holds](#holds) |
| How long after a sandbox dies does `/healthz` through the router fail? What does it cost to ask first? | At once, or after some seconds without an answer. To ask costs 6 to 7 ms in an open tunnel, for half of the calls | It asks before each message. A try needs [its limit](#health-checks-of-agents). [With a new tunnel](../tests/cluster/README.md#agent-proxys-own-code), that's 10 ms for half of the requests |
| Does a request survive the router's replacement, with a longer `--drain-timeout`? | No. It's cut after about 35 to 45 seconds | [Replacing it](#replacing-it) |
| Do common web servers accept a header of 11.5 KiB? | Seven of eleven do. [Gunicorn, Tomcat, Jetty and nginx refuse it](../tests/cluster/README.md#long-headers) by default | [The guide](AGENT-GUIDE.md) says so. The limit of the token stays |

**Still open:**

| Question | If not |
|---|---|
| What is in Keycloak's token for an agent's audience? The controller makes [agents' clients](DRIVERS.md#token-requests), but this was tested with a stand-in for Keycloak only. With a client and an audience that a test set up, a token had about 1.1 KB, and [the proxy's checks](../tests/keycloak/README.md#results) took it. For another client, [a test](../tests/keycloak/README.md#results) answered the rest: a token has about 1.3 KB, and lives for 5 minutes. A person can get a name like a client's account, and is then refused | If it's too large, ask Keycloak for a smaller one |

## To decide

The text above follows the recommendation. Each needs a yes or a no from the maintainer.

| # | Question | Recommendation | Because |
|---|---|---|---|
| 1 | **Which port does the current revision listen on, and which of its sandboxes are started?** `status.revisions` had neither. `spec.port` is already the new one while a release runs, and `spec.replicas` counts sandboxes that aren't started | Add `port` and `sandboxes`, a list of names, to the current revision and the candidate in the status. **Agreed, and in the schema** ([issue 35](https://github.com/sachiachar/loopstrata/issues/35)). The controller [writes them](CONTROLLER.md#what-is-built-of-an-agent), so far only in tests with stand-ins | Without `port`, a release that changes it stops the agent that serves. Without `sandboxes`, a health check starts one out of turn |
| 2 | How does the proxy learn to check a token? | The identity driver gives it as data, in `signin-<org>`. **Agreed and built** ([issue 34](https://github.com/sachiachar/loopstrata/issues/34)) | Otherwise the proxy knows one identity product |
| 3 | Is the id signed? | Yes, from the first format. **Agreed and built** ([issue 143](https://github.com/sachiachar/loopstrata/issues/143)) | Anyone with the public key could make one. It costs one more key |
| 4 | Is there streaming to users in version 1? | No. Propose it for the contract, with a field in `card` | An agent isn't asked for it, and can't say that it has it |
| 5 | May anyone use an agent that the policy doesn't name? | No | "Every role if none" is about an entry without `roles`. An agent without an entry has no model either |
| 6 | Is the card public? | No: it needs a token and a role | It shows customers' names and agents |
| 7 | Does a Hold end requests under way? | Yes | Their sandbox is suspended a moment later |
| 8 | Do Evals come in at the controller's port only, without a token of `eval-runner`? | Yes. Version 1 then needs no `eval-runner` client | The controller can't pass the edge's check, and nobody outside can then name a revision. It holds every Org's credential for `eval-runner`, so a second token would stop nobody |
| 9 | The names of the new headers | As above. They join [the contract's proposals](CONTROLLER.md#proposals-to-settle) | — |
| 10 | Does the audit record have the requests that the proxy refuses before step 7? | No: the decision log has those about a right | All Orgs share the audit service. Otherwise one user's refusals could slow it for everyone |
| 11 | Is a user's token refused if it lives for more than an hour? | Yes, unless set | Otherwise a role that's taken away could count for days |
| 12 | Does a request end when its sandbox dies? | Yes, with `Interrupted`, on [these signs](#when-a-request-ends-early). **Agreed on 25 Dec 2026, and built** | Otherwise the user waits for the whole longest request, 5 minutes, and learns nothing. The health checks run already |

## Not designed

- **What version 2 needs:** sessions, runs, history, and an id for a run that nobody asked for.
- **WebSockets, for voice agents** ([on the roadmap](../ROADMAP.md#later)). A call can last longer than every limit above. Each of these needs an answer first:
  - **Time.** Substrate ends a request after its `--route-timeout`, and counts the whole request. Whether that holds for a WebSocket in a `CONNECT` tunnel isn't tried. The proxy's longest request, and step 8 of a release that waits for it, assume minutes, not a call of an hour.
  - **Stopping.** A Hold, a right that's taken away and a suspend must end a call that's open. Today the controller waits up to 15 minutes for [open connections](CONTROLLER.md#connections-that-stay-open).
  - **Tokens.** The proxy refuses a user's token that lives for more than one hour, [unless set](#to-decide). It must end a call when the token expires, or check a new one in the call.
  - **The message.** The proxy checks and rewrites each message as JSON. It can't do that with audio. What it checks in a binary frame isn't known.
  - **Records.** Voice is personal data. What goes in [the audit record](ARCHITECTURE.md#the-audit-record), and whether audio goes there at all, needs a decision.
  - **Limits.** A call holds one of a replica's 200 places for all its time. The limits count requests, and not minutes or bytes.
  - **The model.** The agent's speech model needs a stream too, through the egress gateway, the [identity broker](IDENTITY-BROKER.md) and the model gateway. None of them was tried with a WebSocket. Substrate's egress rules have only `http` and `https`, so WebRTC over UDP can't leave a sandbox.
  - **Delay.** Each step on the way adds time, and a voice turn has little to spare. Nothing is measured.
- **An Eval that uses [a fallback model](CONTROLLER.md#running-cases).** If the gateway can do it, the wish must reach it through the id, which then gets one more field.
- **An Eval with `conversations`.** Its framework runs in a sandbox, and can't use the controller's port. It comes [after version 1](../ROADMAP.md).
- **The audit service's address,** as said above.
- **A user with several Orgs' roles,** or with a token for several agents. Each token is for one agent of one Org.
