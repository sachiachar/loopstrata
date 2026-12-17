---
name: driver-substrate
description: The substrate driver, for the sandboxes agents run in and for running generated code. Use when working on Agent Substrate, actors, snapshots, suspend and resume, crashes, egress policies, or code.run in gVisor.
---

# substrate

One driver for two modules, with a file in each: [sandboxes/substrate.py](../../../src/drivers/sandboxes/substrate.py) for agents and
[code/substrate.py](../../../src/drivers/code/substrate.py) for generated code. [Its settings](../../../docs/REFERENCE.md#code-substrate),
[its features](../../../docs/REFERENCE.md#drivers).

## How it does its part

**Agents.** Each Org has an atespace, and each sandbox is an actor made from a template. Egress is limited by hostname, and credentials are added outside the
sandbox. [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md#how-each-archetype-maps-to-substrate) maps each archetype to it.

**Code.** The layer's own **code service** keeps one actor for each Tool, user, agent and conversation, `code--c-<hash>`. It starts from a warm snapshot, and has the
Tool's hosts and no credential. [How a call goes](../../../docs/ARCHITECTURE.md#on-substrate).

## Watch out for

- **Suspend with `DURABILITY_MODE_SYNCHRONOUS`.** Otherwise a sandbox can be reported as suspended before its snapshot is stored safely.
- **A `CRASHED` actor won't resume** until it has been reverted to its last snapshot. What came after that is lost: say so, and don't repeat the call.
- **A template's warm ("golden") snapshot comes from a sandbox with no egress policy** in 1.0.1, unless the preview feature `GoldenEgressPolicy` is on. A `/readyz` that needs
  the gateways never answers there, so a `service` has these snapshots [turned off](../../../docs/CONTROLLER.md#sandboxes-of-a-service).
- **An atespace's name mustn't be used twice,** so it has part of the Org's uid. Take it from `status.scopes.sandboxes`.
- **The credential provider reads its namespace policy only when it starts** (1.0.1). Restart it after a change, and expect token requests to fail meanwhile.
- **Taking away an EgressProfile is the controller's work,** on each running sandbox: no gateway sees that traffic. Not checked: whether a new policy closes connections that are open.
- **Egress rules have no path.** A credential is added to every request to that host that carries the header.
- **A sandbox has the name of its template,** `<agent>--v<n>-<hash>`. Which one serves is in `status.revisions.current.template`: don't derive it.
- **A template can't be changed,** and has no labels. Make another, under another name.
- There's no watch: list the actors of an atespace.
- **The router wakes a suspended sandbox for any request,** `/healthz` too, and starts one that was never started. It goes on with a start after the caller has left.
- **It accepts a `CONNECT` tunnel before it looks for the sandbox,** so an open tunnel proves nothing. It ends a tunnel after 5 minutes without a byte, and no flag changes that.
- **Its certificate comes from the signer `servicedns`,** and a client's from `podidentity`. Each has a trust bundle of its own, and lives for 24 hours at most. These three were read in the code of 1.0.1 and not run: [what `agent-proxy` does about them](../../../docs/AGENT-PROXY.md#choosing-a-sandbox).
- **Everything an agent prints goes to its worker pod's log, unchanged.** Substrate hides nothing in it.
- **A sandbox that dies is reported** (`CRASHED`, with a reason), by the gVisor worker too. The observability guide of 1.0.1 and 1.1.0 still says that it isn't: the code is right.
- **An agent's process that exits or hangs isn't,** while its sandbox stays up. 1.1.0 logs an exit (`Actor container exited`) and leaves the state at `RUNNING`.
- **The egress gateway can prove which sandbox calls** (`actorJwt` in an egress policy): [the identity broker](../../../docs/IDENTITY-BROKER.md) relies on it. It replaces a header only if the request has it, and its token is kept by the sandbox's name, so the uid in it can be old.
- **It trusts only public certificate authorities** when it connects with `https` (1.0.1). 1.1 can trust a private one.
- **CPU and memory of each sandbox aren't in `ateapi`.** The workers send a record a minute (`ate.actor.usage_sampled`), best effort, to the logs or over OTLP. [What can be seen, and by whom](../../../docs/ARCHITECTURE.md#seeing-what-an-agent-does).
- Substrate's authorization is for a whole atespace. The code service must itself keep to actors named `code--c-…`.
- gVisor only. MicroVMs need `/dev/kvm`, which the platform doesn't offer.
- It needs Kubernetes 1.37 and a worker kernel of 6.8 or newer. LKE Enterprise is too old today.
- The two files may add to each other but not disagree: loading fails on a different title, `url` or keys, or the same setting twice.
- Agents need no provider for it: without `use.sandboxes`, it's `substrate`. Generated code does: name a provider with this driver in `use.code`.

## Not built or checked

- Designed against **1.0.1 exactly**, read in its docs and code and not run by the layer. [What the layer uses](../../../docs/COMPATIBILITY.md#the-substrate-features-the-layer-uses) is the list to compare with each new release.
- **1.1** changes egress and the form of `credentialUri`: [what to check](../../../docs/COMPATIBILITY.md#substrate-11) before moving.
- The code service and its image aren't built. The 15-minute limit is our choice, not Substrate's, and the time to start from a snapshot isn't measured.
