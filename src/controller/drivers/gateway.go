package drivers

import (
	"context"
	"net/url"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

// Gateway is the parts `models` and `tools`: a gateway that checks each call of an agent. Issue 33 agreed its three steps, which the
// gateways' loop calls (docs/CONTROLLER.md#gateways). A deploy takes a while, and reaches one copy of the gateway after the other. So the
// loop asks Live until every copy has the new rules.
//
// Provisional: issue 33 agreed the three steps, Live's `all`, `some` and `unknown`, and the wait. The types that the steps take and give,
// Accepted and the rest, are new, and the maintainer hasn't confirmed them. Token is part of an open proposal, how a token is checked
// (docs/CONTROLLER.md#proposals-to-settle). If that's settled otherwise, these types change.
//
// Set.Has doesn't ask for this interface yet: the gateways' loop, which uses it, isn't built.
type Gateway interface {
	Driver

	// Render makes the gateway's configuration of one part from what was accepted. The same input gives the same bytes. What the driver can't
	// enforce is left out, with the reason. Leaving out takes rights away, and never gives one.
	Render(p Provider, in Accepted) (Rendered, error)

	// Deploy sends a configuration, and doesn't wait until the copies use it. Each object it makes carries its owner's mark. It changes and
	// removes only its own objects of this provider and part.
	Deploy(ctx context.Context, p Provider, r Rendered) error

	// Live says which configuration each copy uses. A copy that doesn't answer doesn't have want.
	Live(ctx context.Context, p Provider, want Rendered) (Live, error)
}

// Accepted is what the gateways' loop gives a gateway's driver: the rules that were accepted for one part, for each Org that uses the
// provider for it. Only accepted policies, Tools whose operations were found, and Agents with an identity client are here.
type Accepted struct {
	Part   string  // models or tools
	Orgs   []Rules // in any order
	Models []Model // the part models: each Model that an Org's agent is granted
}

// Rules is one Org's accepted rules.
type Rules struct {
	Org   Org
	Token Token
	// Needs is the features that the Org's AccessPolicy needs, such as rate-limits. A driver without one leaves the Org out.
	Needs  []string
	Agents []Rights
	// Roles is the AccessPolicy's `roles`: for each operation `<tool>.<operation>`, the roles that may use it.
	Roles map[string][]string
	Tools []Tool // the part tools
}

// Token is how the gateway knows an Org's tokens. The identity driver decides these: the gateway's driver knows no identity provider.
// Provisional: Agent and Roles say how a token is checked, which is an open proposal (docs/CONTROLLER.md#proposals-to-settle).
type Token struct {
	Issuer   string // the claim iss
	Keys     string // the address of the issuer's keys (JWKS)
	Audience string // this gateway's audience
	Agent    string // the claim that names the agent's identity client, such as azp
	Roles    string // the claim with the user's roles, with dots between its parts, such as realm_access.roles
}

// Rights is what one Agent is granted, its sets included.
type Rights struct {
	Name       string
	UID        types.UID
	Client     string   // the agent's identity client: what Token.Agent holds
	Models     []string // Models, by name
	Operations []string // `<tool>.<operation>`
}

// Tool is a Tool whose operations were found.
type Tool struct {
	Name    string
	UID     types.UID
	Backend string // openapi, mcp, knowledge, memory or codeSandbox
	URL     string // the backend's address, for openapi and mcp
	ActsAs  string // user or agent
	// Credential says whether the Tool names a key for its backend.
	Credential bool
	// Operations is each operation's name at the backend, by its name here.
	Operations map[string]string
}

// Model is a Model, and the service that serves it.
type Model struct {
	Name     string
	UID      types.UID
	Upstream string // its name at the service
	API      string // the format it's called in, such as openai-chat
	Service  Service
}

// Service is a model service, as the model gateway signs in to it.
type Service struct {
	Name       string
	Driver     string
	URL        string // its address. For a driver that knows it, the address in its code
	Auth       string // api-key, oauth or none
	Credential Credential
	Version    string // the resourceVersion of its Secret: a new value gives a new hash
}

// Rendered is a configuration. Config and Hash hold no secret: the hash is public, in a response header.
type Rendered struct {
	Part   string
	Config []byte
	Hash   string
	Left   []Left // what was left out, and why
	Keys   []Key  // what Deploy copies to the gateway, apart from Config
}

// Left is something left out of a configuration. Reason is one of docs/CONTROLLER.md#the-reasons.
type Left struct {
	What    string // such as `Tool acme/orders`
	Reason  string
	Message string
}

// Key is a credential that the gateway needs, such as a model service's key. Deploy puts it in the gateway's own Secret.
type Key struct {
	Secret     string    // the name of the gateway's Secret
	Owner      types.UID // its owner mark
	Credential Credential
	Key        string   // the key in Credential
	To         *url.URL // where the gateway sends it: Credential must name its host
}

// Live is which configuration the copies of a gateway use.
type Live struct {
	// Has is `all` if each copy has the configuration that was asked about, `some` if one or more doesn't, and `unknown` if the driver can't
	// tell. With `unknown`, Wait is how long after a deploy the loop may guess that each copy has it, and must say that it's a guess.
	Has    string
	Wait   time.Duration
	Copies []Copy
}

// Copy is one copy of a gateway.
type Copy struct {
	Name    string // such as a pod
	Version string // the product's version
	Hash    string // the configuration it uses. Empty if it didn't say
	Problem string // why not, in the driver's words
}
