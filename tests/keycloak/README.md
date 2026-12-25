<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The controller with a real Keycloak

This runs the controller's loops with [the driver for Keycloak](../../src/controller/drivers/identity/keycloak/keycloak.go) against a real Keycloak, in a container on your computer.

| Real | Stand-in |
|---|---|
| Keycloak 26.8.3, over https | The gateways |
| The API server, with the admission policies and the controller's own rights | The sandboxes |
| The controller's loops and the driver | |

You need Docker, Go, and `KUBEBUILDER_ASSETS` ([what that is](../../src/controller/README.md#run-the-tests)). It takes about 4 minutes, and more the first time:

```sh
tests/keycloak/run.sh            # PORT=18444 tests/keycloak/run.sh, if 18443 is taken
```

[run.sh](run.sh) starts Keycloak on `127.0.0.1` only, with passwords and a certificate made for this run. It sets up the controller's client as [the skill](../../.claude/skills/driver-keycloak/SKILL.md) says, and starts
[the test](../../src/controller/drivers/identity/keycloak/try/try_test.go). Then it runs [the test of `agent-proxy`'s token checks](../../src/proxy/tokens/keycloak_test.go), with two realms of its own. It removes the container at the end. Without the script, `go test` skips this test.

## Results

**It passed on 17 Dec 2026, and again on 25 Dec,** with `quay.io/keycloak/keycloak:26.8.3` in its development mode, and an API server of Kubernetes 1.37.0.

| Tried | Result |
|---|---|
| A wrong secret | The Platform's `Reachable` is `False`, `Refused` |
| A Secret that doesn't name Keycloak's host | `ConfigValid` is `False`, `HostNotAllowed`. No realm was made |
| A certificate that isn't trusted | `Refused`. All else here runs with the driver as the program makes it, and with the test's certificate in the place of the system's authorities |
| An Org | `IdentityReady` is `True`. The realm has the Org's uid, its roles, and the settings of the driver |
| The record `signin-acme`, with tokens of a user, of a client for itself, and of a user named `service-account-ben` | Keycloak's own description has the same issuer and address of the keys. Each token is signed by one of those keys. Only the first is a person's, and has the user's role. Tried on 25 Dec 2026 |
| The Org's roles change, and somebody adds one by hand | The realm has the Org's roles and Keycloak's own, and no others. A setting that the realm's admin changed stays |
| A realm that another admin made | `NotOurs`. Nothing in it changed |
| The same realm, once a person gives it to the Org | `NotOurs` with the mark alone. The message says what else is needed. `True` once the controller has rights there too |
| A realm with another mark, over which the controller has rights | `NotOurs`, and its roles stay |
| An Org behind a shared gateway that takes one issuer only | `TokensNotAccepted`. No realm was made |
| Keycloak stops | `NoAnswer`. `status.scopes` keeps the realm's name |
| It comes back | The Org is `True` again by itself, and an Org made meanwhile gets its realm |
| A client without the scope `kc-admin-api`, or without the role `create-realm` | `Refused`. The message says what is missing |
| A realm imported with a role whose id is `../../cedar` | `Refused`, and the realm of the Org `cedar` stays. Once a person has removed that role, the Org gets its roles |
| The realm's default role gets the name of one of the Org's roles | `Refused` |
| Two calls at the same time make a realm, and then change its roles, for 25 Orgs | One realm for each Org, with exactly its roles. A call that comes second can be told to try again |
| 130 roles, then 120 | All are there, then 10 are gone |

**`agent-proxy`'s token checks passed on 25 Dec 2026,** with the record that the driver gives. The test made the clients and the audience itself, since the controller makes no agent's client yet.

| Tried | Result |
|---|---|
| A user's token for the agent | Taken, with the user's role. It had 1,066 bytes |
| A user of another Org, and this user at another Org | Refused: the key isn't one of that Org's realm |
| A token for no agent, and the front end's own ID token | Refused: the audience |
| A client that asked for itself, and a user named `service-account-ben` | Refused: not a person |
| Keycloak gets a new key | The first token with it is refused. After 10 seconds, the new key counts, and the old one still does |

Not tried: the program in a cluster, a Keycloak with a database of its own, a user who signs in with a browser, and agents.
