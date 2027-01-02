// Package keycloak is the driver for Keycloak, where people sign in. docs/DRIVERS.md has the contract, and the skill driver-keycloak what to
// set up there, and what to watch out for. It was tested with 26.8.4.
//
// # What it makes
//
//	in Loopstrata       in Keycloak
//	an Org              a realm with the Org's name. The attribute `loopstrata.org/owner` has the Org's uid: the owner mark
//	a role of the Org   a role of that realm
//	an Agent            a client in that realm, with a second mark for the Agent
//	a gateway           a client scope: who asks for it gets a token for that gateway
//
// # Where to look
//
//	keycloak.go   the realm and its roles. At the end: how the driver signs in and calls Keycloak
//	agents.go     the client of each Agent
//	token.go      how the realm's tokens are checked, and how the identity broker gets them. It calls nobody
//
// # How each method works
//
//  1. sign in with the controller's own client, which is in Keycloak's realm `master`
//  2. read what's there
//  3. compare the owner mark. With another mark, or none, stop: NotOurs
//  4. write only what differs
package keycloak

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"loopstrata.org/controller/drivers"
)

const (
	// mark is the realm's attribute with its Org's uid. Whoever has manage-realm in that realm can change it, so no person of an Org may have that.
	mark = "loopstrata.org/owner"
	// master is the realm of Keycloak's own admins, and of the controller's client.
	master = "master"

	// longestCall ends one call. A step of a loop needs three, and one more for each role that changes.
	longestCall = 4 * time.Second
	// longestAnswer is far more than a realm or a list of 1,000 roles takes.
	longestAnswer = 1 << 20
	// settle is the time between two looks at a realm that could be a new one. On an idle Keycloak, the rights came within 0.2 seconds.
	settle = time.Second
)

// Driver is the driver. New makes it. It keeps no token: each step signs in again.
type Driver struct{ client *http.Client }

var _ drivers.Identity = (*Driver)(nil)

