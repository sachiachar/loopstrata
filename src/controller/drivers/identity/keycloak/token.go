package keycloak

import (
	"net/url"

	"loopstrata.org/controller/drivers"
)

// The claims of a Keycloak access token that a gateway reads. agent-proxy reads the roles too.
const (
	// agentClaim is the client that asked for the token. After a token exchange, that's the agent's client.
	agentClaim = "azp"
	// rolesClaim holds the user's realm roles. An Org's roles are realm roles: KeepOrg makes them so.
	rolesClaim = "realm_access.roles"
)

// Token says how a gateway of a part knows the tokens of an Org's realm. place is the Org's status.scopes.identity, which KeepOrg gave.
// It calls nobody: the issuer and its keys are at fixed paths under the provider's url.
//
// The audience is `loopstrata-<part>`, the same in each realm. Provisional: the Platform's provider of a gateway has an `audience` of its
// own, and this method isn't told that provider (docs/CONTROLLER.md#gateways).
func (*Driver) Token(p drivers.Provider, o drivers.Org, place, part string) (drivers.Token, error) {
	if part != "models" && part != "tools" {
		return drivers.Token{}, &drivers.Error{Reason: "NotSupported", Message: "Keycloak's driver gives tokens for the parts models and tools only"}
	}
	issuer, keys, err := issuerOf(p, o, place)
	if err != nil {
		return drivers.Token{}, err
	}
	return drivers.Token{
		Issuer:   issuer,
		Keys:     keys,
		Audience: "loopstrata-" + part,
		Agent:    agentClaim,
		Roles:    rolesClaim,
	}, nil
}

// SignIn says how `agent-proxy` checks a token of the Org's realm. Each Org has a realm, so the issuer names the Org.
//
// A client's own token has the name of its service account, service-account-<client>. A person with such a name is refused too. A token without
// a name is refused, since the expression then fails.
func (*Driver) SignIn(p drivers.Provider, o drivers.Org, place string) (drivers.SignIn, error) {
	issuer, keys, err := issuerOf(p, o, place)
	if err != nil {
		return drivers.SignIn{}, err
	}
	return drivers.SignIn{
		Issuer:     issuer,
		Keys:       keys,
		Algorithms: []string{"RS256"}, // a realm's default
		Org:        drivers.SignInOf{From: "claims.iss", Is: issuer},
		User:       "claims.sub",
		Roles:      "claims." + rolesClaim,
		Person:     "!claims.preferred_username.startsWith('service-account-')",
	}, nil
}

// issuerOf is the issuer of the Org's realm, and the address of its keys.
func issuerOf(p drivers.Provider, o drivers.Org, place string) (issuer, keys string, err error) {
	// KeepOrg gives the Org the realm of its name. Another place is an old status, or somebody else's realm: nothing may trust it.
	if place == "" || place != o.Name || place == master || !plain.MatchString(place) {
		return "", "", drivers.Refused("the Org %s has no realm of its own in Keycloak yet, so nothing accepts its tokens", o.Name)
	}
	base, err := url.Parse(p.URL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil ||
		base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || base.Opaque != "" {
		// Not the error itself: it has the whole address.
		return "", "", drivers.Refused("Keycloak's url can't be used as the start of an issuer: give its address with https or http, and its path if it has one")
	}
	realm := base.JoinPath("realms", place)
	return realm.String(), realm.JoinPath("protocol", "openid-connect", "certs").String(), nil
}
