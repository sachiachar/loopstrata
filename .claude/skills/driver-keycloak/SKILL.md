---
name: driver-keycloak
description: The keycloak driver, for identity. Use when working on sign-in with Keycloak, an Org's realm and its roles, the controller's client there, or the owner mark on a realm.
---

# keycloak

Module **identity**: [keycloak.py](../../../src/drivers/identity/keycloak.py). [Its keys](../../../docs/REFERENCE.md#drivers).

## How it does its part

**Built,** in Go: [keycloak.go](../../../src/controller/drivers/identity/keycloak/keycloak.go) does what an Org needs. It ran against a real Keycloak 26.8.3: [the results](../../../tests/keycloak/README.md#results).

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
| Audience | `loopstrata-models` or `loopstrata-tools` | Provisional, see below |

**`agent-proxy` will know a user's token from the same file,** with `SignIn`. It gives [the record](../../../docs/AGENT-PROXY.md#what-the-controller-gives-it) `signin-<org>`. We tried it with real tokens on 25 Dec 2026:

| It says | Value | Why |
|---|---|---|
| Algorithms | `RS256` | A realm's default. If a realm's admin chooses another, nobody can sign in |
| Org | `claims.iss` is the issuer | Each Org has a realm |
| Person | `!claims.preferred_username.startsWith('service-account-')` | A client's own token has the name `service-account-<client>`. Keycloak lets an admin give a person such a name, and that person is then refused |

- A token without `preferred_username` is refused. It comes from the client scope `profile`, so a front end's client must have that scope. It's a default one.
- A token had about 1.3 KB with one role, and lived for 5 minutes.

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

## Not built or checked

- **Agents' clients, and the token requests for them, aren't built.** In our tests of 17 Dec 2026, one client could exchange a user's token for an audience, if the user's token named that client and the request had a `scope`.
- **An agent's audience, tried on 25 Dec 2026:** a mapper `oidc-audience-mapper` on the front end's client puts the agent's client in `aud`. `agent-proxy`'s checks took such a token. An ID token has the front end's own client there, so they refuse it.
- **The audience in a gateway's Token is provisional.** The Platform's gateway provider has an `audience`, or its name if none. The driver isn't told that provider, so it gives `loopstrata-<part>`. A maintainer decided on 25 Dec 2026 that the schema is right, with different names for models and tools, such as `agw-models`. That isn't built: [issue 185](https://github.com/sachiachar/loopstrata/issues/185). The broker must ask for the same audience.
- **At a gateway, checked with client credentials only:** the issuer, the claim `azp` and the audience, on 25 Dec 2026. Not checked: the audience of an exchanged token. Keycloak puts its own address in `iss`. If it uses another address than the provider's `url`, such as a public host name, no gateway accepts the token.
  Keycloak may also need a client with the audience's name in each realm.
- **An `http` url puts the keys on plain HTTP.** `Token` takes it, and the gateway then fetches the signing keys without TLS. Use it only for an address inside the cluster.
- Not built: deleting a realm, users, and the link to an Org's own accounts.
- Not tried: a Keycloak with a database of its own or with several nodes, one behind a proxy, and another version than 26.8.3.
- Tried in a kind cluster over http, with a real gateway, on 25 Dec 2026. Not tried together with a real Substrate.
