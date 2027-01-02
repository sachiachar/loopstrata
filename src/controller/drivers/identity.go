package drivers

import (
	"context"
	"fmt"
	"io"

	"k8s.io/apimachinery/pkg/types"
)

// Identity is the part `identity`: the product where people sign in, and where each agent has an account.
//
// The controller calls it in this order:
//
//	KeepOrg                     the Org gets its place. All else is inside that place
//	KeepAgent                   each agent gets its account there, which is called a client
//	SignIn, TokenRequests       how others use the place, as data: agent-proxy and the identity broker know no product
//	Agents, RemoveAgent         the client of an agent that's gone is found and deleted
//	RemoveOrg                   the Org is gone, and its place with it
//
// A gateway needs to know the Org's tokens too. That's Tokens, in gateway.go.
type Identity interface {
	Driver

	// KeepOrg gives an Org its place at the product, such as a realm of Keycloak. The place has exactly these roles: a missing one is made, and
	// any other goes.
	//
	// It returns the name or the id of the place. The controller writes that in the Org's `status.scopes.identity`, and gives it to the other
	// methods as `place`. The driver chooses it, so nobody else works it out.
	//
	// A place with another mark, or none, stays as it is: NotOurs. So the place and its mark must be made in one write. After a stop between
	// two writes, there would be a place that's nobody's.
	KeepOrg(ctx context.Context, p Provider, o Org, roles []string) (place string, err error)

	// RemoveOrg deletes an Org's place, with all its users, roles and clients. Nobody can undo that. It's nil if there's none.
	//
	// A place with another mark, or none, stays as it is, as in KeepOrg: NotOurs. So the driver reads the mark just before it deletes.
	RemoveOrg(ctx context.Context, p Provider, o Org) error

	// SignIn says how `agent-proxy` checks a token of the Org's users.
	//
	// It only works out the answer, and calls nobody: the Org's loop asks it also while the product is down. The same input gives the same
	// answer. It gets the provider without its key.
	SignIn(p Provider, o Org, place string) (SignIn, error)

	// KeepAgent gives an Agent its client, with the marks of the Org and of the Agent. The client can get tokens for exactly these audiences,
	// which are the Org's gateways: any other is taken away.
	//
	// What can be there already:
	//
	//	the Agent's own client                            it's corrected where that's needed
	//	one of an earlier Agent with the same name        it's deleted, and never used again. The new one has another id
	//	one with another mark, or none                    it stays as it is: NotOurs
	//	one that somebody switched off                    it stays off: Refused
	//
	// The caller must have read the Agent from the API server just now. With an old copy of it, the second row would delete the newer Agent's
	// client.
	//
	// renew asks for a new secret, and the old one stops. Ask for it only if the Secret in the broker's namespace is gone. Without renew, the
	// secret can also be another one, if somebody changed the client. So the caller compares it each time.
	KeepAgent(ctx context.Context, p Provider, o Org, place string, a Agent, audiences []string, renew bool) (AgentClient, error)

	// RemoveAgent deletes an Agent's client. It's nil if there's none. One with another mark stays, as in KeepAgent: NotOurs.
	RemoveAgent(ctx context.Context, p Provider, o Org, place string, a Agent) error

	// Agents lists the Agents that have a client with the Org's mark. The caller compares the list with the Agents in the cluster, and removes the
	// clients of those that are gone.
	Agents(ctx context.Context, p Provider, o Org, place string) ([]Agent, error)

	// TokenRequests says how the identity broker gets a token for one gateway, which audience names. Like SignIn, it calls nobody, and gets the
	// provider without its key.
	TokenRequests(p Provider, o Org, place, audience string) (TokenRequests, error)
}

// Agent is the owner of a client. As with an Org, the uid is the mark.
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

// Format is what fmt calls, for every verb. So no log line or error can have the value by mistake.
func (SecretText) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "(a secret)") }

// MarshalJSON is the same for JSON.
func (SecretText) MarshalJSON() ([]byte, error) { return []byte(`"(a secret)"`), nil }

// TokenRequests is two requests as data. The broker sends them as they are, so it knows no product. docs/DRIVERS.md#token-requests has an example.
//
// Each is a POST of a form to Address. The broker signs in with the agent's client, by HTTP Basic (client_secret_basic, RFC 6749, 2.3.1). The
// answer is JSON, with `access_token` and `expires_in`.
type TokenRequests struct {
	Address string       `json:"address"`
	User    TokenRequest `json:"user"`  // a person asked the agent for something: the token is for that person, through this agent
	Agent   TokenRequest `json:"agent"` // nobody asked: the token is for the agent itself
}

// TokenRequest is one of the two.
type TokenRequest struct {
	Form map[string]string `json:"form"`
	// TokenIn is the field that the user's token goes in. It's empty if there's no user.
	TokenIn string `json:"tokenIn,omitempty"`
}

// SignIn is how to check a user's token, as data, so that `agent-proxy` knows no product (docs/AGENT-PROXY.md#tokens). The JSON names are the
// format of the record signin-<org>.
//
// From, User, Roles and Person are expressions in CEL, a small language for conditions. `claims` is the token's content, so `claims.sub` is
// its claim `sub`. An expression that fails refuses the token.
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