// New makes the driver, with an HTTP client that follows no redirect: a key must not go to an address that nobody gave.
func New() *Driver {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // a proxy could read what goes to an http address, and no Secret names it
	// A new connection after a call that took too long. HTTP/2 would go on with the old one, also if the other end is gone.
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	// The clone still offers HTTP/2 when a TLS connection starts. Then the server chooses it, and no call gets an answer.
	t.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
	return &Driver{&http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Hosts is none: the credential and the tokens go to the host of the provider's url only.
func (*Driver) Hosts(drivers.Provider) []string { return nil }

// Check signs in, and asks for what everybody with the role create-realm may see of a realm that isn't theirs.
func (d *Driver) Check(ctx context.Context, p drivers.Provider) error {
	s, err := d.signIn(ctx, p)
	if err != nil {
		return err
	}
	_, err = s.admin(ctx, http.MethodGet, "to use its admin API", nil, nil, "realms", master)
	return err
}

// realm is a realm, as far as the driver reads it.
type realm struct {
	ID          string            `json:"id"` // only in a realm that the controller has rights over
	Attributes  map[string]string `json:"attributes"`
	DefaultRole role              `json:"defaultRole"`
}

// role is a role of a realm.
type role struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// builtIn is the roles that Keycloak makes in each realm, and needs itself.
func builtIn(realm string) []string {
	return []string{"offline_access", "uma_authorization", "default-roles-" + realm}
}

// nameTaken is the error for an Org's role with the name of one of Keycloak's own.
func nameTaken(role string) error {
	return drivers.Refused("Keycloak has a role %s of its own in each realm: give the Org's role another name", role)
}

// KeepOrg gives an Org the realm of its name, with these roles. Keycloak gives whoever makes a realm all rights over it, and no rights over any
// other.
func (d *Driver) KeepOrg(ctx context.Context, p drivers.Provider, o drivers.Org, roles []string) (string, error) {
	if o.Name == master {
		return "", drivers.Refused("Keycloak's own admins are in the realm %s, so no Org can have that name", master)
	}
	for _, r := range builtIn(o.Name) {
		if slices.Contains(roles, r) {
			return "", nameTaken(r)
		}
	}
	s, there, status, err := d.lookTwice(ctx, p, o.Name)
	// There's no such realm: make it, with its mark and its roles.
	if status == http.StatusNotFound {
		if err := s.makeRealm(ctx, o, roles); err != nil {
			return "", err
		}
		return o.Name, nil
	}
	if err != nil {
		return "", err
	}
	// There's one. It must be this Org's. Then only its roles can need a change.
	if err := there.of(o); err != nil {
		return "", err
	}
	if err := s.keepRoles(ctx, o.Name, there.DefaultRole.ID, roles); err != nil {
		return "", err
	}
	return o.Name, nil
}

// RemoveOrg deletes the Org's realm, with its users, roles and clients. Keycloak keeps no copy. Tokens that it gave are good until they end, but
// nobody finds the realm's keys any more.
func (d *Driver) RemoveOrg(ctx context.Context, p drivers.Provider, o drivers.Org) error {
	if o.Name == master {
		return drivers.Refused("Keycloak's own admins are in the realm %s, so it's never deleted", master)
	}
	s, there, status, err := d.lookTwice(ctx, p, o.Name)
	if status == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if err := there.of(o); err != nil {
		return err
	}
	status, err = s.admin(ctx, http.MethodDelete, "to delete realm "+o.Name, nil, nil, "realms", o.Name)
	if status == http.StatusNotFound { // gone meanwhile
		return nil
	}
	return err
}

// of is nil if the realm is the Org's, and NotOurs if it isn't, or if nobody can say.
func (r realm) of(o drivers.Org) error {
	if r.ID == "" {
		return &drivers.Error{Reason: "NotOurs", Message: fmt.Sprintf("the controller has no rights over realm %s, so it can't see whose it is. It was left as it is. "+
			"To give it to the Org, set its attribute %s to %s, and give the controller's service account the roles of the client %s-realm in the realm %s", o.Name, mark, o.UID, o.Name, master)}
	}
	if r.Attributes[mark] == "" || r.Attributes[mark] != string(o.UID) {
		return drivers.NotOurs("realm "+o.Name, o.UID)
	}
	return nil
}

// lookTwice looks again if the controller has no rights over the realm. It's another's, or it was made just now: Keycloak shows a new realm a
// moment before the rights over it.
func (d *Driver) lookTwice(ctx context.Context, p drivers.Provider, name string) (s session, there realm, status int, err error) {
	s, there, status, err = d.look(ctx, p, name)
	if err == nil && there.ID == "" {
		select {
		case <-time.After(settle):
		case <-ctx.Done():
		}
		s, there, status, err = d.look(ctx, p, name)
	}
	return s, there, status, err
}

// look signs in and reads a realm. The status is Keycloak's answer about the realm, and 0 if it was never asked.
func (d *Driver) look(ctx context.Context, p drivers.Provider, name string) (s session, there realm, status int, err error) {
	if s, err = d.signIn(ctx, p); err != nil {
		return s, there, 0, err
	}
	status, err = s.admin(ctx, http.MethodGet, "to read realm "+name, nil, &there, "realms", name)
	return s, there, status, err
}

// makeRealm makes it with its mark and its roles, in one write. The other settings are for the first moment only: later they're its admins'.
func (s session) makeRealm(ctx context.Context, o drivers.Org, roles []string) error {
	var all []role
	for _, r := range roles {
		all = append(all, role{Name: r})
	}
	status, err := s.admin(ctx, http.MethodPost, "to make realm "+o.Name, map[string]any{
		"realm":      o.Name,
		"enabled":    true,
		"attributes": map[string]string{mark: string(o.UID)},
		"roles":      map[string]any{"realm": all},
		// A stranger who signs up would be one of the Org's users. This is Keycloak's default too, but too much depends on it.
		"registrationAllowed": false,
		// Nobody tries passwords without end. Keycloak's default is off.
		"bruteForceProtected": true,
		// Passwords and tokens come over https, but for private addresses. This is the default too.
		"sslRequired": "external",
	}, nil, "realms")
	if status == http.StatusConflict || status == http.StatusBadRequest {
		// Of two writes at the same time, 26.8.3 refuses one with 409, and now and then with 400.
		return drivers.TryAgain("Keycloak refuses to make realm %s, with the status %d. Perhaps somebody makes it just now: the controller looks again whose it is", o.Name, status)
	}
	return err
}

// keepRoles makes the roles that are missing, and then removes all others but Keycloak's own.
func (s session) keepRoles(ctx context.Context, realm, defaultRole string, roles []string) error {
	var there []role
	if _, err := s.admin(ctx, http.MethodGet, "to read the roles of realm "+realm, nil, &there, "realms", realm, "roles"); err != nil {
		return err
	}
	// Every user of the realm has the default role. Somebody can have given it another name, also one of the Org's roles.
	isDefault := func(t role) bool { return defaultRole != "" && t.ID == defaultRole }
	for _, t := range there {
		if isDefault(t) && slices.Contains(roles, t.Name) {
			return nameTaken(t.Name)
		}
	}
	for _, r := range roles {
		if slices.ContainsFunc(there, func(t role) bool { return t.Name == r }) {
			continue
		}
		status, err := s.admin(ctx, http.MethodPost, "to make role "+r+" in realm "+realm, role{Name: r}, nil, "realms", realm, "roles")
		if err != nil && status != http.StatusConflict { // made meanwhile
			return err
		}
	}
	for _, t := range there {
		if slices.Contains(roles, t.Name) || slices.Contains(builtIn(realm), t.Name) || isDefault(t) {
			continue
		}
		// By its id, since a name can have a slash in it.
		status, err := s.admin(ctx, http.MethodDelete, "to remove a role from realm "+realm, nil, nil, "realms", realm, "roles-by-id", t.ID)
		if err != nil && status != http.StatusNotFound { // gone meanwhile
			return err
		}
	}
	return nil
}

// --- calls ---

// session is the driver, signed in at one provider. Its token is good for a minute, so each step of a loop makes a new session.
type session struct {
	*Driver
	provider drivers.Provider
	base     *url.URL // the provider's url
	token    string   // the controller's own, for the admin API
}

// signIn gets a token with client credentials.
func (d *Driver) signIn(ctx context.Context, p drivers.Provider) (session, error) {
	base, err := url.Parse(p.URL)
	if err != nil { // not the error itself: it has the whole address
		return session{}, drivers.Refused("Keycloak's url can't be read")
	}
	s := session{Driver: d, provider: p, base: base}
	to := base.JoinPath("realms", master, "protocol", "openid-connect", "token")
	id, err := p.Credential.Value("client-id", to)
	if err != nil {
		return s, err
	}
	secret, err := p.Credential.Value("client-secret", to)
	if err != nil {
		return s, err
	}
	r, err := http.NewRequest(http.MethodPost, to.String(), strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return s, drivers.Refused("Keycloak's url can't be used")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret)) // RFC 6749, 2.3.1
	var got struct {
		Token string `json:"access_token"`
	}
	status, err := d.call(ctx, r, "to sign the controller in", &got)
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return s, drivers.Refused("Keycloak doesn't take the controller's credential: compare client-id and client-secret with a client in the realm %s that has a service account", master)
	}
	if err == nil && got.Token == "" {
		err = drivers.Refused("what answers at Keycloak's url gives no token")
	}
	s.token = got.Token
	return s, err
}

