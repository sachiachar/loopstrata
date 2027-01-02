package drivers

import (
	"context"
	"net/url"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

// Gateway is the parts `models` and `tools`: a gateway that stands between agents and what they call, and checks each call.
//
// The gateways' loop calls three steps, in this order (docs/CONTROLLER.md#gateways):
//
//	Accepted  --Render-->  Rendered  --Deploy-->  the gateway's copies  --Live-->  all, some or unknown
//
//	1. Render   turn the accepted rules into the product's configuration. It calls nobody
//	2. Deploy   send that configuration, and don't wait
//	3. Live     ask which configuration each copy uses. The loop repeats this until every copy has the new one
//
// Why three: a gateway runs in several copies, and a new configuration reaches one after the other. Until the last copy has it, a right that was
// taken away can still work there. So nothing counts as done before Live says `all`.
//
// Provisional: issue 33 agreed the three steps, Live's `all`, `some` and `unknown`, and the wait. The types that the steps take and give,
// Accepted and the rest, are new, and the maintainer hasn't confirmed them. Nor how a gateway checks a token, Token.
//
// Set.Has doesn't ask for this interface: the Platform's loop would then refuse each driver that the tests use as a stand-in for a gateway's
// product. The gateways' loop asks for it itself, and says WrongPart for a driver without it.
type Gateway interface {
	Driver

	// Render makes the gateway's configuration for one part, models or tools, from what was accepted.
	//
	// The same input gives the same bytes: the loop sees by the hash whether anything changed. What the driver can't enforce is left out, and
	// Rendered.Left says why. To leave something out takes a right away, and never gives one.
	Render(p Provider, in Accepted) (Rendered, error)

	// Deploy sends a configuration, and doesn't wait until the copies use it. Each object that it makes carries its owner's mark. It changes and
	// removes only its own objects, of this provider and this part.
	Deploy(ctx context.Context, p Provider, r Rendered) error

	// Live says which configuration each copy uses now. want is the one that Deploy sent. A copy that doesn't answer counts as one without it.
	Live(ctx context.Context, p Provider, want Rendered) (Live, error)
}

// ToolCallHeader is on a request to an Org's Tools that calls a tool, with the value `true`. The identity broker sets it, and never passes on one of
// the agent's. A gateway gives such a request a long time limit, and every other one, such as a list, a short one. It decides no right.
const ToolCallHeader = "Loopstrata-Tool-Call"

// Addresses is a gateway's driver that says where the gateway serves what it renders. The controller gives the addresses to the identity broker, in
// `routes-<org>` (docs/IDENTITY-BROKER.md), so the broker knows no product. loops/routes.go calls it.
//
// Provisional: issue 177 agreed that the driver says them, and not this interface.
type Addresses interface {
	Gateway

	// ModelAt is where the Org's calls of a Model go, and the path below MODEL_URL that an agent calls it at, such as chat/completions. It says
	// nothing about rights: a Model that Render left out has no route there.
	ModelAt(p Provider, org string, m Model) (call, at string, err error)

	// ToolsAt is the one MCP address of all the Org's Tools.
	ToolsAt(p Provider, org string) (string, error)
}

// --- what Render gets ---

// Accepted is all that Render needs: the rules for one part, for each Org that uses this gateway for it.
//
// The loop has checked it. Only accepted policies, Tools whose operations were found, and Agents with an identity client are here. So a driver
// needs nothing else, and doesn't look in the cluster.
//
//	Accepted
//	  Orgs        for each Org:
//	    Token       how to know its tokens
//	    Agents      what each agent may use
//	    Roles       which of the user's roles may use an operation
//	    Tools       where its Tools are
//	  Models      where the Models are, for all Orgs together
//
// The JSON names of these types are the format of the gateways' records, live-… (docs/CONTROLLER.md#what-it-stores). No secret is in them: a
// Credential gives only its Secret's name and hosts.
type Accepted struct {
	Part   string  `json:"part"`             // models or tools
	Orgs   []Rules `json:"orgs,omitempty"`   // in any order
	Models []Model `json:"models,omitempty"` // the part models: each Model that an Org's agent is granted
	// Documents is the OpenAPI document of each Tool here that has an API, by API.Hash. The controller checked it, and the hash fits its bytes.
	// An Org's team wrote its text. The records don't have it.
	Documents map[string][]byte `json:"-"`
	// ToolKeys is the key of each Tool here that names one. A driver leaves a Tool out if it says Credential and has no usable key here.
	ToolKeys []ToolKey `json:"toolKeys,omitempty"`
}

// ToolKey is the key that a Tool's backend gets in place of the user's token. A Platform admin made its Secret for the Tool's Org.
type ToolKey struct {
	Tool       types.UID  `json:"tool"`
	Header     string     `json:"header"`           // where the backend wants it, such as Authorization
	Prefix     string     `json:"prefix,omitempty"` // put before the key, such as `Bearer `
	Key        string     `json:"key"`              // the key in Credential
	Credential Credential `json:"credential"`       // only the Secret's name and hosts: see Credential.MarshalJSON
	// Version is the uid and the resourceVersion of the Secret: a new value gives a new hash. Empty if the controller can't read it: there's no such
	// Secret, or nobody allowed the controller to read it.
	Version string `json:"version,omitempty"`
}

// Rules is one Org's accepted rules.
type Rules struct {
	Org   Org   `json:"org"`
	Token Token `json:"token"`
	// Needs is the features that the Org's AccessPolicy needs, such as rate-limits. A driver without one leaves the Org out.
	Needs []string `json:"needs,omitempty"`
	// TokensPerDay is the most model tokens that all the Org's agents may use in a day, in UTC. None if 0. Only the part models has it.
	TokensPerDay int      `json:"tokensPerDay,omitempty"`
	Agents       []Rights `json:"agents,omitempty"`
	// Roles is the AccessPolicy's `roles`: for each operation `<tool>.<operation>`, the roles that may use it.
	Roles map[string][]string `json:"roles,omitempty"`
	Tools []Tool              `json:"tools,omitempty"` // the part tools
}

// Tokens is an identity driver that tells a gateway how to know an Org's tokens. The gateways' loop asks the driver of each Org's identity
// provider. An Org whose driver doesn't have it gets no rights at any gateway: NotSupported.
//
// Provisional, as Token is.
type Tokens interface {
	Identity

	// Token is how a gateway knows the Org's tokens. place is the Org's `status.scopes.identity`, which KeepOrg gave. audience is the gateway's,
	// `<the provider's audience or name>-<part>`: the loop makes it, so each driver gets the same. It's the same for the same input, and calls
	// the provider only if it must.
	Token(p Provider, o Org, place, audience string) (Token, error)
}

// Token is how the gateway knows an Org's tokens. The identity driver decides these: the gateway's driver knows no identity provider.
// Provisional: nobody has confirmed Agent and Roles. How agent-proxy checks a token is SignIn.
type Token struct {
	Issuer   string `json:"issuer,omitempty"`   // the claim iss
	Keys     string `json:"keys,omitempty"`     // the address of the issuer's keys (JWKS)
	Audience string `json:"audience,omitempty"` // this gateway's audience
	Agent    string `json:"agent,omitempty"`    // the claim that names the agent's identity client, such as azp
	Roles    string `json:"roles,omitempty"`    // the claim with the user's roles, with dots between its parts, such as realm_access.roles
}

// Rights is what one Agent is granted, its sets included.
type Rights struct {
	Name       string    `json:"name"`
	UID        types.UID `json:"uid"`
	Client     string    `json:"client"`               // the agent's identity client: what Token.Agent holds
	Models     []string  `json:"models,omitempty"`     // Models, by name
	Operations []string  `json:"operations,omitempty"` // `<tool>.<operation>`
	// Limits is what the agent may use of its Models. Only the part models has it.
	Limits Limits `json:"limits,omitzero"`
}

// Limits is an agent's limits on its model calls. A 0 is no limit. All copies of the gateway count together, and a call that can't be counted is
// refused: a driver that can't do that doesn't have the features rate-limits and budgets.
type Limits struct {
	UserRequestsPerMinute int `json:"userRequestsPerMinute,omitempty"` // for each user of the agent
	UserTokensPerDay      int `json:"userTokensPerDay,omitempty"`      // for each user of the agent. A day is in UTC
	TokensPerDay          int `json:"tokensPerDay,omitempty"`          // all users of the agent together
}

// Tool is a Tool whose operations were found.
type Tool struct {
	Name    string    `json:"name"`
	UID     types.UID `json:"uid"`
	Backend string    `json:"backend"`          // openapi, mcp, knowledge, memory or codeSandbox
	URL     string    `json:"url,omitempty"`    // the backend's address, for openapi and mcp
	ActsAs  string    `json:"actsAs,omitempty"` // user or agent
	// Credential says whether the Tool names a key for its backend.
	Credential bool `json:"credential,omitempty"`
	// Operations is each operation's name at the backend, by its name here.
	Operations map[string]string `json:"operations,omitempty"`
	// Description is what the Tool does, and Descriptions what an operation does, by its name here, if the Tool says so. An agent's model must
	// read these, and not the words that the backend has in their place.
	Description  string            `json:"description,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
	// API is where the calls of these operations go, as the security owner approved it. Only a Tool with an openapi backend has one.
	API *API `json:"api,omitempty"`
}

// API is what the OpenAPI document of a Tool says of its calls.
//
// The document can have operations that Tool.Operations doesn't. Nobody approved those: a driver must refuse a call of one.
type API struct {
	Hash   string          `json:"hash"`            // of the document: its SHA-256, in hex
	Server string          `json:"server"`          // the address of the one server. Its path can hold a token, so no message or log has it
	Calls  map[string]Call `json:"calls,omitempty"` // by the operation's name at the backend, which is its operationId
}

// Call is what an operation asks of the server.
type Call struct {
	Method string `json:"method"` // such as GET
	Path   string `json:"path"`   // as the document has it, below the server's own path
}

// Model is a Model, and the service that serves it.
type Model struct {
	Name     string    `json:"name"`
	UID      types.UID `json:"uid"`
	Upstream string    `json:"upstream"`      // its name at the service
	API      string    `json:"api,omitempty"` // the format it's called in, such as openai-chat
	Service  Service   `json:"service"`
}

// Service is a model service, as the model gateway signs in to it.
type Service struct {
	Name       string     `json:"name"`
	Driver     string     `json:"driver"`
	URL        string     `json:"url,omitempty"`     // its address. For a driver that knows it, the address in its code
	Auth       string     `json:"auth"`              // api-key, oauth or none
	Credential Credential `json:"credential"`        // only the Secret's name and hosts: see Credential.MarshalJSON
	Version    string     `json:"version,omitempty"` // the resourceVersion of its Secret: a new value gives a new hash
}

// --- what Render gives, and Deploy and Live get ---

// Rendered is a configuration, ready to send. Config and Hash hold no secret: the hash is public, in a response header.
type Rendered struct {
	Part   string // models or tools
	Config []byte // in the driver's own format. Nobody else reads it
	Hash   string // names this configuration. Another configuration, or a new value of a key, has another hash
	Left   []Left // what was left out, and why
	Keys   []Key  // what Deploy copies to the gateway, apart from Config
}

// Left is something left out of a configuration. Reason is one of docs/CONTROLLER.md#the-reasons.
//
// What is `Org <org>`, `Agent <org>/<agent>`, `Tool <org>/<tool>`, `Model <model>` or `Model <org>/<model>`. The gateways' loop finds by it whose
// it is: `Model <model>` is left out for each Org that uses it, and `Model <org>/<model>` for that Org only. An Org's record has What and Reason
// only. Message goes only to the controller's log.
type Left struct {
	What    string
	Reason  string
	Message string
}

// Key is a credential that the gateway needs, such as the key of a model service or of a Tool's backend. Deploy puts it in the gateway's own Secret.
type Key struct {
	Secret     string    // the name of the gateway's Secret
	Owner      types.UID // its owner mark
	Credential Credential
	Key        string   // the key in Credential
	To         *url.URL // where the gateway sends it: Credential must name its host
}

// --- what Live gives ---

// Live is which configuration the copies of a gateway use.
type Live struct {
	// Has is `all` if each copy has the configuration that was asked about, `some` if one or more doesn't, and `unknown` if the driver can't
	// tell. With `unknown`, Wait is how long after a deploy the loop may guess that each copy has it, and must say that it's a guess.
	Has    string
	Wait   time.Duration
	Copies []Copy
	// Left is each Tool and each Org's Model of the configuration that doesn't go live, as `Tool <org>/<tool>` or `Model <org>/<model>`, with the
	// reason. It counts only with `all`, which then means that each copy has everything else. So one Tool, such as one whose document the product
	// can't use, doesn't hold up the others. Nor does one Org's issuer that doesn't give its keys hold up another Org.
	//
	// What's here gives nobody a right. A driver may name one only once no copy lets anybody reach more of it than this configuration gives, also
	// not through an earlier configuration or document, which may not be approved any more. Until then, or if it can't tell, Has is `some`. One
	// that isn't in the configuration can't be here: that would hide that something wasn't taken away, so the loop then takes the deploy as not live.
	Left []Left
}

// Copy is one copy of a gateway.
type Copy struct {
	Name    string // such as a pod
	Version string // the product's version
	Hash    string // the configuration it uses. Empty if it didn't say
	Problem string // why not, in the driver's words
}
