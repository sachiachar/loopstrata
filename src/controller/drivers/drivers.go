// Package drivers is what loops know of the products: the parts' interfaces, and nothing of any product. docs/DRIVERS.md has the contract.
// It has what is needed so far: to reach a provider, what an Org needs of identity, sandboxes and traces, and the three steps of a gateway.
//
// A driver for a product is in a folder of its own here, <module>/<provider>/. Keycloak's, Substrate's, agentgateway's and Langfuse's are begun. Those for model services share modelservices/.
// gateway.go has the interface of the gateways.
package drivers

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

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

	// KeepAgent gives an Agent its client, with the marks of the Org and of the Agent. The client can get tokens for exactly these audiences, those
	// of the Org's gateways: any other goes. place is what KeepOrg gave.
	//
	// A client of an earlier Agent with the same name is deleted, and never used again: the new one has another id. So the caller must have read
	// the Agent from the API server, since an old copy would delete the newer Agent's client. A client with another mark, or none, stays as it is:
	// NotOurs. So does one that somebody switched off: Refused.
	//
	// renew makes a new secret, and the old one stops. Ask for it only if the Secret in the broker's namespace is gone. The secret can be another one
	// without it too, if somebody changed the client: so compare it each time.
	KeepAgent(ctx context.Context, p Provider, o Org, place string, a Agent, audiences []string, renew bool) (AgentClient, error)

	// RemoveAgent deletes an Agent's client. It's nil if there's none. NotOurs as in KeepAgent.
	RemoveAgent(ctx context.Context, p Provider, o Org, place string, a Agent) error

	// Agents is whose clients are there, with the Org's mark. The caller finds those whose Agent is gone.
	Agents(ctx context.Context, p Provider, o Org, place string) ([]Agent, error)

	// TokenRequests is how the identity broker gets a token for one gateway. It calls nobody, and gets the provider without its credential.
	TokenRequests(p Provider, o Org, place, audience string) (TokenRequests, error)
}

// Agent is whose client it is. A name can be used again, and a uid can't.
type Agent struct {
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

// AgentClient is an Agent's account at the identity provider.
type AgentClient struct {
	ID       string     // for `status.identityClient`: a gateway knows the agent by it
	Audience string     // for `status.audience`: a user's token for the agent has it
	Secret   SecretText // for the broker's namespace, and nowhere else
}

// SecretText is a secret. Printed, logged or in JSON, it shows no value. Only string(s) gives it.
type SecretText string

func (SecretText) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "(a secret)") }

func (SecretText) MarshalJSON() ([]byte, error) { return []byte(`"(a secret)"`), nil }

// TokenRequests is two requests as data, so that the identity broker knows no product (docs/DRIVERS.md#token-requests).
//
// Each is a POST of a form to Address. The broker signs in with the agent's client, by HTTP Basic (client_secret_basic, RFC 6749, 2.3.1). The
// answer is JSON, with `access_token` and `expires_in`.
type TokenRequests struct {
	Address string       `json:"address"`
	User    TokenRequest `json:"user"`  // for a user, through this agent
	Agent   TokenRequest `json:"agent"` // for the agent itself
}

// TokenRequest is one of them.
type TokenRequest struct {
	Form map[string]string `json:"form"`
	// TokenIn is the field that the user's token goes in. It's empty if there's no user.
	TokenIn string `json:"tokenIn,omitempty"`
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

	// KeepTemplate makes a template. It never changes one: if the space has another with that name, it's Refused.
	KeepTemplate(ctx context.Context, p Provider, space string, t Template) error

	// Templates gives the names of the templates in a space.
	Templates(ctx context.Context, p Provider, space string) ([]string, error)

	// RemoveTemplate is done when there's no such template, also if there never was.
	RemoveTemplate(ctx context.Context, p Provider, space, name string) error

	// Sandboxes gives all sandboxes in a space.
	Sandboxes(ctx context.Context, p Provider, space string) ([]Sandbox, error)

	// Start makes a sandbox if there's none, limits what it may reach, and only then starts it. It doesn't wait: it's called again until it
	// gives true, and the start goes on between the calls. True says that the agent in it has answered at its template's Ready.
	// One that failed gives the error once, and the next call begins again: StartFailed if it didn't answer in time or ended, and TryAgain if
	// there was no room. A crashed one isn't started, and gives Crashed: Remove it first. One of another template is Refused.
	Start(ctx context.Context, p Provider, space string, s Start) (answers bool, err error)

	// Reaches is what a sandbox may reach now: what it was last limited to, also if it has crashed. None is a sandbox that reaches nothing, or that
	// isn't there. What the product has and a Reach can't say is a host of its own, so that it never looks like something that was asked for.
	Reaches(ctx context.Context, p Provider, space, sandbox string) ([]Reach, error)

	// Limit replaces what a sandbox may reach. New connections follow it soon, and open ones stay. Without such a sandbox, it's TryAgain.
	Limit(ctx context.Context, p Provider, space, sandbox string, only []Reach) error

	// Stop suspends a sandbox that runs, and with that ends all that it had open. It's done once that is so. Start starts it again.
	Stop(ctx context.Context, p Provider, space, sandbox string) error

	// Remove ends a sandbox, also one that's running or starting, and what it had open. It's done when there's none.
	Remove(ctx context.Context, p Provider, space, sandbox string) error
}

