package keycloak

// This file keeps the client of each Agent: its account in the Org's realm.
//
// A client gets a token for a gateway by asking for a client scope. That's Keycloak's word for a named set of claims. So there are two kinds of
// objects here:
//
//	client `agent-<org>--<agent>-<part of the uid>`   one for each Agent. It may ask for the scopes of its Org's gateways, and for no others
//	client scope `loopstrata-<audience>`              one for each gateway. It puts the gateway's audience in the token
//
// A part of the uid is in the client's name. So an Agent that's deleted and made again has a client with another name, and a rule for the old
// one never holds for the new one.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
)

const (
	// agentMark is a client's attribute with its Agent's uid. The attribute `mark` beside it has the Org's.
	agentMark = "loopstrata.org/agent"
	// exchange lets a client exchange a token.
	exchange = "standard.token.exchange.enabled"
	// ownScope is a client scope that Keycloak gives each client with a service account. It adds the client's id to the client's own tokens.
	ownScope = "service_account"
	// page is how many clients one call asks for. One takes about 1 KB.
	page = 100
)

// oidcClient is a client, as far as the driver sets it.
type oidcClient struct {
	ID       string `json:"id,omitempty"` // Keycloak's own, and not the name in a token
	ClientID string `json:"clientId"`
	Secret   string `json:"secret,omitempty"`
	Enabled  bool   `json:"enabled"`
	clientSettings
	Attributes     map[string]string `json:"attributes"`
	DefaultScopes  []string          `json:"defaultClientScopes"`
	OptionalScopes []string          `json:"optionalClientScopes"`
	Mappers        []mapper          `json:"protocolMappers,omitempty"`
}

// clientSettings let the client get tokens with its secret, and in no other way.
type clientSettings struct {
	Public         bool   `json:"publicClient"`
	Authenticator  string `json:"clientAuthenticatorType"`
	ServiceAccount bool   `json:"serviceAccountsEnabled"`
	Standard       bool   `json:"standardFlowEnabled"`
	Implicit       bool   `json:"implicitFlowEnabled"`
	Password       bool   `json:"directAccessGrantsEnabled"`
	// FullScope lets a token have all the user's realm roles, and the gateway reads those. No client role gets in: nothing maps them.
	FullScope bool `json:"fullScopeAllowed"`
}

var tokensOnly = clientSettings{Authenticator: "client-secret", ServiceAccount: true, FullScope: true}

// clientScope is a client scope, with its mappers: what it puts in a token.
type clientScope struct {
	ID         string            `json:"id,omitempty"`
	Name       string            `json:"name"`
	Protocol   string            `json:"protocol"`
	Attributes map[string]string `json:"attributes"`
	Mappers    []mapper          `json:"protocolMappers"`
}

// mapper puts one claim in a token.
type mapper struct {
	ID       string            `json:"id,omitempty"`
	Name     string            `json:"name"`
	Protocol string            `json:"protocol"`
	Kind     string            `json:"protocolMapper"`
	Config   map[string]string `json:"config"`
}

// same compares what two mappers do. Keycloak adds settings that are off.
func (m mapper) same(o mapper) bool {
	on := func(c map[string]string) map[string]string {
		c = maps.Clone(c)
		maps.DeleteFunc(c, func(_, v string) bool { return v == "" || v == "false" })
		return c
	}
	return m.Name == o.Name && m.Protocol == o.Protocol && m.Kind == o.Kind && maps.Equal(on(m.Config), on(o.Config))
}

// mappersFor is all that a token for a gateway has besides the issuer, the client and the times: the audience, the user's id and realm roles.
func mappersFor(audience string) []mapper {
	const oidc = "openid-connect"
	return []mapper{
		{Name: "audience", Protocol: oidc, Kind: "oidc-audience-mapper", Config: map[string]string{"included.custom.audience": audience, "access.token.claim": "true"}},
		{Name: "user", Protocol: oidc, Kind: "oidc-sub-mapper", Config: map[string]string{"access.token.claim": "true"}},
		{Name: "roles", Protocol: oidc, Kind: "oidc-usermodel-realm-role-mapper", Config: map[string]string{
			"claim.name": rolesClaim, "jsonType.label": "String", "multivalued": "true", "access.token.claim": "true"}},
	}
}

