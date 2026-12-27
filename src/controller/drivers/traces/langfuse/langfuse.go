// Package langfuse is the driver for Langfuse, which keeps agents' traces. docs/DRIVERS.md has the contract, and the skill driver-langfuse what
// to set up there, and what to watch out for.
//
// It makes nothing in Langfuse: the free edition has no API for projects and keys. A person makes both, and the driver checks them.
package langfuse

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"loopstrata.org/controller/drivers"
)

const (
	// longestCall ends one call. A step of a loop needs two.
	longestCall = 4 * time.Second
	// longestAnswer is far more than a project's name and metadata take.
	longestAnswer = 1 << 20
	// readRight is what Langfuse's refusal names if a key can't read traces.
	readRight = "traces:read"
)

// Driver is the driver. New makes it.
type Driver struct{ client *http.Client }

var _ drivers.Traces = (*Driver)(nil)

func New() *Driver {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // a proxy could read what goes to an http address, and no Secret names it
	// HTTP/1.1 only: after a call that took too long, HTTP/2 would go on with the old connection, also if the other end is gone.
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
	return &Driver{&http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Hosts is none: the key goes to the host of the provider's url only.
func (*Driver) Hosts(drivers.Provider) []string { return nil }

// Check asks which project the key is for. Each key of a project may ask that.
func (d *Driver) Check(ctx context.Context, p drivers.Provider) error {
	_, err := d.project(ctx, p)
	return err
}

// ProjectID is the id that an Org's project must have. A project's id is chosen when it's made, and nobody can change it later. So it's the
// owner mark.
func ProjectID(o drivers.Org) string { return o.Name + "-" + string(o.UID) }

// KeepProject finds the project of the provider's key. It's the Org's only if its id says so.
func (d *Driver) KeepProject(ctx context.Context, p drivers.Provider, o drivers.Org) (drivers.Project, error) {
	id, err := d.project(ctx, p)
	if err != nil {
		return drivers.Project{}, err
	}
	if o.UID == "" || id != ProjectID(o) {
		return drivers.Project{}, &drivers.Error{Reason: "NotOurs", Message: fmt.Sprintf("the key of provider %s is for a Langfuse project that isn't this Org's. It was left as it is. "+
			"The Org's project must have the id %s. Langfuse takes an id only when it makes the project, from LANGFUSE_INIT_PROJECT_ID", p.Name, ProjectID(o))}
	}
	to, authorization, err := sign(p, "api", "public", "otel")
	if err != nil {
		return drivers.Project{}, err
	}
	writeOnly, err := d.onlyWrites(ctx, p)
	if err != nil {
		return drivers.Project{}, err
	}
	return drivers.Project{ID: id, Host: to.Hostname(), Address: to.String(), Headers: drivers.SecretHeaders{"Authorization": authorization}, WriteOnly: writeOnly}, nil
}

// project is the id of the one project that the key is for.
func (d *Driver) project(ctx context.Context, p drivers.Provider) (string, error) {
	status, text, err := d.get(ctx, p, nil, "api", "public", "projects")
	if err != nil {
		return "", err
	}
	var got struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	switch {
	case status == http.StatusNotFound:
		return "", drivers.Refused("there's no Langfuse at the url of its provider: look at its path")
	case status != http.StatusOK:
		return "", drivers.Refused("Langfuse refuses to say which project the key is for, with the status %d", status)
	case json.Unmarshal(text, &got) != nil || got.Data == nil:
		return "", drivers.Refused("what answers at Langfuse's url isn't Langfuse: it gave something else than a project")
	case len(got.Data) != 1 || got.Data[0].ID == "":
		return "", drivers.Refused("the key isn't for one project. A key of an organization can do more than send traces: make a key in the Org's project")
	}
	return got.Data[0].ID, nil
}

// onlyWrites tries to read with the key. Only a refusal that names the missing right counts: Langfuse has other reasons for a 403, a proxy in
// front can have its own, and an address that's turned off gives every key a 404.
//
// It asks for one day in the year 2000. So a key that can read shows the controller nobody's traces.
func (d *Driver) onlyWrites(ctx context.Context, p drivers.Provider) (bool, error) {
	status, text, err := d.get(ctx, p, url.Values{"limit": {"1"}, "fromStartTime": {"2000-01-01T00:00:00Z"}, "toStartTime": {"2000-01-02T00:00:00Z"}},
		"api", "public", "v2", "observations")
	if err != nil {
		return false, err
	}
	var said struct {
		Message string `json:"message"`
	}
	return status == http.StatusForbidden && json.Unmarshal(text, &said) == nil && strings.Contains(said.Message, readRight), nil
}

// sign gives an address of Langfuse, and the header that a call there needs. Credential.Value refuses a host that the Secret doesn't name.
func sign(p drivers.Provider, path ...string) (*url.URL, string, error) {
	base, err := url.Parse(p.URL)
	if err != nil { // not the error itself: it has the whole address
		return nil, "", drivers.Refused("Langfuse's url can't be read")
	}
	to := base.JoinPath(path...)
	to.User, to.RawQuery, to.Fragment = nil, "", ""
	public, err := p.Credential.Value("public-key", to)
	if err != nil {
		return nil, "", err
	}
	secret, err := p.Credential.Value("secret-key", to)
	if err != nil {
		return nil, "", err
	}
	// Langfuse takes a project's id in the place of the public key. Then a key of an organization looks like one of that project that can't read,
	// and it can make keys that do.
	if !strings.HasPrefix(public, "pk-lf-") || !strings.HasPrefix(secret, "sk-lf-") {
		return nil, "", drivers.Refused("the credential isn't a key of a Langfuse project: public-key starts with pk-lf-, and secret-key with sk-lf-")
	}
	return to, "Basic " + base64.StdEncoding.EncodeToString([]byte(public+":"+secret)), nil
}

// get makes one call. It gives the status and the text of an answer that says something about the key's rights. All else is an error, in words
// of our own.
func (d *Driver) get(ctx context.Context, p drivers.Provider, query url.Values, path ...string) (status int, text []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	to, authorization, err := sign(p, path...)
	if err != nil {
		return 0, nil, err
	}
	to.RawQuery = query.Encode()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, to.String(), nil)
	if err != nil {
		return 0, nil, drivers.Refused("Langfuse's url can't be used")
	}
	r.Header.Set("Authorization", authorization)
	a, err := d.client.Do(r)
	if err != nil {
		if _, untrusted := errors.AsType[*tls.CertificateVerificationError](err); untrusted {
			return 0, nil, drivers.Refused("Langfuse's certificate isn't one that the controller trusts for that host")
		}
		return 0, nil, drivers.TryAgain("Langfuse gives no answer")
	}
	defer a.Body.Close()
	text, err = io.ReadAll(io.LimitReader(a.Body, longestAnswer+1))
	switch status = a.StatusCode; {
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests, status >= 500:
		return status, nil, drivers.TryAgain("Langfuse can't answer now. Its status is %d", status)
	case status >= 300 && status < 400:
		return status, nil, drivers.Refused("Langfuse's url leads to another address, and the controller doesn't follow: give the address itself")
	case status == http.StatusUnauthorized:
		return status, nil, drivers.Refused("Langfuse doesn't take the key: compare public-key and secret-key with a key of the Org's project, and look for a line break at the end of a value")
	case err != nil:
		return status, nil, drivers.TryAgain("Langfuse's answer broke off")
	case len(text) > longestAnswer:
		return status, nil, drivers.Refused("Langfuse's answer is too long")
	}
	return status, text, nil
}