// Template is what sandboxes are started from.
type Template struct {
	Name   string
	Image  string            // with its digest
	Port   int               // where the agent listens
	Ready  string            // the path that answers 200 once it can work
	Env    map[string]string // the driver adds what the product needs, such as where its certificates are
	CPU    int64             // in thousandths of a core
	Memory int64             // in bytes
	Within time.Duration     // how long Ready may take to answer
}

// Start is a sandbox to start.
type Start struct {
	Name, Template string
	Only           []Reach       // all that it may reach
	Within         time.Duration // how long the whole start may take. Longer than the template's, or the product can't say what went wrong
}

// Reach is hosts that a sandbox may connect to, and what's added outside it to the requests that go there.
type Reach struct {
	Hosts []string
	Ports []int   // none is the usual one
	Plain bool    // http, and not https
	Add   []Added // a header each
}

// Added is a header whose value is replaced outside the sandbox. A request without that header stays without it.
type Added struct {
	Header, Prefix string
	Secret         *SecretKey // where the value is. Or:
	Proof          string     // the value proves which sandbox calls, to whoever has this name: a token's audience
}

// SecretKey is a key of a Secret.
type SecretKey struct{ Namespace, Name, Key string }

// destination is one host at one port.
type destination struct {
	plain bool
	host  string
	port  int
}

// destinations is each host and port of a list, with what's added there. A Service in the cluster has two names, and one is enough.
func destinations(all []Reach) map[destination]string {
	out := map[destination]string{}
	for _, r := range all {
		ports := r.Ports
		if len(ports) == 0 {
			ports = []int{443}
			if r.Plain {
				ports = []int{80}
			}
		}
		added := slices.Clone(r.Add)
		slices.SortFunc(added, func(a, b Added) int { return cmp.Compare(strings.ToLower(a.Header), strings.ToLower(b.Header)) })
		text := ""
		for _, a := range added {
			text += fmt.Sprintf("%q %q %q %+v;", strings.ToLower(a.Header), a.Prefix, a.Proof, cmp.Or(a.Secret, &SecretKey{}))
		}
		for _, h := range r.Hosts {
			h = strings.ToLower(h)
			if short := strings.TrimSuffix(h, ".cluster.local"); strings.HasSuffix(short, ".svc") {
				h = short
			}
			for _, p := range ports {
				out[destination{r.Plain, h, p}] = text
			}
		}
	}
	return out
}

// Loses says whether `want` takes something away from who has `have`: a host, a port, or a header's value. What it only adds isn't a loss.
func Loses(have, want []Reach) bool {
	old, new := destinations(have), destinations(want)
	for at, added := range old {
		if is, there := new[at]; !there || is != added {
			return true
		}
	}
	// An exact name comes before a wildcard. So a new one with something else added changes what the wildcard gave.
	for at, added := range new {
		if _, there := old[at]; there {
			continue
		}
		for from, was := range old {
			if suffix, wild := strings.CutPrefix(from.host, "*"); wild && from.plain == at.plain && from.port == at.port && strings.HasSuffix(at.host, suffix) && was != added {
				return true
			}
		}
	}
	return false
}

// Sandbox is a sandbox as the product knows it.
type Sandbox struct {
	Name, Template string
	State          SandboxState
}

// SandboxState is what a sandbox does.
type SandboxState string

const (
	Stopped  SandboxState = "Stopped"  // also one that was never started
	Starting SandboxState = "Starting" // the agent in it doesn't answer yet
	Running  SandboxState = "Running"  // the agent in it has answered
	Crashed  SandboxState = "Crashed"
	Leaving  SandboxState = "Leaving"
)

// ModelService is a Model's provider, the part `model-api`.
type ModelService interface {
	Driver

	// Address is where the model gateway sends the calls: the whole address, with its scheme. It's fixed in the driver's code, or it's the
	// provider's url. It calls nobody, and gets the provider without its credential. The gateway sends the key there only if its Secret names
	// the host. An empty address, or one that the gateway can't use, leaves the Model out.
	Address(Provider) string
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
	Address string        // where an agent sends its traces, by OTLP over http, without /v1/traces. It's at Host, and holds no secret
	Headers SecretHeaders // what the egress gateway adds to the traces that an agent sends
	// WriteOnly says that the driver tried to read with the headers, and the store refused. If it can't tell, it's false: an agent that can
	// read could see the traces of all the Org's users.
	WriteOnly bool
	// ByAddress says that the key can read, and only what's at Address keeps agents from it: it accepts new traces and nothing else. Somebody can
	// change that at any time, so the loop asks often.
	ByAddress bool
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
