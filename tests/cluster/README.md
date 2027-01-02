<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# A throwaway test cluster

These scripts make a Kubernetes cluster on Akamai Cloud in Singapore, and install Substrate 1.1.0 on it. They run [the identity broker's four tests](../../docs/IDENTITY-BROKER.md#test-first) and
the Substrate questions from [To try first](../../docs/CONTROLLER.md#to-try-first). Then they delete everything.

**Status: they ran on LKE on 17 Dec 2026,** from `up.sh` to `destroy.sh`, in about 50 minutes. Nothing was left at Linode. [The results](#results) are below. The encryption test hasn't run, and [What isn't checked](#what-isnt-checked) has the rest.

**It costs about USD 0.147 an hour, or 3.53 a day, until you run `destroy.sh`.** Nothing else stops the cost. Prices were read on 16 Dec 2026; `cost.sh` reads them again.

Never put real data, real tokens or real agents on this cluster. Its storage has a well-known password, and its registry has none.

```mermaid
flowchart LR
    token["token"] --> up["up.sh"]
    up --> tests["broker-tests.sh"] --> questions["questions.sh"] --> destroy["destroy.sh"] --> revoke["revoke<br/>the token"]
```

## What you need

- A Mac or Linux computer with `bash`, `curl` 7.76 or newer, `jq`, `perl`, `git`, `go` 1.27 and `kubectl`. Docker isn't needed.
- `kubectl` 1.36, 1.37 or 1.38. Kubernetes supports one minor version of difference from the cluster. The scripts take the first on `PATH` that fits. If none does, set `KUBECTL` to the path of one.
- About 2 GB of free disk space for Substrate's source and the builds.
- A Linode account that can pay for two more Linodes, and a token.

## The token

**1. Make it.** In [Cloud Manager](https://cloud.linode.com/profile/tokens), choose *Create a Personal Access Token*. Give it the shortest expiry on offer. Set every product to *No Access*, except these:

| Product | Access | Why |
|---|---|---|
| Kubernetes | Read/Write (`lke:read_write`) | Make the cluster, read its kubeconfig, delete it |
| Linodes | Read Only (`linodes:read_only`) | See if a node is left behind |
| Volumes | Read Only (`volumes:read_only`) | See if a volume is left behind |
| NodeBalancers | Read Only (`nodebalancers:read_only`) | See if one is left behind. The install makes none |

So the token can delete clusters, and nothing else. [The cluster deletes its own volumes](#delete-it-all).

**2. Give it to your terminal.** Type this line, press Enter, then paste the token and press Enter again. Nothing is shown, and the token isn't in the shell's history.

```sh
read -rs LINODE_TOKEN && export LINODE_TOKEN
```

**Never put the token in a chat, a file, a command or an issue.** If a coding agent must run the scripts, start it from the terminal where you typed the token.

The scripts send it to `api.linode.com` only. They don't print it or write it down, and no other program that they start gets it: only `curl` does, on its standard input.

**3. Revoke it in Cloud Manager** when `destroy.sh` has finished.

The kubeconfig is as powerful as the token, for this cluster. It's in a file of its own with mode 600, and never in `~/.kube/config`.

## The kernel

Substrate's image cache needs OverlayFS `lowerdir+`: Linux 6.7 or newer, or 6.6.23 and later. **LKE 1.37.4 had 6.12.118 on 17 Dec 2026, which is new enough.** LKE can change it.

`preflight.sh` checks it before anything is installed. If it says `FAIL` for the kernel, no test can run on this cluster:

1. Run `destroy.sh` at once. It has cost some cents.
2. Write the kernel down in [COMPATIBILITY.md](../../docs/COMPATIBILITY.md).
3. Use another cluster, whose nodes have a newer kernel. These scripts can't make one: follow [the steps by hand](../broker/README.md#on-a-cluster).

## Make the cluster

```sh
tests/cluster/up.sh
```

If a step fails, correct the cause and run it again. It goes on where it stopped, and doesn't make a second cluster.

**A cluster can't get lost.** `create.sh` writes its name to the disk before it asks Linode for it, and asks only once. If the answer is lost, the next run looks for that name at Linode. If the record is lost too,
`create.sh` and `destroy.sh` still find the cluster by its mark: its label is also a tag. Then `create.sh` makes nothing, and says which cluster there is.

`up.sh` does these steps, and each is also a script:

| Script | Does |
|---|---|
| `cost.sh` | Shows the price. It needs no token |
| `create.sh` | Makes the cluster and gets the kubeconfig. It stops if LKE doesn't offer Kubernetes 1.37 |
| `preflight.sh` | Checks the kernel (6.7 or newer, or 6.6.23 and later), the API groups, and what the nodes can allocate. It notes the network plugin and the issuer of tokens |
| `network-check.sh` | Tries whether a NetworkPolicy really stops a call |
| `install.sh` | Installs Substrate 1.1.0, or moves an older one to it. Then it asks it something with `kubectl-ate`, and stops if a sandbox could start with [a gVisor that's too old](../../docs/COMPATIBILITY.md#the-gvisor-release) |
| `image.sh` | Builds the test broker's image, and puts it in a registry inside the cluster |

You can set these before `up.sh`:

| Variable | Default | |
|---|---|---|
| `REGION` | `sg-sin-2` | `ap-south` is the other one in Singapore |
| `NODE_TYPE` | `g6-standard-4` | 4 shared CPUs, 8 GB |
| `NODES` | 2 | |
| `LOOPSTRATA_CLUSTER_DIR` | `~/.loopstrata-test-cluster` | The record, the kubeconfig, the programs and the results. It can't be in the repository or in a temporary folder |
| `KUBECTL` | the first on `PATH` that fits | Set it for every script |
| `CONTROLLER` | — | `1` for [the driver's test](#the-driver). Set it at every run of `up.sh`: without it, `install.sh` takes the credential provider away |
| `SUBSTRATE_DIR` | — | Substrate's source, if you have it. It must be 1.1.0: this isn't checked |

## Run the tests

```sh
tests/cluster/broker-tests.sh           # proof, streams, load: about 15 minutes
tests/cluster/questions.sh              # cold, warm, healthz, policy, usage, port: about 18 minutes
tests/cluster/proxy-questions.sh        # identity, once, dead, late, replaced, silence, longer: about 45 minutes
tests/cluster/sandboxes.sh              # agent-proxy's own code: about 5 minutes. It needs ENVTEST, see below
tests/cluster/suspend.sh                # open, old: what a suspend ends, about 4 minutes
```

### The driver

```sh
CONTROLLER=1 tests/cluster/up.sh        # with the credential provider, and the controller as an owner at Substrate
tests/cluster/driver.sh                 # about 4 minutes
```

`driver.sh` runs [the controller's driver for Substrate](../../src/controller/drivers/sandboxes/substrate/substrate.go) in a pod, with the controller's account, certificate, rights and admission policies. It also starts sandboxes, with a test agent in them. For that it makes a WorkerPool with one worker, and an Org's namespace, and removes both afterwards. The namespace `loopstrata-system` stays. Then it asks the credential provider what it has loaded.

**It passed on 17 Dec 2026,** on LKE with Kubernetes 1.37.1, kernel 6.12.118 and Substrate 1.0.1:
- Two Orgs got their atespaces. After 66 seconds the driver said that both may read their Secrets, with one restart of the provider. A minute of that is our own wait.
- The provider had loaded exactly the driver's entries, with the label.
- Substrate refused an account that isn't an owner. The admission policy refused another image for the provider.

On another cluster of the same kind, earlier that day, the whole controller ran from [deployment.yaml](../../src/controller/deployment.yaml), by hand. Both replicas got ready and one got the Lease. It made an Org's namespace, and said which drivers are missing. The driver changed a little after that.

**It passed again on 27 Dec 2026,** on LKE with Kubernetes 1.37.1 and Substrate 1.0.1, now with sandboxes:

| Tried | Result |
|---|---|
| A sandbox that may reach three hosts | It started after 6 to 9 seconds. The node had to fetch the image first. Before it said that it's ready, it had called all three. Two Services got what the gateway adds: the proof of the sandbox, and a Secret's value. The third was a public site over `https` |
| The same sandbox calls two other hosts | No answer from either |
| An agent that needs 25 seconds | It started. The calls of the driver were shorter |
| An agent that never answers, and one that ends at once | `StartFailed`. Each took as long as its probe may take. Then it was removed |
| A start that's cut off after 3 seconds, four times | `StartFailed`, or removed while it started. Substrate failed the first delete each time, and did the second one, about a second later |
| A sandbox that fits on no worker | The driver says at once that there's no room |

**It passed again later that day with Substrate 1.1.0,** after an update of the same cluster from 1.0.1. No sandbox and no WorkerPool of ours was there during the update. These results differ:

| Tried | Result with 1.1.0 |
|---|---|
| A sandbox that may reach three hosts | It started after 20 seconds in the first run, and after 7 in the second |
| A start that's cut off after 3 seconds, three times in each run | Substrate did the first delete each time |
| A sandbox that fits on no worker | Substrate gives another code, `FailedPrecondition`. In the first run, the driver blamed the agent's image. We corrected that, and the second run passed |

The try also changes the policy of a running sandbox. It looks only at the answer of Substrate's API, and not at whether the sandbox loses the host.

Not tried: a crash of a running sandbox, a start that a second controller goes on with, a provider on a node that dies, and an update of Substrate while sandboxes run.

### All the others

The times are estimates from the tests' own waits. Give names to run only some, such as `questions.sh cold`. Each run writes a file in `~/.loopstrata-test-cluster/results`, with the versions.

| Test | Passes if |
|---|---|
| `proof` | Both sandboxes end with `PASSED`, and all 19 checks ran |
| `streams` | Both streams end after 4 minutes of silence. Only the test's own upstream is behind the broker. [The real gateways](../broker/README.md#through-the-real-gateways) are a step by hand |
| `load` | Both sandboxes end with `PASSED`, with 1,000 streams each, while the script stops one replica. Exactly one replica must lose streams. `BROKER_STOP` says how, see below |
| `encryption` | Both sandboxes end with `PASSED` over `https`. It needs [a name and a certificate](#the-encryption) |

`BROKER_STOP` is for `load`. The two ways [gave different results](#results), so run both:

| `BROKER_STOP` | Plays |
|---|---|
| `crash`, the default | A replica that dies suddenly: its pod is deleted without a grace period |
| `replace` | A replica that ends in order, as in an upgrade: its pod is deleted as usual |

```sh
BROKER_STOP=replace tests/cluster/broker-tests.sh load
```

A question has an answer, and neither answer is an error. `NO ANSWER` means that what was seen proves nothing, such as a connection that broke. Then the script fails: run that question again.

| Question | How it's tried | What the answer changes |
|---|---|---|
| `cold` | Five new sandboxes start without a snapshot. `RUNS` changes the number | Minutes: going back is too slow for an emergency |
| `warm` | The same from Substrate's warm snapshot, made without a network. Then one must reach the broker under its own name | No: agents go on starting cold |
| `healthz` | One `/healthz` to a suspended sandbox, through the router | It wakes: `agent-proxy` must not ask sleeping sandboxes |
| `policy` | Two silent streams must last 90 seconds. Then two more are open while a new policy removes their host | They stay open: [replace the sandboxes](../../docs/CONTROLLER.md#connections-that-stay-open) when a profile is taken away |
| `usage` | Counts the usage records that a worker writes, and those that reach the collector. The changes of state must arrive too. The installer's `--kind` profile sends both, and its base settings send neither | None arrive: ARCHITECTURE.md says what can't be seen |
| `port` | An agent listens on 8080 only. One `/healthz` goes to 8080 and one to 80, through the router. Then one goes to 8080 while the sandbox is suspended | No: every agent must listen on port 80 |

`proxy-questions.sh` has the questions of [`agent-proxy`](../../docs/AGENT-PROXY.md#to-try-first). It changes the flags of Substrate's router, and sets them back at its end. So it stops at once on a cluster with a real `agent-proxy`:

| Question | How it's tried |
|---|---|
| `identity` | A pod asks through the router with a certificate of its own namespace: before its account is on the router's list, and after. A second account never gets on it |
| `once` | A message is under way for 60 seconds. Its worker is killed, and the sandbox starts again. The arrivals are counted outside the sandbox. Then once more, with the headers that make Envoy repeat a request |
| `dead` | `/healthz` is asked five times a second, in one tunnel and in new ones, while the worker is killed. Then while the agent's process ends |
| `late` | Both replicas of `ateapi` are stopped with `SIGSTOP`, and a `/healthz` is closed. One goes on, and suspends the sandbox. Then the other goes on. It needs a privileged pod on each node |
| `replaced` | Answers come after 20, 60 and 180 seconds, while the router is replaced. Then again with a longer `--drain-timeout` |
| `silence`, `longer` | Replies come after 4 minutes 50 and after 6 minutes of silence. `longer` sets `--route-timeout` to 10 minutes |

`suspend.sh` has two questions for [the controller](../../docs/CONTROLLER.md#connections-that-stay-open). Its agent is [the one of two-customers](../two-customers/agent/main.go). A Service outside the sandbox writes down when each byte came:

| Question | How it's tried |
|---|---|
| `open` | A sandbox has a connection open, and makes new ones all the time. It's suspended, and starts again |
| `old` | A host leaves the policy of a suspended sandbox, which starts again at once. Five times: `TRIES` changes the number |

The questions of `proxy-questions.sh` take long, so don't let the computer sleep meanwhile: a script that stops halfway leaves a wrong time behind.

To use the cluster by hand, with `kubectl ate` too:

```sh
export KUBECONFIG=~/.loopstrata-test-cluster/kubeconfig PATH=~/.loopstrata-test-cluster/bin:$PATH
```

### The encryption

Substrate trusts public certificate authorities only, unless a setting names others. So you need a name in a domain of yours.

1. Choose a name, such as `broker.example.net`. Get a public certificate for it, with a DNS challenge.
2. Set `BROKER_NAME`, `BROKER_CERT` and `BROKER_CERT_KEY`. The last two are files.
3. Run `broker-tests.sh encryption`. The first time, it stops and says which address the name must lead to.
4. Make a DNS record of type A with that address. Then run it again.

The certificate's key goes into a Secret on the cluster. Use a certificate for this test only, and revoke it afterwards.

## Delete it all

```sh
tests/cluster/destroy.sh
```

It does this, in this order:

1. It checks that the cluster is ours: its id, its label with the random end, and its tag are the recorded ones.
2. Inside the cluster, it deletes each namespace that has a volume claim or a load balancer. Kubernetes then deletes the volumes and NodeBalancers at Linode.
3. It waits until Linode lists none of them. **If one stays, the cluster stays too, and goes on costing money.** Only the cluster can delete them for you.
4. It deletes the cluster, and waits until its Linodes are gone.
5. It lists once more what is left of ours. If there's anything, it names it, fails and keeps the record.

It says "Nothing of … is left" only if the same run saw the cluster go, and Linode's lists then show nothing. Otherwise it says what this token's lists show. These things count as ours:

| What | If |
|---|---|
| Linodes | They belong to the cluster's id, or did when a script looked before |
| NodeBalancers | They belong to the cluster's id, or did when the script looked before |
| Volumes | They have the cluster's name as a tag, or are attached to its Linodes, or were seen so before |

A volume named `pvc…` that was made in the same region after the cluster may be ours too. The script says `PERHAPS NOT OURS`, with its label and tags. **Look whose it is before you delete it.** If it isn't from this cluster, run `destroy.sh --not-ours=<id>`.
The script never deletes a volume itself.

If it stops, it says why. These are the cases that need you:

| It says | Do |
|---|---|
| `IT MAY STILL APPEAR` | Linode gave no clear answer when the cluster was made. Run it again in an hour. If Cloud Manager doesn't show the name then, run `destroy.sh --anyway`. Within the hour it refuses that |
| `these don't go` | Run it again. If that doesn't help, run `destroy.sh --anyway`. It deletes the cluster, and names the volumes. Delete yours in Cloud Manager, then run it again |
| `PERHAPS NOT OURS` | Look whose volume it is. If it isn't from this cluster, add `--not-ours=<id>` |
| `Is the token of another account?` | It also says this if it was cut off before it saw the cluster go. Look for the name in Cloud Manager. If the cluster is gone, run `destroy.sh --anyway` |
| `no cluster is recorded` | It names the clusters of these scripts at Linode. Run `destroy.sh <name>` if one is yours |
| `several clusters with our name` | Delete all but one in Cloud Manager, then run it again |

The name has a random end, such as `throwaway-20261216-1205-3f9a2c`, with the time in UTC. When all is gone, the record stays as `<name>.gone.json`.

## Results

Write down each run here.

| Date | Kubernetes, kernel, nodes | Proof | Streams | Load | Encryption |
|---|---|---|---|---|---|
| 17 Dec 2026 | 1.37.4; 6.12.118, containerd 2.4.2; 2 `g6-standard-4` in `sg-sin-2`. Substrate 1.0.1 with Envoy | **Passed,** 19 of 19 checks | **Passed,** 4 of 4, with 4 minutes of silence | **Passed,** once with `crash` and once with `replace` | Not run |
| 27 Dec 2026 | The same, with Substrate 1.1.0 and gVisor `20261207.3` | **Passed,** 19 of 19 checks | **Passed,** 4 of 4, with 4 minutes of silence | **Passed,** once with `crash` and once with `replace` | Not run |

| Date | Cold start | Warm start without a network | `/healthz` wakes a sandbox | A new policy closes connections | Usage records arrive | Another port than 80 |
|---|---|---|---|---|---|---|
| 17 Dec 2026 | Half within 0.52 s | Works. Half within 0.58 s | Yes | **No** | Yes | Works |
| 27 Dec 2026, with 1.1.0 | Half within 0.54 s | Works. Half within 0.54 s | Yes | **No** | Yes | Works |

**The load on 17 Dec 2026,** with 1,000 streams for each of two sandboxes, at two replicas of the broker:

| | `crash`, sandbox 1 | `crash`, sandbox 2 | `replace`, sandbox 1 | `replace`, sandbox 2 |
|---|---|---|---|---|
| Half of the short calls, without the broker | 2.46 ms | 2.00 ms | 2.50 ms | 1.98 ms |
| The same, through the broker | 3.18 ms | 2.64 ms | 3.28 ms | 2.62 ms |
| So half gain | 0.72 ms | 0.64 ms | 0.78 ms | 0.64 ms |
| New calls that failed after the stop | 0 of 1,046 | 1 of 1,061 | 0 of 1,060 | 0 of 1,063 |
| Streams at the replica that stopped | 491, all **hung without an error** | 491, the same | 245, all failed at once | 247, the same |
| Streams at the other one | 509, all came to their end | 509, the same | 755, the same | 753, the same |

The streams that hung did so for more than 3 minutes, until the test closed them. [What that means](../../docs/IDENTITY-BROKER.md#when-a-replica-ends) for agents.

**On 27 Dec 2026, with Substrate 1.1.0,** the load gave nearly the same:
- Half of the short calls gained 0.68 to 0.75 ms.
- After the stop, 4 of 4,308 new calls failed.
- With `crash`, the 991 streams at the replica that stopped hung without an error. With `replace`, its 1,016 streams failed at once. The other replica lost none.
- The first run with `replace` and the first run of the questions don't count. They were started from a Mac that went to sleep.

**The questions,** as answered on 17 Dec 2026:
- **Starts.** Five of each, from 0.47 to 0.78 s cold and from 0.47 to 0.91 s warm. The command itself takes 0.36 to 0.38 s of that. The test image is small. The first start on each node also fetches the image and gVisor, and these nodes had done that before.
- **`/healthz`** got a 200 from a suspended sandbox, which then ran.
- **The policy.** The first new call after it was refused, in the one try that we made. The result doesn't show how soon, or which part refused it: the lookup of the name or the gateway. The script now writes both down. On 27 Dec 2026, the lookup of the name refused it, within 2 seconds. Both open streams came to their normal end, 90 seconds after they began.
- **Usage.** The worker wrote 12 records, and 3 arrived while the test listened, with 2 changes of state. An earlier run found none, because Kubernetes had cut the collector's log. The script now follows that log.
- **The port.** 8080 gave 200 and 80 gave 503. A request to 8080 woke the sandbox. This ran as a script of its own: `questions.sh port` does the same, and gave the same answers on 27 Dec 2026.
- **The router** ended a request of an earlier load test at 300 seconds, its default `--route-timeout`. The tests now end sooner.

After this run, the scripts and the test's agent got stricter: they count the checks that ran, and limit how long a stream may take to open. These changes ran on one computer only.

Not tried:
- a request of more than 5 minutes that isn't silent;

[What `agent-proxy` asked next](#agent-proxys-questions) was tried on 25 Dec 2026.

### agent-proxy's questions

`proxy-questions.sh` ran on 25 Dec 2026, on LKE with Kubernetes 1.37.4, kernel 6.12.118 and Substrate 1.0.1 with Envoy. A pod in the namespace `loopstrata-proxy` took [`agent-proxy`'s part](../../docs/AGENT-PROXY.md#to-try-first).

| Question | Answer |
|---|---|
| `identity` | **Yes.** A certificate of another namespace opens a tunnel, if the router's `--ingress-allowed-spiffe-ids` has its account. Without that, and for another account of the same namespace, the router ended the connection with a TLS alert |
| `once` | **Yes, once at most,** in two tries. One had the headers that make Envoy repeat a request. **But no error came:** the client waited until its own limit of 5 minutes |
| `dead` | After a worker died, `/healthz` gave 503 at once, or first gave no answer for a while. That was 1 second or less in three tries with a limit of 1 second. In an earlier try, one request got no answer in its 5 seconds. The sandbox became `CRASHED`, and stayed so. When only the agent's process ended, `/healthz` gave 503 at once, and the sandbox stayed `RUNNING` |
| The cost to ask first | In an open tunnel, half within 6 to 7 ms and 99 of 100 within 11 to 15 ms. In a new tunnel, half within 11 to 12 ms and 99 of 100 within 19 to 20 ms |
| `late` | **Yes, the router can wake a sandbox that was just suspended:** 19 seconds after the request was closed, in the second of two tries. One replica of `ateapi` stood still for 18 seconds. It then did what the router had asked for before |
| `replaced` | **No, a long request doesn't survive.** With the default flags, an answer after 20 seconds arrived. Those after 60 and 180 seconds were cut 34 to 35 seconds after the replacement began. With two replicas, `--drain-timeout=360s` and a grace period of 420 seconds, they were cut after 35 and 43 seconds |
| `silence` | With the default flags, a reply after 4 minutes 50 of silence arrived. One after 6 minutes was cut at 301 seconds |
| `longer` | The same with `--route-timeout=10m`: the reply after 6 minutes was cut at 301 seconds. So the flag doesn't help against silence |

The first runs were started from a Mac that went to sleep. What they measured then doesn't count, and those questions ran again from a pod in the cluster. The times come from the client in the cluster.

### What a suspend ends

`suspend.sh` ran on 27 Dec 2026, on LKE with Kubernetes 1.37.4, kernel 6.12.118, Substrate 1.1.0 with Envoy and gVisor 20261207.3.

| Question | Answer |
|---|---|
| `open` | **Yes, a suspend ends the open connections,** in the one try that we made. The last byte came 0.6 s after the call, which took 1.3 s. After the start, the old connection sent nothing more. The program made new ones again, as its policy allowed |
| `old` | **The old policy stays in use for some seconds.** The sandbox ran again 0.5 to 0.8 s after the change. It reached the removed host until 0.7, 6.9, 6.7, 6.2 and 6.9 s after the change. The controller [waits 15 seconds](../../docs/CONTROLLER.md#the-old-policy-lasts-a-little-longer) |

### agent-proxy's own code

`sandboxes.sh` runs [the proxy's way to a sandbox](../../src/proxy/sandboxes/) with the real router and real sandboxes, with the proxy's usual times. Its test runs in a pod that has an API server of its own, so a controller on the cluster doesn't see the test's Orgs.
Set `ENVTEST` to a folder with `kube-apiserver` and `etcd` for linux/amd64, from [`envtest-v1.37.0-linux-amd64.tar.gz`](https://github.com/kubernetes-sigs/controller-tools/releases/tag/envtest-v1.37.0). `NODE` chooses the pod's node.

**It can run beside a real `agent-proxy`.** Its pod has the same service account, but the name and the label `test-client`, and a NetworkPolicy of its own. The script removes these at its end. If Substrate's router doesn't let that account in yet, the script must restart the router. Beside a real `agent-proxy` it stops instead. It ran beside one on 30 Dec 2026, where the router let the account in already. That it stops otherwise was tested only with [a stand-in for the cluster](test_cluster.py).

What `setup` makes stays, as with the other scripts: the namespaces `broker-test` and `broker-test-workers`, with two workers.

**It passed on 25 Dec 2026,** on the cluster above. Another session's tests used the other node at the same time.

| Test | What it saw |
|---|---|
| `Replies` | 200 messages, one after another: each got its own reply. A new tunnel and `/healthz` took 10 ms for half of them, and 20 ms or less for 99 of 100. A whole request took 19 ms for half, and 77 ms or less for 99 of 100. That includes a call that the test agent makes |
| `Tunnels` | 80 requests at once: 80 good replies, and 80 tunnels at most. After the last reply, none was open. They were counted in the proxy's pod, and not at the router |
| `Hold` | A Hold ended a request that was under way, with `Interrupted`. It took a second from the call that created the Hold |
| `Death` | In three tries, the worker died under a message. The request ended with `Interrupted` after 39, 42 and 43 seconds. The message arrived once. The next one got `NotReady`, and with a second sandbox on the list, that one answered |

**It passed again on 27 Dec 2026 with Substrate 1.1.0,** once for each test. Half of the tunnels with `/healthz` took 12 ms or less, and half of the whole requests 22 ms. The Hold took a second. After a worker died, the request ended with `Interrupted` after 46 seconds. That's 3 seconds longer than the longest try before. The message arrived once.

**It passed again on 30 Dec 2026, beside a real `agent-proxy`,** once for each test, with Substrate 1.1.0. It was the first run since the proxy [checks an agent's reply](../../docs/AGENT-PROXY.md). The test agent now replies in the form that the proxy accepts. Half of the tunnels with `/healthz` took 12 ms or less, and half of the whole requests 29 ms. For 99 of 100 whole requests it was 159 ms or less. That's longer than before, and we didn't look for the cause: other work ran on the cluster at the same time. The Hold took a second. After a worker died, the request ended with `Interrupted` after 35 seconds, and the message arrived once. The real `agent-proxy`, its namespace and the router's settings were the same after the run, and no pod of it restarted.

### Long headers

On 25 Dec 2026, each web server ran in a container with its default settings, and got one header of each size. This needs no cluster, and there's no script for it.

| Web server | 7 KiB | 11.5 KiB | 15 KiB | 31 KiB |
|---|---|---|---|---|
| Uvicorn 0.58.0 (h11 and httptools), Hypercorn 0.18.0, Puma 8.2.1, Kestrel (.NET), Go 1.27 | Yes | Yes | Yes | Yes |
| Node.js 24.24.0 | Yes | Yes | Yes | No |
| Gunicorn 27.0.1, Tomcat 11.0.30, Jetty 12.1.16, nginx 1.29 | Yes | **No** | No | No |

### The key of an EgressProfile

**1 Jan 2027: passed.** This tried [the key of an EgressProfile](../../docs/CONTROLLER.md#the-key-of-an-egressprofile) with the real controller and Substrate 1.1.0, on Kubernetes 1.37.1 at LKE. [The small test agent](../two-customers/agent/main.go) called [a server at Vercel](../agentgateway/outside/api/headers.js), which gives back only the header `x-key`. The key was a made-up value. The script isn't in this repository, because it used the resources of one installation.

| Step | Result |
|---|---|
| No Secret | `CredentialMissing`. No copy, and nothing was released |
| The Secret is made | `RevisionReady` after 7 s. The server got the key. A host that isn't in the profile wasn't reached |
| A search in the sandbox: files, variables and headers | No key |
| The Secret is deleted, and made again at once with a new value | The last call with the old value came after 13 s, and the first with the new one after 14 s. The sandbox stayed, and every call got a 200 |
| The Secret names another Org | `CredentialMissing` after 11 s. Calls then got a 403, and the copy was gone. The server never got that key |
| The Secret names another host | `HostNotAllowed` after 6 s. The server got no key |
| The Secret is right again | `RevisionReady` after 271 s. Until then it said `ConnectionsOpen`, while the controller replaced the earlier sandbox |
| The Secret is deleted | `CredentialMissing` after 13 s. The last call with the key came after 14 s. Calls then got a 403, and the copy was gone |
| The Secret is made again, in a second run | Calls had the key after 8 s, while `RevisionReady` still said `ConnectionsOpen` |
| A search in the controller's log and the Agent's status | No key |

Each time is from one try.

Not tried on a cluster:
- a new key under a new name, with a change of the profile;
- the move of a key from the Org's namespace, where it was before;
- a host inside the cluster, or one with plain HTTP;
- several agents with keys at once, and the limit of 1 MiB.

### Deleting an Agent and an Org

**2 Jan 2027: passed.** This tried [the clean-up after a deletion](../../docs/CONTROLLER.md#deleting-and-cleaning-up) with the real controller, on Kubernetes 1.37.4 at LKE. It ran with Substrate 1.1.0, Keycloak 26.8.4 and agentgateway 1.8.1.
The cluster had three Orgs with made-up users. Argo CD deleted each resource, one at a time. The script isn't in this repository, because it used the resources of one installation.

| Step | Result |
|---|---|
| The new controller starts | Each Org, Agent, Tool and AccessPolicy from before got the finalizer. Nothing else of the three Orgs changed |
| An Agent is deleted. It has one sandbox and two templates | All was gone after about 2 s: the sandbox, the templates, its client in Keycloak and its Secret at the broker. The Org's other agent stayed `Ready` |
| Another Agent is deleted, and a person removes its finalizer before the clean-up ends | Two templates were left. [The search](../../docs/CONTROLLER.md#deleting-and-cleaning-up) removed both after 21 minutes |
| The AccessPolicy of the same Org is deleted. It granted nothing any more | Gone after about 2 s, with `policy-<org>` |
| The Org is deleted while its namespace has a Service | It stayed, with `NamespaceInUse` and the Service's name. Its realm still answered |
| The Service is deleted | After 22 s, the atespace, the entry in the credential provider's list, the realm, the namespace, the records and the Org were gone |
| A search for the Org's name in the cluster | Nothing was found in the kinds that we searched. Its realm gave a 404 |
| The two other Orgs, compared with a list from before | The same Agents, sandboxes, templates, records and Secrets, except for the deleted Agent. All were `Ready` |

Each time is from one try.

**A person can hardly remove the finalizer in time,** since the clean-up takes less than a second. So we stopped the controller first. Argo CD started it again after about 2 s. It had then removed the sandbox and the client before the finalizer went.

Not tried on a cluster:
- the search for a left sandbox, client or Secret;
- a product that is down during a deletion, and so `DeletionBlocked`;
- a deleted Tool, and an AccessPolicy that still grants something;
- a request that runs while its Agent is deleted, and a question to another agent during the test;
- an Org with many users, and one that's made again under the same name.

## Why it's made this way

| Choice | Why |
|---|---|
| `sg-sin-2`, and not `ap-south` | Both have LKE at the same price. Only `sg-sin-2` lists Object Storage, which [the bucket's questions](../../docs/CONTROLLER.md#to-try-first) need later |
| Two nodes with 8 GB | The pods ask for 1.6 CPUs and 3.1 GiB. Two sandboxes use up to 2 CPUs and 2 GiB more. Twelve pods and LKE's own ask for little or nothing, and need room too. One node with 16 GB costs the same, but no call would cross the network |
| Shared CPUs | They cost a third less than dedicated ones. A neighbour can disturb the load test: if it just fails, try `NODE_TYPE=g6-dedicated-4` |
| Substrate's released images | `ghcr.io/agent-substrate/substrate` has them for 1.1.0. The manifests come from the same release, at a fixed commit |
| The installer's `--kind` profile | Only this one keeps the snapshots inside the cluster, so no bucket is needed. The other one needs Google Cloud |
| A stand-in for `docker` during the install | That profile stops unless `docker info` works, and uses Docker for nothing else here |
| No credential provider, without `CONTROLLER=1` | The other tests add proof of the sandbox, and no Secret |
| A StorageClass of our own | LKE can keep a volume after its claim is gone. Ours deletes it, and tags it |
| The token can't delete volumes | It would be a right over every volume of the account. The cluster has a token of its own for its volumes |
| `crane` and a registry in the cluster | It needs no Docker, and nothing is published |

## Test the scripts

```sh
uv run pytest tests/cluster             # KUBEBUILDER_ASSETS adds the checks on a real API server
```

It needs no token and reaches nothing outside this computer. It takes about seven minutes, and uses the ports 8001 to 8007.

## What isn't checked

One cluster, on one day, showed that `preflight.sh`, the network policies, the install, the image and `destroy.sh` work at LKE. These stay open:
- the encryption test on a cluster;
- faults at the real Linode, such as a lost answer or a volume that stays. These were tested against the stand-in only;
- whether LKE's volume driver sets the tag and names volumes `pvc…`. [Its source](https://github.com/linode/linode-blockstorage-csi-driver) does both. No volume was left after the run, but nobody noted how they were marked;
- whether Linode clears a node's link to its cluster. The scripts remember the nodes' ids, in case it does;
- how soon Linode lists a new cluster after a lost answer. The hour above is a guess;
- other regions, other types of nodes, and other versions of LKE.

Two things no script can see. If you change the token after the cluster went, its lists can't show what the first account still has. And a cluster that Linode lists only after the hour isn't found by `destroy.sh`: the next `create.sh` names it.

The scripts weren't checked with ShellCheck.
