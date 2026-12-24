<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The reader and its NetworkPolicy on a cluster

This runs [the reader](../../docs/CONTROLLER.md#reading-what-an-org-points-to) on a kind cluster on your computer, with the objects that [deployment.yaml](../../src/controller/deployment.yaml) has for it: its ServiceAccount, Deployment, Service and NetworkPolicy. Then it tries what the reader's pod can reach, and what the reader answers.

| Real | Stand-in |
|---|---|
| The reader, built from this folder, in `gcr.io/distroless/static-debian12:nonroot` | The controller: a pod with the label `app: controller`, which calls the reader with `curl` |
| Its NetworkPolicy, applied by kind's own network plugin, kindnet | Two Orgs' namespaces, `birch` and `cedar`, each with an nginx that serves OpenAPI documents |
| The API server, the kubelet, CoreDNS | A metadata service: the node answers on `169.254.169.254`, port 80 |
| The internet: `example.com`, `nip.io` and a public OpenAPI document | |

You need Docker, kind, kubectl and Go. It takes about 2 minutes, and more the first time:

```sh
tests/reader/run.sh            # KEEP=1 tests/reader/run.sh keeps the cluster, to look around
```

[run.sh](run.sh) makes the cluster `lt-64-reader`, and deletes it at the end, also when a step fails. The reader's image has no shell. So the script adds a container with `curl` to a reader's pod (`kubectl debug`). It has the same network as the reader, so the same NetworkPolicy applies to it.

kind's API server and node have private addresses only, and the reader refuses those already. So the script sets `--also-refuse=none`. deployment.yaml has a placeholder. So the reader doesn't start until somebody sets a real value. The results below were found before this setting was required.

Each try of the network runs twice: from the controller's stand-in, which no policy selects, and from the reader's pod. The first shows that the target answers. The second shows that the policy stops it.

## Results

**It passed on 18 Dec 2026,** with kind v0.33.0 and its node image `kindest/node:v1.37.0` (Kubernetes 1.37.0, IPv4 only), on Docker Desktop 28.1.1 on an Apple silicon Mac. The other images were `curlimages/curl` (curl 8.24.0), `nginxinc/nginx-unprivileged:alpine` and `registry.k8s.io/e2e-test-images/agnhost:2.56`.

What the reader's pod can reach, with its NetworkPolicy:

| Tried | Without a policy | From the reader's pod |
|---|---|---|
| The kubelet's probes of the reader | | Reached: its pods are ready, though the policy lets in only `app: controller` |
| DNS, through kube-dns | | Reached |
| `https://example.com` | Reached | Reached |
| A Service in its own Org's namespace | Reached | Reached |
| A Service in another Org's namespace | Reached | **Reached.** The policy lets the reader into every Org's namespace. Only the reader's own checks stop this: see below |
| A Service in a namespace that isn't an Org's | Reached | Blocked |
| The API server, by its ClusterIP `10.96.0.1` | Reached | Blocked |
| The API server, on the node, port 6443 | Reached | Blocked |
| The kubelet, on the node, port 10250 | Reached | Blocked |
| Another port of the node, 80 | Reached | Blocked |
| The metadata address, `169.254.169.254` | Reached | Blocked |
| kube-dns on a port that isn't DNS, 8080 | Reached | Blocked |
| The reader, called by the controller's stand-in | | Reached |
| The reader, called by another pod in `loopstrata-system` | | Blocked |
| A service account token in the reader's pod | | None. The pod has no volumes. The container runtime mounted no token. In CoreDNS's pod, the same check finds one |

What the reader answers to the controller's stand-in, for the Org `birch`:

| Asked to read | Answer |
|---|---|
| `http://orders.birch.svc:8080/docs/openapi.json` | `found`: the operation |
| `http://orders.cedar.svc:8080/...`, another Org's Service | Refused: `address`, `name` |
| `https://kubernetes.default.svc/` | Refused: `address`, `name` |
| `http://api.birch.svc:8080/`, an `ExternalName` Service for the API server | Refused: `address`, `alias` |
| `https://169.254.169.254.nip.io/`, a public name for the metadata address | Refused: `address`, `private` |
| `https://10.96.0.1.nip.io/`, a public name for the API server's ClusterIP | Refused: `address`, `private` |
| A document in `birch` whose server is `http://orders.cedar.svc:8080` | Refused: `server`, `name` |
| A document in `birch` whose server is `https://169.254.169.254.nip.io` | Refused: `server`, `private` |
| `https://petstore3.swagger.io/api/v3/openapi.json`, a public document | `found`: the operation |

Not tried:

- **IPv6.** The cluster had IPv4 only, so the `except` list for `::/0` didn't apply.
- **Another network plugin,** such as Calico or Cilium, or a managed cluster's. How each treats the kubelet's probes, and `ipBlock` with `except`, can differ.
- **More than one node.** The reader, the targets and the node were all on one node. The other nodes' addresses are in `172.16.0.0/12` here, so the policy blocks them too. On a cluster whose nodes have public addresses, add those to `except` and to `--also-refuse`.
- **A cloud's real metadata service.** The stand-in was an address on the node.
- **The controller itself.** A pod with its label called the reader. The [Tool loop's tests](../../src/controller/loops/tool_test.go) try the controller's side.
- **A redirect, and a name whose address changes.** The [reader's own tests](../../src/controller/reader/reader_test.go) try these, without a cluster.
- **The trimmed copy,** with its hash and its server. They came after this run. run.sh now leaves them out of each answer that it compares, but nobody has run it since.