// plain is a name or an id that stays one part of an address. An id can come from a file that somebody imported: `../../globex` would lead to another realm.
var plain = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// admin calls the admin API. The error is nil only if it did what was asked. The status is 0 if there was no answer.
//
//	what   what's tried, for messages and the log, such as `to make role support`
//	send   the body, as JSON. nil for none
//	into   where the answer goes. nil if nobody needs it
//	path   the address below /admin, in parts. Each is checked, so none can lead elsewhere
func (s session) admin(ctx context.Context, method, what string, send, into any, path ...string) (status int, err error) {
	return s.adminWith(ctx, method, what, nil, send, into, path...)
}

// adminWith is admin with a query in the address.
func (s session) adminWith(ctx context.Context, method, what string, query url.Values, send, into any, path ...string) (status int, err error) {
	if slices.ContainsFunc(path, func(part string) bool { return !plain.MatchString(part) }) {
		return 0, drivers.Refused("Keycloak gave an id that could lead to another address, so nothing was sent %s: look for a role, a client or a client scope that was imported with an id of its own, and remove it", what)
	}
	to := s.base.JoinPath(append([]string{"admin"}, path...)...)
	if err := s.provider.Credential.Allows(to.Hostname()); err != nil { // a token is as good as the credential
		return 0, err
	}
	to.RawQuery = query.Encode()
	var body io.Reader
	if send != nil {
		text, err := json.Marshal(send)
		if err != nil {
			return 0, err // a bug
		}
		body = bytes.NewReader(text)
	}
	r, err := http.NewRequest(method, to.String(), body)
	if err != nil {
		return 0, drivers.Refused("Keycloak's url can't be used")
	}
	r.Header.Set("Authorization", "Bearer "+s.token)
	if send != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	status, err = s.call(ctx, r, what, into)
	switch status {
	case http.StatusUnauthorized:
		err = drivers.Refused("Keycloak's admin API doesn't take the controller's token: give its client the default scope kc-admin-api")
	case http.StatusForbidden:
		err = drivers.Refused("Keycloak refuses %s: the controller's client needs the role create-realm, and its rights over the realms that it made", what)
	case http.StatusRequestHeaderFieldsTooLarge:
		err = drivers.Refused("the controller's token has grown too large for Keycloak: turn on lightweight access tokens for its client")
	}
	if method != http.MethodGet && status != http.StatusTooManyRequests {
		// With the place, since a role or a mapper that's removed has a name that somebody else gave it. Each part of it is `plain`.
		drivers.Changed(ctx, "keycloak", strings.TrimPrefix(what, "to ")+", at "+strings.Join(path, "/"), err)
	}
	return status, err
}

