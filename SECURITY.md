<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Security

## Reporting a vulnerability

**Don't open a public issue.** Report it privately with
[GitHub's form](https://github.com/sachiachar/loopstrata/security/advisories/new) (*Security*, then
*Report a vulnerability*). If you can't use it, email <sachi.achar@gmail.com>.

Say what's affected, how to reproduce it and what an attacker could do. Never include real credentials or customers' data.

We aim to:
- reply within 7 days;
- tell you whether we agree, and what we plan, within 14 days;
- publish a fix and an advisory within 90 days, and credit you if you'd like.

Please keep it private until then.

## Supported versions

Fixes go to `main`, and then into the next release. Older releases get none. [CHANGELOG.md](CHANGELOG.md) lists the releases. Don't use any of them in production yet.

## Known flaws

[VULNERABILITIES.md](docs/VULNERABILITIES.md) lists the public flaws in what Loopstrata is built from, and the fix for each. It also says [how we look for flaws in our own code](docs/VULNERABILITIES.md#flaws-in-our-own-code).

## What counts

The controller handles only five kinds, has a reader for the addresses that an Org's team writes, and has parts of its first drivers, for Keycloak, Substrate and for model services. All of it counts. A flaw in the design matters too, because it's cheap to fix now. We'd like to
hear of any way to break what Loopstrata promises:
- an agent acts as someone other than the signed-in user, or beyond the rights it was granted;
- an agent gets hold of a model or API key;
- an agent reaches a host that its egress profiles don't allow, or goes around a gateway;
- one Org reaches another's agents, knowledge or data;
- a resource that the schema or its checks should have refused is accepted.

## What doesn't

- **The console has no sign-in.** It's a simulation for your own machine: it listens only there, and you pick who you
  are from a list. Reaching it from another machine or through another website would count.
- **Drivers are trusted code.** They run in the controller and read their provider's Secret
  ([DRIVERS.md](docs/DRIVERS.md#adding-one)).
- Flaws in Agent Substrate, or in a product a driver connects to: report those to that project.
