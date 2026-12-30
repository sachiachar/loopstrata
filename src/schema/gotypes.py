"""The kinds as Go types, for the controller: src/controller/api/v1alpha1/types.go, from model.py. generate.py writes it.

A resource must go through the types without a loss: the checks tell an empty value from none, and the controller sends a resource back when
it writes its status. So what's optional is a pointer wherever the type's zero value is a value that the schema takes.
The rest of the package, such as deep copies, is written by hand in api.go.
"""
import re

import model

# What several kinds share, by the name of its Go type. The other types are named after the fields that lead to them.
SHARED = {"SecretKey": model.secret_ref(""), "Secret": model.secret(""), "Rate": model.rate(""), "Input": model.inputs("")["additionalProperties"],
          "Provider": model.PROVIDER, "TraceStore": model.TRACE_STORE, "Destination": model.DESTINATION, "BackendCredential": model.BACKEND_CREDENTIAL, "Git": model.GIT,
          "Budget": model.BUDGET, "RightsSet": model.SET, "AgentGrant": model.AGENT_GRANT, "ServiceGrant": model.SERVICE_GRANT}
INITIALS = {"url": "URL", "id": "ID", "api": "API", "cpu": "CPU", "mcp": "MCP", "http": "HTTP", "https": "HTTPS", "openapi": "OpenAPI"}


def without_descriptions(s):
    if isinstance(s, dict):
        return {k: without_descriptions(v) for k, v in s.items() if not (k == "description" and isinstance(v, str))}
    return [without_descriptions(v) for v in s] if isinstance(s, (list, tuple)) else s


def exported(field):
    return INITIALS.get(field, field[0].upper() + field[1:])


def takes_zero(s):
    """Whether "", 0 or false is a value that the schema takes, and so isn't the same as no value."""
    if s["type"] == "string":
        return not s.get("minLength") and "enum" not in s and bool(re.search(model.for_python(s.get("pattern", "")), ""))
    return s["type"] == "boolean" or s.get("minimum", 0) <= 0


class Types:
    def __init__(self):
        self.written = {}

    def of(self, s, name, in_status):
        """The Go type of a schema. `name` is for the struct, if it needs one of its own."""
        if s.get("x-kubernetes-int-or-string"):
            return "any"                                        # an int64 or a string: intstr has 32 bits, and 4Gi as a number needs more
        if s.get("x-kubernetes-preserve-unknown-fields"):
            return "map[string]any"
        if s["type"] == "array":
            return "[]" + self.of(s["items"], name.removesuffix("s"), in_status)
        if "additionalProperties" in s:
            return "map[string]" + self.of(s["additionalProperties"], name.removesuffix("s"), in_status)
        if s["type"] == "object":
            plain = without_descriptions(s)
            name = next((n for n, shared in SHARED.items() if without_descriptions(shared) == plain), name)
            self.struct(name, s, in_status)
            return name
        return {"string": "string", "integer": "int64", "number": "float64", "boolean": "bool"}[s["type"]]

    def struct(self, name, s, in_status, head=(), prefix=None):
        lines = list(head)
        for field, f in s["properties"].items():
            if head and field in ("observedGeneration", "conditions"):
                continue                                        # in StatusHead
            go, required = self.of(f, (prefix or name) + exported(field), in_status), field in s.get("required", [])
            option = ",omitzero"                                # it leaves out nil, and not an empty list
            if go[0].isupper() and not required:
                go = "*" + go
            elif go in ("string", "int64", "float64", "bool") and takes_zero(f) and not (in_status and go == "string"):
                go, option = (go, "") if required else ("*" + go, option)       # in a status, the controller never writes an empty string
            lines += ["\t// " + " ".join(f["description"].split()), f'\t{exported(field)} {go} `json:"{field}{option}"`']
        body = "\n".join([f"type {name} struct {{", *lines, "}"])
        if without_comments(self.written.setdefault(name, body)) != without_comments(body):
            raise ValueError(f"two Go types would have the name {name}: add one to SHARED, in gotypes.py")


def without_comments(body):
    return re.sub(r"\t// .*\n", "", body)


def go_types():
    out = ["// Code generated from src/schema/model.py by src/schema/generate.py. DO NOT EDIT.", "", f"package {model.VERSION}", "", "import (",
           '\tmetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"', '\t"k8s.io/apimachinery/pkg/runtime"', ")", "",
           "// Kinds is one of each kind, with its list.", "var Kinds = []Kind{", *(f"\t{{&{k['kind']}{{}}, &{k['kind']}List{{}}}}," for k in model.KINDS), "}"]
    types = Types()
    for k in model.KINDS:
        n = k["kind"]
        out += ["", f"// {n}: {' '.join(k['summary'].split())}", f"type {n} struct {{", '\tmetav1.TypeMeta `json:",inline"`',
                '\t// Its name, its labels and the like.', '\tmetav1.ObjectMeta `json:"metadata,omitzero"`', "\t// What people want.", f'\tSpec {n}Spec `json:"spec"`',
                "\t// What the controller found.", f'\tStatus {n}Status `json:"status,omitzero"`', "}", "",
                f"type {n}List struct {{", '\tmetav1.TypeMeta `json:",inline"`', "\t// Its version.", '\tmetav1.ListMeta `json:"metadata,omitzero"`', "\t// The resources.",
                f'\tItems []{n} `json:"items"`', "}", "",
                f"func (o *{n}) DeepCopyObject() runtime.Object     {{ return deepCopy(o) }}",
                f"func (o *{n}List) DeepCopyObject() runtime.Object {{ return deepCopy(o) }}",
                f"func (o *{n}) Head() *StatusHead                  {{ return &o.Status.StatusHead }}"]
        types.struct(n + "Spec", k["spec"], False, prefix=n)
        types.struct(n + "Status", k["status"], True, head=['\tStatusHead `json:",inline"`'])
    return "\n".join([*out, *("\n" + body for body in types.written.values())]) + "\n"
