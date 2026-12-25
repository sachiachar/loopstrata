// Package drivers is what loops know of the products: the parts' interfaces, and nothing of any product. docs/DRIVERS.md has the contract.
// It has what is needed so far: to reach a provider, what an Org needs of identity, sandboxes and traces, and the three steps of a gateway.
//
// A driver for a product is in a folder of its own here, <module>/<provider>/. Keycloak's, Substrate's, agentgateway's and Langfuse's are begun. Those for model services share modelservices/.
// gateway.go has the interface of the gateways.
package drivers

import (
	"context"
	"fmt"
	"io"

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
	case "traces":
		_, ok = d.(Traces)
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

	// SignIn is how `agent-proxy` checks a token of the Org's users. place is what KeepOrg gave. It calls nobody, and gives the same for the same
	// input: the Org's loop asks it also while the provider is down. It gets the provider without its credential.
	SignIn(p Provider, o Org, place string) (SignIn, error)
}

// SignIn is how to check a user's token, as data, so that `agent-proxy` knows no product (docs/AGENT-PROXY.md#tokens). The JSON names are the
// format of the record signin-<org>.
//
// From, User, Roles and Person are expressions in CEL, and `claims` is the token's content. One that fails refuses the token.
type SignIn struct {
	Issuer     string   `json:"issuer"`     // the claim iss
	Keys       string   `json:"keys"`       // the address of the issuer's keys (JWKS)
	Algorithms []string `json:"algorithms"` // that a token may be signed with. Never `none`, and none with a shared secret
	Org        SignInOf `json:"org"`        // Orgs can share an issuer, so the issuer alone isn't enough
	User       string   `json:"user"`       // gives the user's id
	Roles      string   `json:"roles"`      // gives the list of the user's roles
	Person     string   `json:"person"`     // true for a person, and not for a program that got the token for itself
}

// SignInOf says that a token is the Org's if From gives Is.
type SignInOf struct {
	From string `json:"from"`
	Is   string `json:"is"`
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

// Traces is the part `traces`.
type Traces interface {
	Driver

	// KeepProject gives an Org its place in the trace store, and what its agents' traces are sent with. A place with another mark, or none,
	// stays as it is: NotOurs. A product that has no API for it needs a person to make the place, and the driver then only checks it.
	KeepProject(ctx context.Context, p Provider, o Org) (Project, error)
}

// Project is an Org's place in a trace store.
type Project struct {
	ID      string        // for `status.scopes.traces`
	Host    string        // the only host that the headers may go to
	Headers SecretHeaders // what the egress gateway adds to the traces that an agent sends
	// WriteOnly says that the driver tried to read with the headers, and the store refused. If it can't tell, it's false: an agent that can
	// read could see the traces of all the Org's users.
	WriteOnly bool
}

// SecretHeaders is headers with a key in them, by their names. Printed, logged or in JSON, it shows no value.
type SecretHeaders map[string]string

func (SecretHeaders) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "(secret headers)") }

func (SecretHeaders) MarshalJSON() ([]byte, error) { return []byte(`"(secret headers)"`), nil }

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
