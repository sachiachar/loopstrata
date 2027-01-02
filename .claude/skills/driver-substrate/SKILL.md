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

**What's built,** in Go: [substrate.go](../../../src/controller/drivers/sandboxes/substrate/substrate.go) keeps an Org's atespace, and [secrets.go](../../../src/controller/drivers/sandboxes/substrate/secrets.go) keeps
the credential provider's list and restarts the provider. [sandboxes.go](../../../src/controller/drivers/sandboxes/substrate/sandboxes.go) keeps templates, sandboxes and their egress policies. The Agent's loop calls it, and the two [ran together](../../../tests/two-customers/README.md#results). Try a change on a cluster with [driver.sh](../../../tests/cluster/driver.sh).

## Watch out for

- **The provider doesn't say which list it has read.** Its page `/statusz` does, but only on the pod's own loopback. So the driver works it out from marks on the ConfigMap and on the provider's pods. After another's change it trusts none of them, and restarts.
- **The provider refuses to start with a list that has one bad entry,** such as an unknown field, no `atespace` or a bad label. A new pod doesn't start then. The old one goes on with the old list until it ends, and after that no Org gets a credential. The driver refuses such a list too, and leaves it as it is.
- **Its ClusterRole reads every Secret in the cluster.** So whoever may change its Deployment or its list has that right in effect. Substrate's own manifest says that production should give it less. We haven't tried that.
- **`api.ate-system.svc` has no address of its own,** so its name gives every replica. A replica whose node dies closes nothing: the driver drops a connection after one call without an answer.
- **The controller shows its pod certificate,** and is `spiffe://cluster.local/ns/loopstrata-system/sa/controller` there. Its namespace needs the label `ate.dev/api-access: "true"`, or Substrate's network policy stops its calls.

- **Suspend with `DURABILITY_MODE_SYNCHRONOUS`.** Otherwise a sandbox can be reported as suspended before its snapshot is stored safely.
- **A `CRASHED` actor won't resume** until it has been reverted to its last snapshot. What came after that is lost: say so, and don't repeat the call.
- **A template's warm ("golden") snapshot comes from a sandbox with no egress policy**, unless the preview feature `GoldenEgressPolicy` is on. A `/readyz` that needs
  the gateways never answers there, so a `service` has these snapshots [turned off](../../../docs/CONTROLLER.md#sandboxes-of-a-service).
- **`ResumeActor` returns only when the wake-up probe has answered.** If its caller leaves, the worker stops the start. The loop's calls are short, so the driver makes this call apart from them, on a connection of its own. After a restart, the same call goes on with a sandbox that's `RESUMING`.
- **A start that fails gives `Internal`,** and the sandbox is `CRASHED`. So does a program that ends at once: Substrate finds that out only when the probe's time is over. Without room for it, the call gives `ResourceExhausted` at once. One that's larger than each worker gives `FailedPrecondition` since 1.1.0. A sandbox that crashed can give that code too, so the driver looks at its state.
- **A failed start shows as `CRASHED` before the driver has said why,** because `ResumeActor` runs apart. On a cluster, on 2 January 2027, the loop deleted such a sandbox at once. The driver then forgot the reason, and the loop tried again every 4 to 5 seconds. Now the loop asks `Start` for the reason first. This fix ran with a stand-in only, not yet with Substrate.
- **After a start that was cut off, the first `DeleteActor` can fail** with `Internal`, since `runsc delete` ends with 128. The sandbox stays `DELETING`. A second call about a second later worked each time. So the driver says `TryAgain`. That was 1.0.1. With 1.1.0, the first call worked in all six tries.
- **Substrate changes a header only if the request has it,** and adds none. Agents send `Authorization: Bearer none`.
- **`DeleteAtespace` refuses an atespace that isn't empty,** with `FAILED_PRECONDITION`: actors, templates, tags and volumes count. So the caller removes the sandboxes and the templates first. `RemoveSpace` then takes the Org's entry off the credential provider's list, and doesn't restart the provider. It ran with Substrate 1.1.0 [on 2 Jan 2027](../../../tests/cluster/README.md#deleting-an-agent-and-an-org).
- **An atespace's name mustn't be used twice,** so it has part of the Org's uid. Take it from `status.scopes.sandboxes`.
- **The credential provider reads its namespace policy again when the file changes,** since 1.1.0. The kubelet can take a minute to bring a change. The driver still restarts the provider, since that's how it knows which list is in force. Token requests can fail meanwhile. On LKE the new pod was ready after 3 to 6 seconds.
- **A list that can't be read doesn't stop a provider that runs** (1.1.0). It goes on with the list before it, and `/statusz` shows the error. A right that's taken away with such a list stays.
- **Taking away an EgressProfile is the controller's work,** on each running sandbox: no gateway sees that traffic.
- **A new egress policy stops new calls, and leaves open ones.** In the one try on a cluster, the first new call was refused. The result doesn't show which part refused it: the lookup of the name or the gateway. Two open streams went on to their normal end. So [the controller replaces the sandboxes](../../../docs/CONTROLLER.md#connections-that-stay-open).
  A suspend closes a sandbox's connections first (`tunnel.Deactivate`, in the gVisor worker's checkpoint). [The guide of 1.1.0](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/guides/egress-traffic.md#websocket) says so too, for WebSockets. On a cluster, the last byte came 0.6 s after the call, in one try with 1.1.0. The controller relies on it when a right was taken away: `Stop` in sandboxes.go. [suspend.sh](../../../tests/cluster/suspend.sh) tries it: run it with each new release.
- **The egress gateway can use an old policy for up to 14 seconds.** That holds for a new sandbox under the same name too. It keeps a policy for 10 seconds (`--egress-policy-cache-ttl`) by atespace and name, and a fetch can take 4.
  The DNS relay keeps its own copy for 5 seconds. Read in the code of 1.1.0 (`policycache.go`, `egresspolicy.go`). On a cluster, a sandbox that was suspended and started again used the old policy for 0.7 to 6.9 s, in five tries. Substrate's guide says never to use a sandbox's name twice, for this reason. So [the controller waits 15 seconds](../../../docs/CONTROLLER.md#the-old-policy-lasts-a-little-longer) before it starts one again.
- **`kubectl ate get egress-policy` ends with 0 when the sandbox has none,** and says so in words only. So look for `rules` in its JSON. A sandbox without a policy can look up no name, which looks like a fault of DNS.
- **The credential provider reuses a Secret for 10 seconds** (`--secret-cache-ttl`), read in the code of 1.1.0. On a cluster, a new value was in use 14 seconds after its Secret was made again, with the controller's part in that time. So a changed value needs no new rule. A key that was just added to a Secret can be missing for that long, and the call then fails. The controller keeps [the keys of EgressProfiles](../../../docs/CONTROLLER.md#the-key-of-an-egressprofile) in one Secret for each Org.
- **Egress rules have no path.** A credential is added to every request to that host that carries the header.
- **A sandbox has the name of its template,** `<agent>--v<n>-<hash>`. Which one serves is in `status.revisions.current.template`: don't derive it.
- **A template can't be changed,** and has no labels. Make another, under another name.
- There's no watch: list the actors of an atespace.
- **The router wakes a suspended sandbox for any request,** `/healthz` too, and starts one that was never started. On a cluster, `/healthz` got a 200 from a suspended sandbox, which then ran. It goes on with a start after the caller has left. On a cluster that woke a sandbox 19 seconds later, after it had been suspended: a replica of `ateapi` had stood still meanwhile.
- **With its telemetry on, the router writes `traceparent` again and turns sampling off** in most requests, since it samples 1 in 100. On a cluster, all 20 requests reached the agent with the flag `00`. With the header `x-client-trace-id` too, all 20 kept `01`. So `agent-proxy` sends that header.
- **It accepts a `CONNECT` tunnel before it looks for the sandbox,** so an open tunnel proves nothing. It ends a tunnel after 5 minutes without a byte, and no flag changes that. On a cluster, a silent request ended after 301 seconds, also with `--route-timeout=10m`.
- **The router ends a request after 5 minutes,** the default of `--route-timeout`. It counts the whole request, and not its silence. On a cluster we ran into it at 300 seconds. Envoy's log then has the flag `UT`.
- **A new router cuts long requests.** On a cluster this came 34 to 43 seconds after the replacement began, also with a longer `--drain-timeout`.
- **An agent may listen on another port than 80.** `CONNECT` through the router reached one on 8080, also when it was suspended. Port 80 of that sandbox gave 503.
- **The router lets in only the accounts on `--ingress-allowed-spiffe-ids`,** from any namespace. On a cluster it refused all others with a TLS alert. An account on that list reaches every sandbox of every Org.
- **A request whose worker dies can stay open without an error.** On a cluster it did so for 5 minutes, until the client gave up. The router didn't send it again, not even with `x-envoy-retry-on`. A new request to that sandbox gets 503, after some seconds at most.
- **Its certificate comes from the signer `servicedns`,** and a client's from `podidentity`. Each has a trust bundle of its own, and lives for 24 hours at most. This was read in the code and not run: [what `agent-proxy` does about them](../../../docs/AGENT-PROXY.md#choosing-a-sandbox).
- **Everything an agent prints goes to its worker pod's log, unchanged.** Substrate hides nothing in it.
- **A sandbox that dies is reported** (`CRASHED`, with a reason), by the gVisor worker too. The observability guide of 1.1.0 still says that it isn't: the code is right.
- **An agent's process that exits or hangs isn't,** while its sandbox stays up. 1.1.0 logs an exit (`Actor container exited`) and leaves the state at `RUNNING`. `agent-proxy` notices it, and the controller makes the sandbox again: on a cluster the agent answered after 55 s.
- **In a sandbox, only names in its egress policy can be looked up.** The DNS relay answers `NXDOMAIN` for all others, and `broker.ns.svc` is looked up as `broker.ns.svc.cluster.local`. So a rule for a host in the cluster
  needs both names. Read in the code of 1.1.0 (`internal/atunnel/dns`). With both names it worked on a cluster. With one, it wasn't tried.
- **`ate-setup` knows two issuers of service accounts' tokens,** `https://kubernetes.default.svc`, with or without `.cluster.local`. With another one that only the cluster can reach, the install succeeds and `kubectl ate` should be refused. Then write the ConfigMap
  `ate-api-authentication` first, with the authority and the token file. [install.sh](../../../tests/cluster/install.sh) does.
- **The egress gateway can prove which sandbox calls** (`actorJwt` in an egress policy): [the identity broker](../../../docs/IDENTITY-BROKER.md) relies on it. It replaces a header only if the request has it, and its token is kept by the sandbox's name, so the uid in it can be old. On a cluster, no sandbox could pass as another one in 19 checks.
- **It trusts only public certificate authorities** when it connects with `https`, unless `--egress-upstream-ca-bundle-configmap` is set (1.1.0). That list replaces the public ones, for every host and every Org. Whoever has a key of an authority on it can pass as any host.
- **A reader that stands still loses more than its own request** (1.1.0). If the router takes nothing for 10 seconds, the sandbox's tunnel end closes that connection, with every tunnel on it. Read in the guide about time limits, not run.
- **WebSockets pass the egress gateway since 1.1.0,** over HTTP/1.1. The policy is checked at the start only. So a new policy leaves an open one open, as any connection.
- **CPU and memory of each sandbox aren't in `ateapi`.** The workers send a record a minute (`ate.actor.usage_sampled`), best effort, to the logs or over OTLP. On a cluster they arrived at an OpenTelemetry collector. Don't look for them in that collector's log afterwards: it's so long that Kubernetes cuts it. Follow it instead. [What can be seen, and by whom](../../../docs/ARCHITECTURE.md#seeing-what-an-agent-does).
- **Its installer (`ate-setup`) has two profiles.** The default needs Google Cloud's storage and account. Only `--kind` keeps snapshots in the cluster. It stops unless `docker info` works. It also works on LKE 1.37.4.
  [tests/cluster](../../../tests/cluster/README.md) uses it. `--credential-provider` has no default: without it, the installer stops.
- Substrate's authorization is for a whole atespace. The code service must itself keep to actors named `code--c-…`.
- gVisor only. MicroVMs need `/dev/kvm`, which the platform doesn't offer.
- It needs Kubernetes 1.37 and a worker kernel of 6.7 or newer, or 6.6.23 and later. LKE 1.37.4 has 6.12.118, and runs it. LKE Enterprise is too old today.
- The two files may add to each other but not disagree: loading fails on a different title, `url` or keys, or the same setting twice.
- Agents need no provider for it: without `use.sandboxes`, it's `substrate`. Generated code does: name a provider with this driver in `use.code`.

## Not built or checked

- **The Agents' loop calls this driver.** The loop's own tests use a stand-in. The two ran together [for two Orgs](../../../tests/two-customers/README.md#results).
- Designed against **1.1.0 exactly**, read in its docs and code. Before 27 Dec 2026 it was 1.0.1, and most of what ran on a cluster ran with that. Some of it ran [on a throwaway cluster](../../../tests/cluster/README.md#results), with a test broker, and with the driver's part for an Org. [The whole controller used it](../../../tests/two-customers/README.md#results) for two Orgs on 25 Dec 2026. On 27 Dec 2026 a sandbox called a Service with a Secret's value added, through the list that the driver writes. [What the layer uses](../../../docs/COMPATIBILITY.md#the-substrate-features-the-layer-uses) is the list to compare with each new release.
- **Half of the starts there took about 0.5 s cold and 0.6 s warm.** The image was small, and the nodes had it already. The first start on a node also fetches the image and gVisor, which wasn't measured. The network worked after a warm start.
- **Never accept a gVisor older than `20261130.0`:** [why](../../../docs/COMPATIBILITY.md#the-gvisor-release). `kubectl get sandboxconfigs -o yaml` shows which releases a sandbox can start with. [install.sh](../../../tests/cluster/install.sh) checks it.
- **Its Go package asks for a pre-release of the Kubernetes libraries** (1.1.0), and controller-runtime 0.25 doesn't build with that. The `replace` lines in [go.mod](../../../src/controller/go.mod) keep the release.
- The code service and its image aren't built. The 15-minute limit is our choice, not Substrate's, and its own image's time to start isn't measured.
