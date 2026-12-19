// Package drivers is what loops know of the products: the parts' interfaces, and nothing of any product. docs/DRIVERS.md has the contract.
// It has what is needed so far: to reach a provider, what an Org needs of identity and sandboxes, and the three steps of a gateway.
//
// A driver for a product is in a folder of its own here, <module>/<provider>/. Keycloak's, Substrate's and agentgateway's are begun. Those for model services share modelservices/.
// gateway.go has the interface of the gateways.
package drivers

import (
	"context"

	"k8s.io/apimachinery/pkg/types"
)

// Set is the drivers of a program, by the names that they have in the catalogue.
type Set map[string]Driver

// Has says whether the program has the driver, and whether that does the part. A part that has no interface yet isn't asked for one.
func (s Set) Has(name, part string) bool {
	d, ok := s[name]
	if !ok {
		return false
	}
	switch part {
	case "identity":
		_, ok = d.(Identity)
	case "sandboxes":
		_, ok = d.(Sandboxes)
	}
	return ok
}

// DefaultSandboxes is the driver of an Org's sandboxes where nobody names a provider for them, as `use.sandboxes` in model.py says.
// It then gets a Provider without a name or an address, and uses the product's usual one.
const DefaultSandboxes = "substrate"

// Driver is what every driver does. Its methods are safe to call again at any point, also after a call whose answer was lost, and from two
// places at once. They end when the context does.
//
// Each error is an *Error. Its message is the driver's own words: never a provider's answer, an address with a path, or a setting's value.
type Driver interface {
	// Hosts is where the credential goes besides the host of the provider's url, such as a token address in its settings or an address that's
	// fixed in its code. For a model service, that's where the model gateway sends it. Credential.Value refuses every host that the Secret
	// doesn't name.
	Hosts(Provider) []string

	// Check says whether the product answers and takes the credential. A model service gets no credential here, since a model gateway signs in
	// to it: its driver says only whether the address answers.
	Check(context.Context, Provider) error
}

// Identity is the part `identity`.
type Identity interface {
	Driver

	// KeepOrg gives an Org its place, such as an organization or a realm, with the Org's mark and exactly these roles: any other goes. It returns
	// the name or the id of that place, for `status.scopes.identity`: the driver chooses it, so nobody works it out.
	// A place that's there with another mark, or none, stays as it is: NotOurs. So the place and its mark must come in one write: after a stop
	// between two, the place would be nobody's.
	KeepOrg(ctx context.Context, p Provider, o Org, roles []string) (place string, err error)
}

// Sandboxes is the part `sandboxes`.
type Sandboxes interface {
	Driver

	// KeepSpace gives an Org its space, and returns its name, for `status.scopes.sandboxes`. NotOurs as in KeepOrg.
	KeepSpace(ctx context.Context, p Provider, o Org) (space string, err error)

	// LetRead allows a space to read the Secrets of one namespace that have the label `loopstrata.org/credential: "true"`, and no others.
	// It gives nil only once that's in force. If the product must restart first, it's TryAgain until then, and the product keeps when that's
	// due: a new controller mustn't forget it. Without a change, nothing restarts. If another space may read that namespace, it's NotOurs.
	LetRead(ctx context.Context, p Provider, space, namespace string) error
}

// Org is whose place it is. The uid is the owner mark: a name can be used again, and a uid can't.
type Org struct {
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

// Marked is a name with part of the uid in it, for a product that can't keep a mark.
func (o Org) Marked() string { return o.Name + "-" + string(o.UID[:min(8, len(o.UID))]) }

// Provider is one of the Platform's providers, as its driver needs it. engine.Kit makes it.
type Provider struct {
	Name       string
	URL        string         // empty if the driver knows the address
	Config     map[string]any // checked against the driver's schema, with its defaults
	Credential Credential     // empty if it needs none
}