// call makes one call. What Keycloak answers goes nowhere but into `into`: a message of our own says what was tried.
func (d *Driver) call(ctx context.Context, r *http.Request, what string, into any) (status int, err error) {
	began := time.Now()
	defer func() {
		// The path has names of realms, roles and clients. The query isn't here, nor what was sent.
		drivers.Called(ctx, "keycloak", r.Method+" "+r.URL.Path+" "+what, began, status, err)
	}()
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	a, err := d.client.Do(r.WithContext(ctx))
	if err != nil {
		if _, untrusted := errors.AsType[*tls.CertificateVerificationError](err); untrusted {
			return 0, drivers.Refused("Keycloak's certificate isn't one that the controller trusts for that host")
		}
		return 0, drivers.TryAgain("Keycloak gave no answer %s", what)
	}
	defer a.Body.Close()
	text, err := io.ReadAll(io.LimitReader(a.Body, longestAnswer+1))
	switch status = a.StatusCode; {
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests, status >= 500:
		return status, drivers.TryAgain("Keycloak can't answer now %s. Its status is %d", what, status)
	case status >= 300 && status < 400:
		return status, drivers.Refused("Keycloak's url leads to another address, and the controller doesn't follow: give the address itself")
	case status == http.StatusNotFound:
		return status, drivers.Refused("there's nothing at Keycloak's url %s: look at its path, and whether a proxy in front leaves /admin out", what)
	case status < 200 || status >= 300:
		return status, drivers.Refused("Keycloak refuses %s, with the status %d. The driver was tested with 26.8.4", what, status)
	case err != nil:
		return status, drivers.TryAgain("Keycloak's answer broke off %s", what)
	case len(text) > longestAnswer:
		return status, drivers.Refused("Keycloak's answer is too long %s", what)
	case into != nil && json.Unmarshal(text, into) != nil:
		return status, drivers.Refused("what answers at Keycloak's url isn't Keycloak: it gave something else %s", what)
	}
	return status, nil
}
