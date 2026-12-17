"""A small stand-in for the Linode API, for test_cluster.py: as much of it as the scripts use, in the shapes that its specification gives.

It holds other people's things too, and notes every call. So the tests can say exactly what a script deleted.
The token may make and delete clusters, and only read the rest. Under /inside/ is the cluster itself, for the stand-in of kubectl.
"""
import base64
import itertools
import json
import re
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PRICES = {
    "linode/types": [{"id": "g6-standard-4", "price": {"hourly": 0.072}, "region_prices": [{"id": "br-gru", "hourly": 0.101}]}],
    "volumes/types": [{"id": "volume", "price": {"hourly": 0.00015}, "region_prices": []}],
    "lke/types": [{"id": "lke-sa", "price": {"hourly": 0.0}, "region_prices": []}],
}


class FakeLinode:
    def __init__(self, token="made-up-token", kubeconfig="kind: Config\n"):
        self.token, self.kubeconfig = token, kubeconfig
        self.versions = ["1.35", "1.36", "1.37"]
        self.lists = {"lke/clusters": {}, "linode/instances": {}, "volumes": {}, "nodebalancers": {}}
        self.calls, self.tokens, self.fail = [], set(), {}         # fail: (method, path pattern) -> list of statuses to give first
        self.ids = itertools.count(1000)
        self.kubeconfig_after = 1                                  # how often it says "not ready" first
        self.post_answer = None                                    # make the cluster, and give this (status, body)
        self.late = 0                                              # how many lists of clusters don't have ours yet
        self.garbage = {}                                          # path -> what a 200 has instead of a list
        self.csi_works = True                                      # a claim that goes takes its volume with it
        self.on_call = lambda method, path: None
        self.page = 100
        self.nodes_stay = None                                     # or what they have as lke_cluster_id once their cluster is gone
        self.delete_does = True                                    # a cluster goes when it's told to
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def answer(self, status, body):
                data = body if isinstance(body, bytes) else json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length) or "null")
                path, _, query = self.path.partition("?")
                if path.startswith("/inside/"):
                    return self.answer(200, fake.inside(self.command, *path.split("/")[2:]))
                self.answer(*fake.handle(self.command, path.removeprefix("/v4/"), dict(q.split("=") for q in query.split("&") if q), body, self.headers.get("Authorization")))

            do_GET = do_POST = do_DELETE = do_PUT = do

            def log_message(self, *_):
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.address = f"http://127.0.0.1:{self.server.server_port}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def add(self, kind, **fields):
        i = next(self.ids)
        self.lists[kind][i] = {"id": i, "created": "2026-12-01T00:00:00", "tags": [], **fields}
        return i

    def deleted(self):
        return [path for method, path, _ in self.calls if method == "DELETE"]

    def handle(self, method, path, query, body, authorization):
        self.calls.append((method, path, body))
        self.tokens.add(authorization)
        self.on_call(method, path)
        error = lambda status, reason: (status, {"errors": [{"reason": reason}]})
        for (m, pattern), statuses in self.fail.items():
            if m == method and re.fullmatch(pattern, path) and statuses:
                return error(statuses.pop(0), "made to fail")
        if method == "GET" and path in PRICES:
            return self.paged(PRICES[path], query)
        if authorization != f"Bearer {self.token}":
            return error(401, "Invalid Token")
        if (method, path) == ("GET", "lke/versions"):
            return self.paged([{"id": v} for v in self.versions], query)
        if (method, path) == ("POST", "lke/clusters"):
            i = self.add("lke/clusters", label=body["label"], tags=body["tags"], region=body["region"], k8s_version=body["k8s_version"])
            self.lists["lke/clusters"][i]["created"] = "2026-12-16T12:00:00"
            for _ in range(body["node_pools"][0]["count"]):
                self.add("linode/instances", lke_cluster_id=i)
            return self.post_answer or (200, self.lists["lke/clusters"][i])
        if method == "GET" and path in self.garbage:
            return 200, self.garbage[path]
        if (method, path) == ("GET", "lke/clusters") and self.late and any(m == "POST" for m, _, _ in self.calls):
            self.late -= 1
            return self.paged([], query)
        if method == "GET" and path in self.lists:
            return self.paged(list(self.lists[path].values()), query)
        kind, _, rest = path.rpartition("/")
        if rest == "kubeconfig":
            self.kubeconfig_after -= 1
            if self.kubeconfig_after >= 0:
                return error(503, "Cluster kubeconfig is not yet available")
            return 200, {"kubeconfig": base64.b64encode(self.kubeconfig.encode()).decode()}
        thing = self.lists.get(kind, {}).get(int(rest) if rest.isdigit() else None)
        if not thing:
            return error(404, "Not found")
        if method == "DELETE":
            if kind != "lke/clusters":
                return error(401, "Your OAuth token is not authorized to use this endpoint.")
            if not self.delete_does:
                return 200, {}
            del self.lists[kind][thing["id"]]
            nodes = self.nodes(thing["id"])                        # they go, its volumes are let go, and its NodeBalancers forget it
            for n in nodes:
                if self.nodes_stay:
                    self.lists["linode/instances"][n].update(self.nodes_stay)
                else:
                    del self.lists["linode/instances"][n]
            for v in self.lists["volumes"].values():
                if v.get("linode_id") in nodes:
                    v["linode_id"] = None
            for b in self.lists["nodebalancers"].values():
                if (b.get("lke_cluster") or {}).get("id") == thing["id"]:
                    b["lke_cluster"] = None
            return 200, {}
        return 200, thing

    def nodes(self, cluster):
        return [i for i, n in self.lists["linode/instances"].items() if n.get("lke_cluster_id") == cluster]

    def inside(self, method, kind, name=None):
        """Things with an "inside" are made by the cluster: {"namespace": ..., "policy": ...}."""
        made = [(k, i, t) for k in ("volumes", "nodebalancers") for i, t in self.lists[k].items() if t.get("inside")]
        if (method, kind) == ("PUT", "persistentvolumes"):
            self.lists["volumes"][int(name.removeprefix("pv-"))]["inside"]["policy"] = "Delete"
        if method == "DELETE":
            for k, i, t in made:
                if self.csi_works and t["inside"]["namespace"] == name and t["inside"].get("policy") != "Retain":
                    del self.lists[k][i]
        if kind == "persistentvolumes":
            return {"items": [{"metadata": {"name": f"pv-{i}"}, "spec": {"csi": {"driver": "linodebs.csi.linode.com"}}} for k, i, _ in made if k == "volumes"]
                    + [{"metadata": {"name": "pv-of-another-driver"}, "spec": {"hostPath": {"path": "/"}}}]}
        return {"items": [{"kind": "Service", "metadata": {"namespace": "kube-system"}, "spec": {"type": "ClusterIP"}}]
                + [{"kind": "PersistentVolumeClaim" if k == "volumes" else "Service", "metadata": {"namespace": t["inside"]["namespace"]},
                    "spec": {} if k == "volumes" else {"type": "LoadBalancer"}} for k, _, t in made]}

    def paged(self, things, query):
        page = int(query.get("page", 1))
        pages = max(1, -(-len(things) // self.page))
        return 200, {"data": things[(page - 1) * self.page:page * self.page], "page": page, "pages": pages, "results": len(things)}
