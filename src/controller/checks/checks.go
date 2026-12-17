// Package checks says whether resources fit together, as src/schema/references.py and checks.py do in Python: references, rights, a
// driver's settings and the revision's hash. docs/CONTROLLER.md#one-set-of-rules-in-two-languages says what keeps the two the same.
//
// It says what the resources show, and nothing about a provider, a Secret or a sandbox. It accepts parts that come after version 1:
// the controller must refuse those itself, with the reason NotInThisVersion.
package checks

// Resource is a resource as decoded JSON, with the schema's defaults applied.
type Resource map[string]any

func (r Resource) Kind() string { return text(r["kind"]) }
func (r Resource) Name() string { return text(at(r["metadata"], "name")) }

// Org is the resource's namespace; empty for a cluster-wide kind.
func (r Resource) Org() string { return text(at(r["metadata"], "namespace")) }

func (r Resource) Spec() map[string]any { return dict(r["spec"]) }

// Finding is one thing that's wrong. It's Finding in src/schema/findings.py, and null there is an empty string here.
type Finding struct {
	Kind string `json:"kind"`
	Org  string `json:"org"` // empty for a cluster-wide kind
	Name string `json:"name"`
	// Condition is the one of its kind's that this makes False. Empty if it's only for the status, and makes nothing False.
	Condition string `json:"condition"`
	Reason    string `json:"reason"`  // the cause, in CamelCase: docs/CONTROLLER.md has them all
	Message   string `json:"message"` // for people. It never holds a value from a `config`, or more of an address than its host and port
}
