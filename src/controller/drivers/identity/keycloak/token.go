package keycloak

// This file says how others use an Org's realm, as data. It calls nobody: each address is a fixed path below the provider's url.
//
//	Token           for a gateway: how to know the Org's tokens
//	SignIn          for agent-proxy: how to check a person's token
//	TokenRequests   for the identity broker: how to get a token for a gateway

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

// Token says how a gateway knows the tokens of an Org's realm. place is the Org's status.scopes.identity, which KeepOrg gave.
// It calls nobody: the issuer and its keys are at fixed paths under the provider's url.
// The audience is the gateway's, as given, in each realm.
func (*Driver) Token(p drivers.Provider, o drivers.Org, place, audience string) (drivers.Token, error) {
	if audience == "" {
		return drivers.Token{}, drivers.Refused("a gateway without an audience would accept the tokens for any other")
	}
	issuer, keys, err := issuerOf(p, o, place)
	if err != nil {
		return drivers.Token{}, err
	}
	return drivers.Token{
		Issuer:   issuer,
		Keys:     keys,
		Audience: audience,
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

// TokenRequests is how the broker gets a token for one gateway of the Org: for a user with a token exchange, and for the agent itself.
//
// The gateway is named by a client scope, which KeepAgent makes. In the parameter `audience`, 26.8.3 takes only the id of a client.
func (*Driver) TokenRequests(p drivers.Provider, o drivers.Org, place, audience string) (drivers.TokenRequests, error) {
	scope, err := scopeOf(audience)
	if err != nil {
		return drivers.TokenRequests{}, err
	}
	issuer, _, err := issuerOf(p, o, place)
	if err != nil {
		return drivers.TokenRequests{}, err
	}
	return drivers.TokenRequests{
		Address: issuer + "/protocol/openid-connect/token",
		User: drivers.TokenRequest{TokenIn: "subject_token", Form: map[string]string{
			"grant_type":         "urn:ietf:params:oauth:grant-type:token-exchange",
			"subject_token_type": "urn:ietf:params:oauth:token-type:access_token",
			"scope":              scope,
		}},
		Agent: drivers.TokenRequest{Form: map[string]string{"grant_type": "client_credentials", "scope": scope}},
	}, nil
}

// ownPlace says whether place is the realm that KeepOrg gives the Org. Another one is an old status, or somebody else's realm: nothing may trust it.
func ownPlace(o drivers.Org, place string) error {
	if place == "" || place != o.Name || place == master || !plain.MatchString(place) {
		return drivers.Refused("the Org %s has no realm of its own in Keycloak yet, so nothing accepts its tokens", o.Name)
	}
	return nil
}

// issuerOf is the issuer of the Org's realm, and the address of its keys.
func issuerOf(p drivers.Provider, o drivers.Org, place string) (issuer, keys string, err error) {
	if err := ownPlace(o, place); err != nil {
		return "", "", err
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
