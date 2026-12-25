<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Two customers on a real cluster

[run.sh](run.sh) runs the whole controller for two customers, with real products, on [the throwaway cluster](../cluster/README.md). In Loopstrata, a customer is an Org. The run shows what one Org's people, agents and traces can't reach of the other's.

| Real | Stand-in, or done by the test |
|---|---|
| Kubernetes on LKE, with two nodes | The model service. It says which model was asked for, and whether the key came |
| The controller's program from this source, two replicas, with its own rights and the admission policies | The Orgs' projects and keys in Langfuse. Without a licence, Langfuse has no API for that |
| Keycloak, in its development mode over http | Each agent's client in Keycloak, made with [the driver](../../docs/DRIVERS.md#token-requests), and its id in the Agent's status. No loop of Agents exists yet |
| agentgateway, one Gateway with two copies | [The identity broker](../../docs/IDENTITY-BROKER.md). The test exchanges a user's token as the broker will do it |
| Langfuse with its stores, one for both Orgs, with a project each | |
| Substrate, with its credential provider | |

No agent runs. Each call to a gateway has the token of a user who signed in, exchanged for one of an agent. Both Orgs have a user with the same name, `ada`.

## Results

**Round 1, for Models: passed on 25 Dec 2026.** Every step ran in one go, on LKE with Kubernetes 1.37.4 and two nodes of 4 CPUs and 8 GB. That was enough, also with a pod of another test that reserved 3 CPUs. The products were Keycloak 26.8.3, agentgateway 1.8.1, the Gateway API 1.7.0, Langfuse 4.101.0 and Substrate 1.0.1. The controller was built from `main` at commit `e2058c0`: the changes of [issue 210](https://github.com/sachiachar/loopstrata/issues/210) are only to tests and documents.

| Step | Tried | Result |
|---|---|---|
| `rights` | Each Org's `Ready`, each AccessPolicy's `Published`, and the Platform's `GatewaysDeployed` | `True` |
| | A user of each Org at a Model that the policy grants, through their agent | 200. It took 31 s after the agents' clients were in status: a change that only adds rights waits 30 s for others |
| | Each Org's user at the other Org's route | 401 |
| | A Model that the policy grants to another agent of the Org | 403 |
| | A Model that only the other Org grants | 404 at the user's own Org, and 401 at the other's route |
| | No token, the user's own token without the exchange, and a token for the tool gateway | 401 |
| | A user's token, exchanged by the other Org's agent | Keycloak refuses it: 400 in the agent's realm, 401 in the user's |
| | A token for a gateway that isn't the Org's | Keycloak refuses it: 400 |
| `traces` | A trace of each Org, sent with the key in its Secret `traces` | It was in the Org's own project within 1.5 s, and not in the other's |
| | Both traces, read with each of these keys | 403 |
| `remove` | A Model taken away from Acme's agent, five times, with calls at both copies all the time | The last call allowed began 0.1 to 0.4 s after the change. `Published` became `True` 0.4 to 0.7 s after that call. No other call of Acme or Globex was refused |
| `stop` | One copy of the gateway cut off, a deploy sent, and the controller's leading replica deleted without time to finish. The copy gets its network back about 40 s later | The other replica led after 16 s, and continued the same deploy. `Published` was `True` 171 s after the stop. Until 5 s before that, the copy that was cut off allowed the removed Model. An agent without the grant was never allowed, and Globex lost none of 6620 calls |
| `cut` | A Model taken away, with one copy cut off from agentgateway's controller | The healthy copy's last call allowed began 0.3 s after the change. The other copy still allowed it after 150 s. All that time, Acme's `Published` and the Platform's `GatewaysDeployed` were `Unknown`, `Deploying` |
| `heal` | The copy's network given back | `Published` and `GatewaysDeployed` were `True` 180 s later. The last call that this copy wrongly allowed began 9 s before that. Then both copies refused |

At the end, the script removed all of it, and found the cluster as it was before.

**What the runs found:**
- **An Org gets no key for traces while Substrate gives no answer.** The Org's loop goes step by step, and sandboxes come before traces. In a first run, Substrate didn't know the controller. Each Org's `TracesReady` stayed `Unknown`, and the rights went live all the same.
- **A new pod's first call to Keycloak can stay without an answer.** That happened three times, in the first seconds of a test's pod, and never later. The driver gives up after 4 s. The next try worked, and a loop tries again too. We don't know the cause.
- **Either replica can lead after a stop,** the one that was there or the new one. Both happened.

**Not tried:** Tools and roles, which are [round 2](https://github.com/sachiachar/loopstrata/issues/210). Also a running agent, the reader, a Model's real service, TLS inside the cluster, more than two Orgs or copies, load, and a Langfuse for each Org.

## Run it

You need Go, Helm, kubectl, OpenSSL, and [the throwaway cluster](../cluster/README.md), which costs money until it's deleted. Substrate must know the controller:

```sh
CONTROLLER=1 tests/cluster/up.sh         # the cluster, and Substrate with the controller as an owner
tests/two-customers/run.sh --check       # says whether it could run, and changes nothing
tests/two-customers/run.sh               # about 25 minutes
```

| Option | What it does |
|---|---|
| `STEPS="rights traces"` | Runs only these steps, of `rights`, `traces`, `remove`, `stop` and `cut` |
| `KEEP=1` | Leaves everything installed |
| `run.sh --remove` | Removes what a run left. It refuses if no namespace has this script's label |

- The script installs cluster-wide parts: the Gateway API, agentgateway, our kinds and the admission policies. It stops if the cluster already has some of them. At the end it removes them, and compares the cluster with what it was before.
- It doesn't make or delete the cluster, and it doesn't install Substrate.
- Its two images go to the registry in the cluster, and stay there.
- To cut a copy of the gateway off, it adds a container to that pod. It drops the packets to and from agentgateway's controller, in that pod's own network only.
- Every password and key is made up for the run, and never printed. The results go to `results/` in the folder of `tests/cluster`.

[two_customers_test.go](../../src/controller/drivers/gateways/agentgateway/try/two_customers_test.go) has the steps. `remove`, `cut` and `heal` are those of [the joint run](../agentgateway/README.md#the-joint-run). Without the script, `go test` skips them.
