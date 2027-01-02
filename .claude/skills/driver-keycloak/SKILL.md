---
name: driver-keycloak
description: The keycloak driver, for identity. Use when working on sign-in with Keycloak, an Org's realm and its roles, an agent's client and its token exchange, the controller's client, or the owner mark on a realm.
---

# keycloak

Module **identity**: [keycloak.py](../../../src/drivers/identity/keycloak.py). [Its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

**Built,** in Go: [keycloak.go](../../../src/controller/drivers/identity/keycloak/keycloak.go) does what an Org needs. It ran against a real Keycloak 26.8.4, and before that 26.8.3: [the results](../../../tests/keycloak/README.md#results).

- An Org becomes a realm with the Org's name. So no Org can have the name `master`: Keycloak's own admins are there.
- The [owner mark](../../../docs/CONTROLLER.md#the-owner-mark) is the realm's attribute `loopstrata.org/owner`. One write makes the realm, its mark and its roles.
- The Org's roles are realm roles. Keycloak needs three of its own in each realm: `offline_access`, `uma_authorization` and `default-roles-<realm>`. The driver leaves them, and refuses an Org's role with such a name.
- The controller signs in again for each step, in the realm `master`, with client credentials.
- **Each Org has an issuer of its own** (`issuer_per_org`). So an Org needs gateways of its own, unless the gateway's driver has `org-issuers`.
- **A gateway knows an Org's tokens from [token.go](../../../src/controller/drivers/identity/keycloak/token.go).** It calls nobody. A real agentgateway took [the tokens of a real Keycloak](../../../tests/agentgateway/README.md#the-joint-run) with it, on 25 Dec 2026.

| Token field | Value | Why |
|---|---|---|
| Issuer | `<url>/realms/<realm>` | The realm is the Org's `status.scopes.identity`. Another realm, or none, is refused |
| Keys | The issuer, then `/protocol/openid-connect/certs` | Keycloak's JWKS path |
| Agent | `azp` | The client that asked for the token: after an exchange, the agent's client |
| Roles | `realm_access.roles` | The Org's roles are realm roles |
| Audience | What the loop gives, such as `agw-models` | [The same rule](../../../docs/CONTROLLER.md#the-audience-of-a-gateway) for each identity driver |

**`agent-proxy` will know a user's token from the same file,** with `SignIn`. It gives [the record](../../../docs/AGENT-PROXY.md#what-the-controller-gives-it) `signin-<org>`. We tried it with real tokens on 25 Dec 2026:

| It says | Value | Why |
|---|---|---|
| Algorithms | `RS256` | A realm's default. If a realm's admin chooses another, nobody can sign in |
| Org | `claims.iss` is the issuer | Each Org has a realm |
| Person | `!claims.preferred_username.startsWith('service-account-')` | A client's own token has the name `service-account-<client>`. Keycloak lets an admin give a person such a name, and that person is then refused |

- A token without `preferred_username` is refused. It comes from the client scope `profile`, so a front end's client must have that scope. It's a default one.
- A token had about 1.3 KB with one role, and lived for 5 minutes.

**An agent's client is built too,** in [agents.go](../../../src/controller/drivers/identity/keycloak/agents.go). The Agents' loop calls it. It ran against a real Keycloak on 25 Dec 2026, called by a test and not by the loop.

| Part | Value | Why |
|---|---|---|
| Client id, and audience | `agent-<org>--<agent>-<first 8 characters of the Agent's uid>` | An Agent that's made again gets another id. So no old token and no gateway's rule for the old one fits it |
| Owner marks | The attributes `loopstrata.org/owner`, with the Org's uid, and `loopstrata.org/agent`, with the Agent's | They come in the same write as the client |
| Flows | A service account and the token exchange. No other | It gets tokens with its secret only |
| Its own scopes | None but `service_account`, which Keycloak adds itself | The realm's default ones add names, mail addresses and roles of clients |
| A client scope `loopstrata-<audience>` for each gateway, as an optional one | It adds the audience, the user's id (`sub`) and the realm roles | Without that scope, a token has no audience and no roles. It has the Org's mark too |

- **The scope names the gateway, not the parameter `audience`.** With `audience=agw-models`, Keycloak answers 400, `Audience not found`: it takes only the id of a client there. With the scope alone, no client of that name is needed.
- **The broker's requests come from `TokenRequests`.** The broker signs in with HTTP Basic. An exchanged token had 970 bytes, no mail address, no name and no refresh token.
- **A front end must put the agent's audience in its users' tokens.** Give its client a mapper of the kind `oidc-audience-mapper`, with the agent's client as `included.client.audience`. The driver doesn't make it. After an Agent is made again, it needs the new name from `status.audience`.

**Set up the controller's client,** in the realm `master`. [run.sh](../../../tests/keycloak/run.sh) has the commands.

| Setting | Why |
|---|---|
| Confidential, with a service account. No other flow | The controller signs in as itself |
| The realm role `create-realm`, and no other | Keycloak gives it all rights over a realm that it makes, and none over the others |
| The client scope `kc-admin-api`, as a default one | Without it, the admin API answers 401 |
| The attribute `client.use.lightweight.access.token.enabled: true` | Without it, the token lists the rights over each realm. See below |

The realm gets three settings when it's made. The driver never changes them later, since they're then the realm's admins' to decide:

| Setting | Why |
|---|---|
| `registrationAllowed: false` | A stranger who signs up would be one of the Org's users |
| `bruteForceProtected: true` | Nobody tries passwords without end. Keycloak's default is off |
| `sslRequired: external` | Passwords and tokens need https, except from private addresses |

## Watch out for

- **No user of an Org's realm may have `manage-realm` or `realm-admin` there,** also no operator. Administer the realm from the realm `master`. We tried `manage-realm`: that person could change the owner mark, make roles, and give the realm another name, which keeps its mark.
- **`manage-users` can take over such a user.** We tried it: Keycloak answered 403 when that person changed the mark, made a role, or gave itself `manage-realm`. But it could set the password of a user with `manage-realm`, sign in as that user, and change the mark.
- **A normal access token grows by about 535 bytes for each realm.** With about 120 realms it had 65 KB, and Keycloak's admin API answered 431 to every call, for every Org. A lightweight token stayed at 845 bytes.
- **Rights over a new realm aren't in a normal token from before.** So never keep a token from one step to the next.
- **No user of an Org's realm may have `manage-clients` either.** We tried it: that person could change an agent's client, also its marks. `manage-users` alone got 403 for that. So did `view-clients` when it asked for the secret.
- **An update of a client doesn't change its scopes,** and Keycloak doesn't say so. The answer is 204. Link and unlink each scope with a call of its own. The driver does.
- **A client that's public for a moment loses its secret.** The driver puts the setting back, and makes a new secret.
- **A person can take the name `service-account-<client>`.** Keycloak then answers 409, that the client exists, and makes none. Remove that user.
- **Two audiences in one token are possible,** if a request names both scopes. The broker must ask for one.
- A client scope that's no longer used stays in the realm. No agent's client has it. If somebody deletes one that's in use, the agents lose that gateway until the driver runs for each.
- A client that somebody switched off stays off, and the driver says `Refused`.
- `GET /admin/realms/<name>` answers 200 for another's realm too, with its public part only: no `id` and no attributes. That isn't the Org's realm: it's `NotOurs`.
- **To give a realm that exists to an Org,** write the mark there, and give the controller's service account the roles of the client `<realm>-realm` in `master`. The mark alone isn't enough, since the controller can't see it.
  The driver then removes the realm's other roles.
- A second create answers 409, and changes nothing. If two come at the same moment, one can get 400: 6 times in 40 tries. There was always one realm, with all its roles.
- **Keycloak shows a new realm a moment before the rights over it,** up to 0.2 seconds on an idle one. Until then it looks like another's, so the driver looks twice before it says `NotOurs`.
- A role's name can have a slash in it. So remove a role by its id.
- **An id can be any text if somebody imported the realm from a file.** The id `../../globex` in the address of a role led to another Org's realm, and removed that. So the driver sends only names and ids of letters, digits, `.`, `_` and `-`, and refuses others.
  Remove such a role by its name, in the admin API.
- Somebody with `manage-realm` can give the default role another name. Every user of the realm has that role, so the driver refuses an Org's role with the same name.
- **Over https, the driver must offer HTTP/1.1 only.** A clone of Go's default transport still offers HTTP/2, also if its `Protocols` say otherwise. Keycloak then chose HTTP/2, and every call failed.
- The client's id and secret are escaped before they go in the header. Keycloak refuses a secret with a `%` otherwise.
- Keycloak's guide says not to show `/admin` to the internet. The controller needs it: give a `url` that reaches it.
- The program trusts the system's certificate authorities only. There's no setting for another one yet.

## A test user's sign-in

**Not built.** An [Eval](../../../docs/CONTROLLER.md#eval) needs it, as [issue 39](https://github.com/sachiachar/loopstrata/issues/39) decided. We tried the sign-in by hand on 30 Dec 2026, with Keycloak 26.8.4 on a test cluster.

| Part | What we know |
|---|---|
| The client | It needs one of its own, with `directAccessGrantsEnabled`. An agent's client has only the service account and the token exchange |
| The audience | A mapper `oidc-audience-mapper` on that client, with the agent's `status.audience` as `included.client.audience`. `agent-proxy`'s checks took the token |
| The mark | A group, such as `loopstrata-test`. **Not tried:** to give it, or to read it with the controller's client |
| Who can give it | Anyone with `manage-users`, for all groups of the realm. Read in Keycloak's guide for 26.8.4, not tried. So give this role to Org admins only, never to a test user or an agent's team |

- **Whoever has that client's secret and a user's password gets a token for the agent.** So the secret must stay outside sandboxes. Where the controller keeps it isn't designed.
- Not known: a way for a realm that forbids passwords, or asks for a second factor.

## Not built or checked

- **An agent's audience, tried on 25 Dec 2026:** a mapper `oidc-audience-mapper` on the front end's client puts the agent's client in `aud`. `agent-proxy`'s checks took such a token. An ID token has the front end's own client there, so they refuse it.
- **The Agents' loop and the identity broker ran with a real Keycloak** [on 27 Dec 2026](../../../tests/two-customers/README.md#results): the loop made the clients, and the broker exchanged users' tokens with them. The loop puts the client's secret in the broker's namespace.
- **No gateway got an exchanged token yet.** At a real one, we tried the issuer, the claim `azp` and the audience with client credentials only, on 25 Dec 2026. The test with a real Keycloak compares an exchanged token with what `Token` says. Keycloak puts its own address in `iss`. If it uses another address than the provider's `url`, such as a public host name, no gateway accepts the token.
- **A token stays good until it ends,** 5 minutes by default, also after its client is deleted.
- **An `http` url puts the keys on plain HTTP.** `Token` takes it, and the gateway then fetches the signing keys without TLS. Use it only for an address inside the cluster.
- **Deleting a realm and an agent's client ran with a real Keycloak 26.8.4** [on 2 Jan 2027](../../../tests/cluster/README.md#deleting-an-agent-and-an-org). Afterwards the realm gave a 404. `RemoveOrg` deletes the Org's realm with all its users, and Keycloak keeps no copy. It never deletes `master`, or a realm without the Org's mark. Not tried: how long a real Keycloak takes for a realm with many users. Each call ends after 4 seconds.
- Not built: users, and the link to an Org's own accounts.
- Not tried: a Keycloak with a database of its own or with several nodes, one behind a proxy, and another version than 26.8.3 and 26.8.4.
- Tried in a kind cluster over http, with a real gateway, on 25 Dec 2026. With a real Substrate, Langfuse and users of two Orgs, it ran [on LKE](../../../tests/two-customers/README.md#results) that day. On 26 Dec, a gateway there also used the roles in its tokens.