// scopeText is what a client scope's name can have in it.
var scopeText = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]{1,255}$`)

// scopeOf is the client scope that a client asks for to get a token for a gateway.
func scopeOf(audience string) (string, error) {
	if audience == "" {
		return "", drivers.Refused("a token without an audience would be for no gateway")
	}
	scope := "loopstrata-" + audience
	if !scopeText.MatchString(scope) {
		return "", drivers.Refused("Keycloak can't have a client scope for a gateway's audience: give the gateway's provider an audience of at most 200 letters, digits and signs, without a space, a quotation mark or a backslash")
	}
	return scope, nil
}

// clientID is the client's name in tokens. It has a part of the Agent's uid in it: a gateway or a user's token that names an earlier Agent's client
// never means this one. No Org or Agent has `--` in its name.
func clientID(o drivers.Org, a drivers.Agent) string { return agentsOf(o) + marked(a) }

// agentsOf is how the names of all the Org's clients start.
func agentsOf(o drivers.Org) string { return "agent-" + o.Name + "--" }

// marked is an Agent's name with part of its uid.
func marked(a drivers.Agent) string { return drivers.Org(a).Marked() }

// agent is whose client it is, if it's one that the driver made for an Agent of this Org.
func (c oidcClient) agent(o drivers.Org) (a drivers.Agent, ours bool) {
	a.UID = types.UID(c.Attributes[agentMark])
	rest, ok := strings.CutPrefix(c.ClientID, agentsOf(o))
	if !ok || a.UID == "" || o.UID == "" || c.Attributes[mark] != string(o.UID) {
		return a, false
	}
	a.Name, ok = strings.CutSuffix(rest, marked(a)) // without a name, that's `-` and the part of the uid
	return a, ok && a.Name != ""
}

// KeepAgent gives an Agent a client of its own in the Org's realm.
//
// The order of the steps matters. A stop between two writes leaves a client that can do less than it should, and never more.
func (d *Driver) KeepAgent(ctx context.Context, p drivers.Provider, o drivers.Org, place string, a drivers.Agent, audiences []string, renew bool) (drivers.AgentClient, error) {
	var none drivers.AgentClient
	// Look at the input before anything is written.
	if a.Name == "" || a.UID == "" {
		return none, drivers.Refused("an Agent without a name or a uid gets no client")
	}
	for _, audience := range audiences {
		if _, err := scopeOf(audience); err != nil {
			return none, err
		}
	}

	// 1. Sign in. The realm must still be the Org's.
	s, err := d.inRealm(ctx, p, o, place)
	if err != nil {
		return none, err
	}
	// 2. Find the Agent's client, and delete those of earlier Agents with its name.
	mine, err := s.findClient(ctx, o, a)
	if err != nil {
		return none, err
	}
	id := clientID(o, a)
	if mine != nil && !mine.Enabled {
		return none, drivers.Refused("somebody switched off the client %s in Keycloak, and the controller doesn't switch it on again: do that there, or delete the client to get a new one", id)
	}
	// 3. Each gateway needs its client scope before a client can have it.
	scopes, wanted, err := s.keepScopes(ctx, o, audiences)
	if err != nil {
		return none, err
	}
	// 4. Make the client if there's none.
	if mine == nil {
		renew = false // its secret is new too
		if mine, err = s.makeClient(ctx, o, a, wanted); err != nil {
			return none, err
		}
	}
	// 5. Correct what somebody changed.
	if err := s.keepClient(ctx, o, *mine, scopes, wanted); err != nil {
		return none, err
	}
	// 6. Get its secret.
	secret, err := s.secretOf(ctx, o, *mine, renew)
	if err != nil {
		return none, err
	}
	return drivers.AgentClient{ID: id, Audience: id, Secret: drivers.SecretText(secret)}, nil
}

// findClient gives the Agent's client, or nil if there's none. It deletes each client of an earlier Agent with the same name: its secret stops now.
// A client that has the Agent's name for one, and not its marks, is NotOurs.
func (s session) findClient(ctx context.Context, o drivers.Org, a drivers.Agent) (mine *oidcClient, err error) {
	there, err := s.clients(ctx, o, agentsOf(o)+a.Name+"-")
	if err != nil {
		return nil, err
	}
	id := clientID(o, a)
	for _, c := range there {
		switch whose, ours := c.agent(o); {
		case ours && whose == a:
			mine = &c
		case ours && whose.Name == a.Name: // the same name and another uid: an earlier Agent's
			if err := s.removeClient(ctx, o, c); err != nil {
				return nil, err
			}
		case c.ClientID == id:
			return nil, notOurClient(id, o, a)
		}
	}
	return mine, nil
}

// secretOf gives a client's secret. It makes a new one if that's asked for, or if there's none: a client that somebody made public for a while has
// lost its secret.
func (s session) secretOf(ctx context.Context, o drivers.Org, c oidcClient, renew bool) (string, error) {
	secret := c.Secret
	if renew || secret == "" {
		var got struct{ Value string }
		if _, err := s.admin(ctx, http.MethodPost, "to renew the secret of client "+c.ClientID, nil, &got, "realms", o.Name, "clients", c.ID, "client-secret"); err != nil {
			return "", err
		}
		secret = got.Value
	}
	if secret == "" {
		return "", drivers.Refused("Keycloak gives no secret for client %s", c.ClientID)
	}
	return secret, nil
}

// RemoveAgent deletes the Agent's client, and with it the client's secret. Tokens that it got are good until they end.
func (d *Driver) RemoveAgent(ctx context.Context, p drivers.Provider, o drivers.Org, place string, a drivers.Agent) error {
	s, err := d.inRealm(ctx, p, o, place)
	if err != nil {
		return err
	}
	id := clientID(o, a)
	there, err := s.clients(ctx, o, id)
	if err != nil {
		return err
	}
	for _, c := range there {
		if c.ClientID != id {
			continue
		}
		if whose, ours := c.agent(o); !ours || whose != a {
			return notOurClient(id, o, a)
		}
		return s.removeClient(ctx, o, c)
	}
	return nil
}

// Agents is the Agents that have a client in the Org's realm.
func (d *Driver) Agents(ctx context.Context, p drivers.Provider, o drivers.Org, place string) ([]drivers.Agent, error) {
	s, err := d.inRealm(ctx, p, o, place)
	if err != nil {
		return nil, err
	}
	there, err := s.clients(ctx, o, agentsOf(o))
	if err != nil {
		return nil, err
	}
	var all []drivers.Agent
	for _, c := range there {
		if a, ours := c.agent(o); ours {
			all = append(all, a)
		}
	}
	return all, nil
}

// notOurClient is NotOurs for a client. It names both marks, since a client has two.
func notOurClient(id string, o drivers.Org, a drivers.Agent) error {
	return &drivers.Error{Reason: "NotOurs", Message: fmt.Sprintf("the client %s in realm %s has another owner, or none. It was left as it is. Its attribute %s must be %s, and %s must be %s",
		id, o.Name, mark, o.UID, agentMark, a.UID)}
}

// inRealm signs in, and checks that the realm is still the Org's.
func (d *Driver) inRealm(ctx context.Context, p drivers.Provider, o drivers.Org, place string) (session, error) {
	if err := ownPlace(o, place); err != nil {
		return session{}, err
	}
	s, there, _, err := d.lookTwice(ctx, p, o.Name)
	if err != nil {
		return s, err
	}
	return s, there.of(o)
}

// clients is the realm's clients with a name that starts so. Keycloak finds the text anywhere in a name, and in any case.
func (s session) clients(ctx context.Context, o drivers.Org, start string) ([]oidcClient, error) {
	var all []oidcClient
	for first := 0; ; first += page {
		var some []oidcClient
		query := url.Values{"clientId": {start}, "search": {"true"}, "first": {strconv.Itoa(first)}, "max": {strconv.Itoa(page)}}
		if _, err := s.adminWith(ctx, http.MethodGet, "to read the clients of realm "+o.Name, query, nil, &some, "realms", o.Name, "clients"); err != nil {
			return nil, err
		}
		for _, c := range some {
			if strings.HasPrefix(c.ClientID, start) {
				all = append(all, c)
			}
		}
		if len(some) < page {
			return all, nil
		}
	}
}

// makeClient makes it with its marks, in one write. Keycloak chooses the secret.
func (s session) makeClient(ctx context.Context, o drivers.Org, a drivers.Agent, scopes []string) (*oidcClient, error) {
	id := clientID(o, a)
	status, err := s.admin(ctx, http.MethodPost, "to make client "+id, oidcClient{
		ClientID: id, Enabled: true, clientSettings: tokensOnly,
		Attributes: map[string]string{mark: string(o.UID), agentMark: string(a.UID), exchange: "true"},
		// Without the realm's default scopes. They would add names, mail addresses and rights over Keycloak to each token.
		DefaultScopes: []string{}, OptionalScopes: scopes,
	}, nil, "realms", o.Name, "clients")
	if status == http.StatusConflict {
		// Keycloak says the same if the client's account can't be made.
		return nil, drivers.TryAgain("Keycloak refuses to make client %s. Perhaps somebody makes it just now. If this stays, look in realm %s for a user with the name service-account-%s", id, o.Name, id)
	}
	if err != nil {
		return nil, err
	}
	there, err := s.clients(ctx, o, id)
	if err != nil {
		return nil, err
	}
	for _, c := range there {
		if whose, ours := c.agent(o); ours && whose == a {
			return &c, nil
		}
	}
	return nil, drivers.TryAgain("Keycloak doesn't show client %s yet", id)
}

// removeClient deletes a client. One that's gone already is no error.
func (s session) removeClient(ctx context.Context, o drivers.Org, c oidcClient) error {
	status, err := s.admin(ctx, http.MethodDelete, "to remove client "+c.ClientID, nil, nil, "realms", o.Name, "clients", c.ID)
	if status == http.StatusNotFound { // gone meanwhile
		return nil
	}
	return err
}

// keepScopes makes a client scope for each audience, with the Org's mark. It gives two things:
//
//	ids      the ids of all the realm's client scopes, by their names. Keycloak links a scope to a client by its id
//	wanted   the names of the scopes for these audiences
func (s session) keepScopes(ctx context.Context, o drivers.Org, audiences []string) (ids map[string]string, wanted []string, err error) {
	there, err := s.scopes(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	made := false
	wanted = []string{} // not nil: Keycloak would give a client without a list the realm's own
	for _, audience := range slices.Compact(slices.Sorted(slices.Values(audiences))) {
		name, err := scopeOf(audience)
		if err != nil {
			return nil, nil, err
		}
		wanted = append(wanted, name)
		old, ok := there[name]
		switch {
		case ok && old.Attributes[mark] != string(o.UID):
			return nil, nil, drivers.NotOurs("client scope "+name+" in realm "+o.Name, o.UID)
		case ok:
			err = s.keepMappers(ctx, o, "client scope "+name, old.Mappers, mappersFor(audience), "client-scopes", old.ID)
		default:
			made = true
			err = s.makeScope(ctx, o, name, audience)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	if made { // read them again, for the ids of the new ones
		if there, err = s.scopes(ctx, o); err != nil {
			return nil, nil, err
		}
	}
	ids = map[string]string{}
	for name, c := range there {
		ids[name] = c.ID
	}
	return ids, wanted, nil
}

// scopes is the realm's client scopes, by their names.
func (s session) scopes(ctx context.Context, o drivers.Org) (map[string]clientScope, error) {
	var there []clientScope
	_, err := s.admin(ctx, http.MethodGet, "to read the client scopes of realm "+o.Name, nil, &there, "realms", o.Name, "client-scopes")
	byName := map[string]clientScope{}
	for _, c := range there {
		byName[c.Name] = c
	}
	return byName, err
}

// makeScope makes the client scope of one audience, with its mark and its mappers, in one write.
func (s session) makeScope(ctx context.Context, o drivers.Org, name, audience string) error {
	status, err := s.admin(ctx, http.MethodPost, "to make client scope "+name, clientScope{Name: name, Protocol: "openid-connect",
		Attributes: map[string]string{mark: string(o.UID), "include.in.token.scope": "false"}, Mappers: mappersFor(audience)}, nil, "realms", o.Name, "client-scopes")
	if status == http.StatusConflict {
		return drivers.TryAgain("somebody makes client scope %s just now: the controller looks again whose it is", name)
	}
	return err
}

// keepClient takes away what the client shouldn't have, and only then gives it what's missing. For a client that's as it should be, it writes
// nothing. ids and wanted are what keepScopes gave.
func (s session) keepClient(ctx context.Context, o drivers.Org, c oidcClient, ids map[string]string, wanted []string) error {
	if err := s.keepMappers(ctx, o, "client "+c.ClientID, c.Mappers, nil, "clients", c.ID); err != nil {
		return err
	}
	// link gives the client a scope with PUT, or takes it away with DELETE.
	link := func(method, kind, scope string) error {
		id, ok := ids[scope]
		if !ok {
			return drivers.TryAgain("the client scope %s went away just now", scope)
		}
		_, err := s.admin(ctx, method, "to change the client scopes of client "+c.ClientID, nil, nil, "realms", o.Name, "clients", c.ID, kind, id)
		return err
	}
	// Take away: a default scope is in every token, also if nobody asks for it.
	for _, scope := range c.DefaultScopes {
		if scope != ownScope {
			if err := link(http.MethodDelete, "default-client-scopes", scope); err != nil {
				return err
			}
		}
	}
	for _, scope := range c.OptionalScopes {
		if !slices.Contains(wanted, scope) {
			if err := link(http.MethodDelete, "optional-client-scopes", scope); err != nil {
				return err
			}
		}
	}
	// Put the settings back, if somebody changed them.
	if c.clientSettings != tokensOnly || c.Attributes[exchange] != "true" {
		// Without a list, Keycloak leaves the client's scopes and its other attributes as they are.
		if _, err := s.admin(ctx, http.MethodPut, "to change client "+c.ClientID, struct {
			clientSettings
			Attributes map[string]string `json:"attributes"`
		}{tokensOnly, map[string]string{exchange: "true"}}, nil, "realms", o.Name, "clients", c.ID); err != nil {
			return err
		}
	}
	// Give: the client may ask for these.
	for _, scope := range wanted {
		if !slices.Contains(c.OptionalScopes, scope) {
			if err := link(http.MethodPut, "optional-client-scopes", scope); err != nil {
				return err
			}
		}
	}
	return nil
}

// keepMappers leaves exactly these mappers on a client or a client scope. path is where that is in the realm.
func (s session) keepMappers(ctx context.Context, o drivers.Org, of string, there, want []mapper, path ...string) error {
	at := append(append([]string{"realms", o.Name}, path...), "protocol-mappers", "models")
	for _, m := range there {
		if !slices.ContainsFunc(want, m.same) {
			if status, err := s.admin(ctx, http.MethodDelete, "to remove a mapper of "+of, nil, nil, append(slices.Clone(at), m.ID)...); err != nil && status != http.StatusNotFound {
				return err
			}
		}
	}
	for _, m := range want {
		if !slices.ContainsFunc(there, m.same) {
			if _, err := s.admin(ctx, http.MethodPost, "to make a mapper of "+of, m, nil, at...); err != nil {
				return err
			}
		}
	}
	return nil
}
