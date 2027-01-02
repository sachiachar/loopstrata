<a href="../README.md"><img src="../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The documents

New here? Read [the README](../README.md) first, then [API.md](API.md).

## Understand it

| Document | Answers |
|---|---|
| [design/index.html](design/index.html) | What is built so far, and how does it work? Twelve short pages with diagrams. Open the file in a browser |
| [ARCHITECTURE.md](ARCHITECTURE.md) | How do the controller, Substrate and the platform work together? What happens to a request, a release, a crash? |
| [CONTROLLER.md](CONTROLLER.md) | What is the controller, and what is it for? How will version 1 work, what does it refuse, how is it run, and in which order is it built? It also explains the terms |
| [AGENT-PROXY.md](AGENT-PROXY.md) | How does a user's request reach an agent, who is refused, and how is it built? |
| [IDENTITY-BROKER.md](IDENTITY-BROKER.md) | How does an agent's call get the right user's token, without the agent ever holding one? |
| [DATA-MODEL.md](DATA-MODEL.md) | How do the kinds relate? What names are derived, and how are references checked? |
| [decisions/](decisions/README.md) | Why is the design as it is, and what was refused? Architecture decisions, a file for each |
| [LANDSCAPE.md](LANDSCAPE.md) | Which open-source projects are similar, and how does this differ? |
| [VENDOR-MAP.md](VENDOR-MAP.md) | Which products work in each layer and plane? A picture, and the same list with links |

## Use it

| Document | Answers |
|---|---|
| [API.md](API.md) | What is each kind for, what does it become, and who writes it? How do [an agent, a harness and a Loop](API.md#agent-harness-and-loop) differ? [examples/acme/](../examples/acme/) is a customer, with what version 1 accepts |
| [REFERENCE.md](REFERENCE.md) | What are a kind's fields, rules and status, and each driver's settings? Generated: don't edit it |
| [CONSOLE.md](CONSOLE.md) | What does the web console do, and why? [src/console/](../src/console/README.md) says how to run it |
| [COMPATIBILITY.md](COMPATIBILITY.md) | What does it need, in which versions, and what has been tested? |

## Extend it

| Document | Answers |
|---|---|
| [AGENT-GUIDE.md](AGENT-GUIDE.md) | How do I build an agent that runs here, and keep personal data out of its logs and traces? |
| [DRIVERS.md](DRIVERS.md) | How does another vendor's product plug in? |
| [CONTRIBUTING.md](../CONTRIBUTING.md) | How do I set up, test and send a change? |
| [TESTS.md](TESTS.md) | Which tests are there, what does each prove, and with which real product did it run? So far it has those of the controller's drivers and loops. Generated: don't edit it |

## The project

These stay in the repository's root, where people and GitHub look for them.

| Document | Answers |
|---|---|
| [ROADMAP.md](../ROADMAP.md) | What comes next? |
| [CHANGELOG.md](../CHANGELOG.md) | What changed in each release? |
| [GOVERNANCE.md](../GOVERNANCE.md), [MAINTAINERS.md](../MAINTAINERS.md) | Who decides, and how? |
| [ADOPTERS.md](../ADOPTERS.md) | Who uses it? |
| [SECURITY.md](../SECURITY.md) | How do I report a vulnerability? |
| [VULNERABILITIES.md](VULNERABILITIES.md) | Which flaws are known in what it's built from, and what fixed each one? |
| [CODE_OF_CONDUCT.md](../CODE_OF_CONDUCT.md) | What behaviour is expected? |
| [LICENSE](../LICENSE) | May I use it? Yes, under Apache 2.0 |
