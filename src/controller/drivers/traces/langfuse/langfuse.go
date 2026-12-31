// Package langfuse is the driver for Langfuse, which keeps agents' traces. docs/DRIVERS.md has the contract, and the skill driver-langfuse what
// to set up there, and what to watch out for.
//
// It makes nothing in Langfuse: the free edition has no API for projects and keys. Langfuse makes both at its start, from what new-key.sh gives
// it. Or a person makes the key. The driver checks them.
//
// An agent must not read traces with the key. Either the key can't read, or the address that agents use accepts new traces and nothing else. The
// provider's checkUrl is for the second: guarded.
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
	"slices"
	"strings"
	"sync"
	"time"

	"loopstrata.org/controller/drivers"
)

const (
	// longestCall ends one call. A step of a loop needs two, one after the other, and up to four with a checkUrl.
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

// Hosts is where the key goes besides the host of the provider's url: that of checkUrl.
func (*Driver) Hosts(p drivers.Provider) []string {
	if checkURL(p) == "" {
		return nil
	}
	u, err := url.Parse(checkURL(p))
	if err != nil {
		u = &url.URL{} // no Secret can name the host "", so it's refused
	}
	return []string{u.Hostname()}
}

func checkURL(p drivers.Provider) string { u, _ := p.Config["checkUrl"].(string); return u }

// itself is Langfuse at the address where the driver asks it: checkUrl, or else the url.
func itself(p drivers.Provider) drivers.Provider {
	if u := checkURL(p); u != "" {
		p.URL = u
	}
	return p
}

// Check asks which project the key is for. Each key of a project may ask that.
func (d *Driver) Check(ctx context.Context, p drivers.Provider) error {
	_, err := d.project(ctx, itself(p))
	return err
}

// ProjectID is the id that an Org's project must have. A project's id is chosen when it's made, and nobody can change it later. So it's the
// owner mark.
func ProjectID(o drivers.Org) string { return o.Name + "-" + string(o.UID) }

// KeepProject finds the project of the provider's key. It's the Org's only if its id says so.
func (d *Driver) KeepProject(ctx context.Context, p drivers.Provider, o drivers.Org) (drivers.Project, error) {
	if err := apart(p); err != nil {
		return drivers.Project{}, err
	}
	id, err := d.project(ctx, itself(p))
	if err != nil {
		return drivers.Project{}, err
	}
	if o.UID == "" || id != ProjectID(o) {
		return drivers.Project{}, &drivers.Error{Reason: "NotOurs", Message: fmt.Sprintf("the key is for a Langfuse project that isn't this Org's. It was left as it is. "+
			"The Org's project must have the id %s. Langfuse takes an id only when it makes the project, from LANGFUSE_INIT_PROJECT_ID", ProjectID(o))}
	}
	to, authorization, err := sign(p, "api", "public", "otel")
	if err != nil {
		return drivers.Project{}, err
	}
	writeOnly, err := d.onlyWrites(ctx, itself(p))
	if err != nil {
		return drivers.Project{}, err
	}
	byAddress := false
	if !writeOnly && checkURL(p) != "" {
		if err := d.guarded(ctx, p); err != nil {
			return drivers.Project{ID: id}, err
		}
		writeOnly, byAddress = true, true
	}
	return drivers.Project{ID: id, Host: to.Hostname(), Address: to.String(), Headers: drivers.SecretHeaders{"Authorization": authorization},
		WriteOnly: writeOnly, ByAddress: byAddress}, nil
}

// apart refuses a checkUrl at the url's own host. The egress gateway adds the key for a whole host, so agents could use the key at checkUrl too.
func apart(p drivers.Provider) error {
	if checkURL(p) == "" {
		return nil
	}
	a, errA := url.Parse(p.URL)
	b, errB := url.Parse(checkURL(p))
	if errA != nil || errB != nil {
		return drivers.Refused("Langfuse's url or checkUrl can't be read")
	}
	host := func(u *url.URL) string { return strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")) }
	if host(a) == host(b) {
		return drivers.Refused("checkUrl has the same host as url. Agents' traces go to that host with the key, so checkUrl needs a host of its own, which agents can't reach")
	}
	return nil
}

const (
	newTraces    = "/api/public/otel/v1/traces" // the one path that the url may accept, with POST
	observations = "/api/public/v2/observations"
)

// noTrace is a call with new traces that has none in it. Langfuse says yes and keeps nothing.
var noTrace = call{method: http.MethodPost, path: newTraces, body: `{"resourceSpans":[]}`}

// others are calls that the url must refuse. Langfuse itself says yes to most of them, with a key that can read. None shows anybody's traces or
// changes anything: the reads are for a day in the year 2000, and what's written is empty.
//
// Two say nothing of traces. health is a GET, and ingestion a POST, that every Langfuse answers. So a gateway that refuses some paths, and not
// all but one, is found out.
var others = []call{
	{method: http.MethodGet, path: observations, query: longAgo},
	{method: http.MethodGet, path: "/api/public/projects"},
	{method: http.MethodGet, path: "/api/public/health"},
	{method: http.MethodPost, path: "/api/public/ingestion", body: `{"batch":[]}`},
	{method: http.MethodPost, path: "/api/public/mcp", body: `{"jsonrpc":"2.0","id":1,"method":"ping"}`},
	// A gateway that compares only the start of a path, before it takes the dots out.
	{method: http.MethodGet, path: newTraces + "/../../../v2/observations", query: longAgo},
	{method: http.MethodPost, path: newTraces + "/../../../ingestion", body: `{"batch":[]}`},
}

// refusedInside says that Langfuse's MCP address refused, and not what's in front. It wants its own public name in the Host header, so it gives
// this call a 403 too. An agent could send that name. Its refusals have a code of JSON-RPC, which is below zero.
func refusedInside(text []byte) bool {
	var said struct {
		Code float64 `json:"code"`
	}
	return json.Unmarshal(text, &said) == nil && said.Code < 0
}

// guarded is nil if the url accepts new traces and refuses all else. The key can read, so this is all that keeps an agent from other people's
// traces. Nothing is taken on trust: what isn't refused, in words that a gateway has for it, counts as open.
//
// The empty trace goes first. A gateway without a route yet refuses everything, and that would look safe until the route comes.
func (d *Driver) guarded(ctx context.Context, p drivers.Provider) error {
	status, _, err := d.do(ctx, p, noTrace)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return drivers.Refused("the url doesn't take new traces: POST %s gave the status %d. What's there must lead that call to Langfuse", newTraces, status)
	}

	// With the name of checkUrl's host, a gateway that serves both hosts could lead the call to Langfuse itself.
	inside, err := url.Parse(checkURL(p))
	if err != nil {
		return drivers.Refused("Langfuse's checkUrl can't be read")
	}
	tries := append(slices.Clone(others), call{method: http.MethodGet, path: observations, query: longAgo, host: inside.Host})
	open, unknown := make([]string, len(tries)), make([]error, len(tries))
	var all sync.WaitGroup
	for i, c := range tries {
		all.Go(func() {
			status, text, err := d.do(ctx, p, c)
			e, known := errors.AsType[*drivers.Error](err)
			switch {
			case err != nil && (!known || e.Again): // nobody knows
				unknown[i] = err
			case err == nil && slices.Contains([]int{http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusMisdirectedRequest}, status) && !refusedInside(text):
			default:
				open[i] = c.method + " " + c.path
				if c.host != "" {
					open[i] += " with checkUrl's host in its Host header"
				}
			}
		})
	}
	all.Wait()
	// One that's open counts more than one that gave no answer: with no answer, the agents would keep the key.
	if open = slices.DeleteFunc(open, func(s string) bool { return s == "" }); len(open) > 0 {
		return &drivers.Error{Reason: "KeyCanRead", Message: fmt.Sprintf("the key can read traces, and the url doesn't refuse all but new traces: %s. No agent may use it. "+
			"Let only POST %s through, and answer all else with 403, 404 or 405", strings.Join(open, ", "), newTraces)}
	}
	for _, err := range unknown {
		if err != nil {
			return err
		}
	}
	return nil
}

// project is the id of the one project that the key is for.
func (d *Driver) project(ctx context.Context, p drivers.Provider) (string, error) {
	status, text, err := d.do(ctx, p, call{method: http.MethodGet, path: "/api/public/projects"})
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
	status, text, err := d.do(ctx, p, call{method: http.MethodGet, path: observations, query: longAgo})
	if err != nil {
		return false, err
	}
	var said struct {
		Message string `json:"message"`
	}
	return status == http.StatusForbidden && json.Unmarshal(text, &said) == nil && strings.Contains(said.Message, readRight), nil
}

var longAgo = url.Values{"limit": {"1"}, "fromStartTime": {"2000-01-01T00:00:00Z"}, "toStartTime": {"2000-01-02T00:00:00Z"}}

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

// call is one call. host is for its Host header, if that isn't the address's.
type call struct {
	method, path string
	query        url.Values
	body, host   string
}

// do makes one call. It gives the status and the text of an answer that says something about the key's rights. All else is an error, in words
// of our own.
func (d *Driver) do(ctx context.Context, p drivers.Provider, c call) (status int, text []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	to, authorization, err := sign(p)
	if err != nil {
		return 0, nil, err
	}
	// Not JoinPath: it takes the dots out of a path.
	to.Path, to.RawPath, to.RawQuery = strings.TrimSuffix(to.Path, "/")+c.path, "", c.query.Encode()
	r, err := http.NewRequestWithContext(ctx, c.method, to.String(), strings.NewReader(c.body))
	if err != nil {
		return 0, nil, drivers.Refused("Langfuse's url can't be used")
	}
	r.Header.Set("Authorization", authorization)
	if c.body != "" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
	}
	if c.host != "" {
		r.Host = c.host
	}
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
