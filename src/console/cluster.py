"""What the console asks of a cluster, whichever it is: the simulator's (simulator.py) or a real one (live.py).

`objects` has each resource by its kind, Org and name, as {"doc", "generation", "status"}. The rest is worked out from them.
"""
import references


class Cluster:
    real = False            # a real one is only read
    problem = None          # why what's shown may be out of date

    def __init__(self):
        self.objects = {}
        self.down = set()   # providers and trace stores that aren't answering

    def of(self, kind):
        return [(k, o) for k, o in self.objects.items() if k[0] == kind]

    def docs(self):
        return [o["doc"] for k, o in self.objects.items() if k[0] != "Hold"]

    def platform(self):
        return self.objects.get(("Platform", None, "default"), {"doc": {"spec": {"providers": {}, "use": {}}}, "status": {}})

    def provider(self, ns, part):
        org = self.objects.get(("Org", None, ns), {"doc": {"spec": {}}})["doc"]["spec"]
        return {**self.platform()["doc"]["spec"]["use"], **org.get("use", {})}.get(part)

    def store(self, ns):
        """What an Org's trace store is called in `down`, or None if it has none. No provider's name has a `/`."""
        return f"{ns}/traces" if "traces" in self.objects.get(("Org", None, ns), {"doc": {"spec": {}}})["doc"]["spec"] else None

    def rights(self, ns, agent, spec=None):
        if spec is None:
            spec = self.objects.get(("AccessPolicy", ns, "default"), {"doc": {"spec": {}}})["doc"]["spec"]
        return references.rights_of(spec, agent, self.effect_in(ns))

    def effect_in(self, ns):
        """What an Org's operations do: the function that the checks take."""
        about = references.operations([o["doc"] for k, o in self.objects.items() if k[1] == ns])
        return lambda op: about.get((ns, op), ("", ""))[1]

    def holds(self, ns, kind, name):
        return [k[2] for k, o in self.of("Hold") if k[1] == ns and (o["doc"]["spec"].get("org") or o["doc"]["spec"].get(kind) == name)]
