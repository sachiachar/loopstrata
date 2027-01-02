<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The controller with a real Langfuse

This runs the controller's loops with [the driver for Langfuse](../../src/controller/drivers/traces/langfuse/langfuse.go) against a real Langfuse. Langfuse runs in containers on your computer, or in [the throwaway test cluster](../cluster/README.md).

| Real | Stand-in |
|---|---|
| Langfuse 4.101.0 without a licence, with its stores | The identity provider |
| The API server, with the admission policies and the controller's own rights | The gateways |
| The controller's loops and the driver | The sandboxes |

You need Go and `KUBEBUILDER_ASSETS` ([what that is](../../src/controller/README.md#run-the-tests)). The API server and the controller always run on your computer. For Langfuse, choose one:

| Where Langfuse runs | You also need | Run |
|---|---|---|
| Containers on your computer | Docker with Compose, and about 4 GB of disk for the images | `tests/langfuse/run.sh` |
| A namespace of the test cluster | A cluster that [up.sh](../cluster/up.sh) made, and `kubectl` in its version. The script uses the kubeconfig that up.sh keeps, never `KUBECONFIG` | `tests/langfuse/run.sh --cluster` |

If port 13000 or 13001 is taken, set another one, such as `PORT=13100`. The next port is for the gateway.

[run.sh](run.sh) opens `127.0.0.1` only, with passwords made for this run. In the cluster, [cluster.yaml](cluster.yaml) has the same containers as [compose.yml](compose.yml), without volumes, and a `kubectl port-forward` stands in for the port. run.sh then starts [the test](../../src/controller/drivers/traces/langfuse/try/try_test.go). The test makes an Org first, and then starts Langfuse with the Org's uid in the project's id. It makes the keys as a person does, with the calls of Langfuse's pages. [control.sh](control.sh) starts and stops Langfuse for the test. An https server in the test stands in front of Langfuse. At the end, the script removes the containers and their data, or the namespace. It leaves the images. It doesn't delete the cluster: [destroy.sh](../cluster/destroy.sh) does. Without the script, `go test` skips this test.

## Results

**It passed on 22 Dec 2026, with `run.sh --cluster`,** in 4 to 7 minutes. Langfuse 4.101.0 ran in a namespace of the test cluster: LKE 1.37, one node. Of three runs, two passed. In the other, the test looked for the Org's Secret too early, before the controller put the right key back. The test now waits for it, and the third run passed. The run on this computer, with Docker, hasn't passed: on 21 Dec 2026 it stopped before its first check, because the disk was full.

| Tried | The controller's answer |
|---|---|
| The Org's project, with an `Application` key | `TracesReady`, and the Secret `traces`. With it, a trace goes in. It can't read the trace back: 403. A key with all rights reads it 2 seconds later |
| A key with all rights, then a `Viewer` key | `KeyCanRead`, and no Secret. `TracesReady` again with the `Application` key |
| An `Application` key of another project | `NotOurs`, and no Secret. The message names the id that the project needs |
| A wrong secret key | The Platform's `Reachable` is `False`, with `Refused` |
| A Secret that names another host | `ConfigValid` is `False`, with `HostNotAllowed`. Nothing goes to Langfuse |
| A second Org: Langfuse starts again with its id | Langfuse adds that project, without a licence. Each Org has its own project and key |
| The two Orgs, each with the other's key | `NotOurs` for both, and neither has a Secret |
| Langfuse stopped, then started | `NoAnswer`, and the Secret and the project's id stay. Then `TracesReady` |
| The Org without a trace store | `TracesReady`, and the Secret and the project's id go |

In that run, the trace store was a provider of the Platform. Since [#343](https://github.com/sachiachar/loopstrata/issues/343) it's in the Org's `traces`.

**It passed again on 30 Dec 2026, with `run.sh --cluster`,** in 9 minutes, on LKE 1.37.1. A wrong key and a Secret for another host now show in the Org's `TracesReady`. All else in the table was as before. New in this run is [the script](../../src/controller/drivers/traces/langfuse/new-key.sh) of [#344](https://github.com/sachiachar/loopstrata/issues/344), with agentgateway 1.8.1 in front of Langfuse ([gateway.yaml](gateway.yaml)):

| Tried | The result |
|---|---|
| The script makes a key for a new Org, and Langfuse starts with it | Langfuse makes the project and the key. `TracesReady`, and the Secret `traces`. Nobody made a key by hand |
| With that key, a trace at the gateway | It goes in. The project then has that trace and nothing of the driver's own tries |
| With that key, a read at the gateway | 404. At Langfuse itself, the same key reads the trace |
| The gateway lets everything through | `KeyCanRead` after about a minute, and no Secret. The message names each call that got through. `TracesReady` again once the gateway is closed |
| The gateway has no route | `Refused` after about a minute, and no Secret. `TracesReady` again with the route |
| The script makes another key, and Langfuse starts again with it | The Org gets the new key. The one before still works in Langfuse |

**This run found a hole.** Langfuse refuses calls to its MCP address itself, with 403, if the `Host` header isn't its own public name. The driver took that for the gateway's refusal. It now knows Langfuse's refusal by its form. The test checks that each of the driver's tries gets through an open gateway.

**The first try on that day failed** before it reached Langfuse: a stand-in in the test had no driver for sandboxes any more, since the driver contract had changed.

**These runs had two addresses,** one for agents and one for the driver's checks. Since [#398](https://github.com/sachiachar/loopstrata/issues/398) there's one, and the gateway also lets `GET /api/public/projects` through. The test has changed with it, and `run.sh` hasn't run again. [Another run](#one-address-on-2-january-2027) tried the one address.

agentgateway ran by itself here, with a file as its configuration.

Not tried: Langfuse's Helm chart. The test's own https server stands in for the certificates.

What Langfuse itself does was tried by hand on 21 Dec 2026, with the same version and without the controller. The driver's own tests use a stand-in that answers as Langfuse did then:

| Tried | Result |
|---|---|
| A project with the id `<org>-<uid>` | Langfuse keeps the id, also when its containers are made again |
| A key with the permissions `Application` | It sends a trace. A key with all rights reads that trace 1 to 2 seconds later |
| The `Application` key reads observations, metrics, sessions and scores | 403. The older addresses answer 404 to every key by default, and 403 to this key if they're turned on |
| The `Application` key reads through Langfuse's MCP endpoint | "Access denied" |
| The `Application` key adds a score to a trace that it didn't send | Langfuse takes it |
| A project made by API, without a licence | 403, "not available on your current plan" |

### One address, on 2 January 2027

This was by hand, and not with `run.sh`. An installation on a real cluster got the controller of commit d1c1848, for [#398](https://github.com/sachiachar/loopstrata/issues/398). One Org there has a key that [the script](../../src/controller/drivers/traces/langfuse/new-key.sh) made. Langfuse was 4.107.0. In front of it was agentgateway 1.8.1, with a Gateway and an HTTPRoute [as in the skill](../../.claude/skills/driver-langfuse/SKILL.md#with-the-script). The controller had no way to Langfuse itself.

| Tried | The result |
|---|---|
| The Org names one address | `TracesReady`, and the Secret `traces` |
| An agent with a real model answers one question | 200. Langfuse has one new trace, with the call to the model |
| With the key, whose project it is, at the gateway | 200. It shows the project's id, name and `metadata`, and the organization's id and name |
| With the key, at the gateway: two kinds of read, a path with dots, another name in `Host`, and the older way to write | 404 for each |
| The new controller, while the Org still had `checkUrl` | `ConfigInvalid`, "unknown field", and no Secret. This lasted 85 s, until the Org changed too |

**Not tried in this run:** a gateway that somebody opens, and a question while the Org had no key.
