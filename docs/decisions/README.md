<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Architecture decisions

Each file here has one decision that's hard to undo: the problem, what we decided, what we refused and what follows. The other documents say how the design is now. These files say why.

Words that you don't know are in [Terms and abbreviations](../CONTROLLER.md#terms-and-abbreviations).

This isn't [the decision log](../DRIVERS.md#the-decision-log), where gateways and `agent-proxy` write which calls they refused.

## All decisions

| Number | Decision | Status | Date |
|---|---|---|---|
| [0001](0001-kubernetes-api.md) | An API of Kubernetes kinds, from one schema | Accepted | 11 Dec 2026 |
| [0002](0002-substrate-sandboxes.md) | Agents run in Substrate's sandboxes | Accepted | 11 Dec 2026 |
| [0003](0003-no-database.md) | No database for the controller's own state | Accepted | 11 Dec 2026 |
| [0004](0004-one-driver-contract.md) | Every product behind one driver contract | Accepted | 13 Dec 2026 |
| [0005](0005-hold-as-a-kind.md) | Hold, an emergency stop, is a kind of its own | Accepted | 13 Dec 2026 |
| [0006](0006-status-by-the-controller-only.md) | Only the controller writes status | Accepted | 16 Dec 2026 |
| [0007](0007-go-for-the-controller.md) | The controller is written in Go | Accepted | 16 Dec 2026 |
| [0008](0008-identity-broker-outside-the-sandbox.md) | The identity broker is outside the sandbox | Accepted | 16 Dec 2026 |
| [0009](0009-secrets-name-their-hosts.md) | A Secret names the hosts that may get it | Accepted | 16 Dec 2026 |
| [0010](0010-audit-record-outside-the-agent.md) | The audit record is made outside the agent | Merged, open in [#38](https://github.com/sachiachar/loopstrata/issues/38) | 16 Dec 2026 |
| [0011](0011-shared-cases-for-two-languages.md) | The same checks in Python and Go, kept in step by shared cases | Accepted | 16 Dec 2026 |
| [0012](0012-agent-proxy-the-only-way-in.md) | `agent-proxy` is the only way in, without streaming in version 1 | Accepted | 17 Dec 2026 |
| [0013](0013-act-as-the-signed-in-user.md) | An agent acts as the signed-in user, and the gateways check each call | Accepted | 11 Dec 2026 |
| [0014](0014-openapi-tools.md) | Each OpenAPI Tool gets a checked document and a gateway of its own | Accepted | 26 Dec 2026 |
| [0015](0015-mark-objects-log-decisions.md) | Drivers mark what they make, and gateways log what they decide | Accepted | 16 Dec 2026 |
| [0016](0016-shared-counter-for-limits.md) | The gateways count limits together, in a shared counter | Accepted | 29 Dec 2026 |
| [0017](0017-rewrite-what-passes-the-proxy.md) | `agent-proxy` rewrites each message and each reply, and refuses hidden text | Accepted | 29 Dec 2026 |
| [0018](0018-namespace-is-the-org.md) | An Org's namespace is the Org | Accepted | 11 Dec 2026 |
| [0019](0019-prove-that-agents-only-send-traces.md) | The driver proves that agents can only send traces | Replaced by [0023](0023-one-address-for-a-trace-store.md) | 31 Dec 2026 |
| [0020](0020-each-org-names-its-trace-store.md) | Each Org names a trace store of its own | Accepted | 30 Dec 2026 |
| [0021](0021-one-address-for-models-and-for-tools.md) | An agent has one address for models and one for tools, and the broker finds the gateway's | Accepted | 26 Dec 2026 |
| [0022](0022-one-place-for-all-keys.md) | A person puts every key in one place, and the controller does the rest | Accepted | 1 Jan 2027 |
| [0023](0023-one-address-for-a-trace-store.md) | The driver checks a trace store at the one address that agents use | Accepted | 2 Jan 2027 |

**0001 to 0013 were written on 17 Dec 2026, after the decisions.** Their reasons come from the documents, commits, issues and pull requests. Where none was found, the file says "Not written down at the time". 0015 was written on 27 Dec, in the same way. 0018 was written on 30 Dec, and its reasons are of that day.

**The date** is the day when a commit or a pull request brought the decision into the documents.

**Accepted doesn't mean built.** [The roadmap](../../ROADMAP.md) says what exists.

**These decisions have no file yet:**

| Decision | Where it is |
|---|---|
| Budgets in money | [#43](https://github.com/sachiachar/loopstrata/issues/43), merged before its issue |
| One installation for each cluster, and each Org in one cluster | [Several clusters](../CONTROLLER.md#several-clusters) |
| The Evals that block must pass before a new revision serves | [Releasing](../CONTROLLER.md#releasing) |
| Only Argo CD changes our kinds, apart from Holds | [git.yaml](../../policies/git.yaml) |

## Who may change these files

**Only a [maintainer](../../MAINTAINERS.md) adds or changes a file here.** That holds for the template and this page too. [CODEOWNERS](../../.github/CODEOWNERS) names them, so GitHub asks one of them to review each such change.

**Everyone can propose a decision, or object to one.** Open [an issue](../../CONTRIBUTING.md#titles-and-labels), and leave this folder out of your pull request. If the decision is taken, a maintainer writes the file, with a link to your issue. The same holds for a mistake that you find here.

## When a change needs a file

| Needs one | Needs none |
|---|---|
| A new kind, or a change to the API or the driver contract that's hard to undo | A normal fix, or a new optional field or setting that fits an earlier decision |
| A security rule that other parts rely on | A clearer text, a test or a new version of a library |
| The choice of a product or a language | A choice that's easy to change later |

## How a maintainer adds one

1. Copy [template.md](template.md) to `NNNN-short-name.md`, with the next free number.
2. Fill in every heading, on about one page. Link to the details.
3. Write the bad sides too. Never invent a reason.
4. Add a line to the table in [All decisions](#all-decisions).
5. Send it in the pull request that changes the design's documents. If somebody else wrote that one, send the file in a pull request of your own.

A change to the API or the driver contract [starts as an issue](../../GOVERNANCE.md#decisions). If it needs a file, the file comes when the issue closes. Two of the open issues are about something that was merged before: [#38](https://github.com/sachiachar/loopstrata/issues/38) and [#43](https://github.com/sachiachar/loopstrata/issues/43). For the first, 0010 is there already.

## Status, and changes

| Status | Means |
|---|---|
| Accepted | It holds |
| Merged, and open for objections | It's in the documents already, but its issue is still open. The answer can change the file. If only a part is open, the status names it |
| Replaced by NNNN | A newer file holds instead |

**Nobody rewrites an accepted decision.** To change one, add a new file. Then set the old file's status to "Replaced by", with a link. In an accepted file, change only the status and the links. So give each sentence about what's built or tested its date.

`generate.py` doesn't check YAML in this folder. An old decision can show what was true then, and the schema moves on.
