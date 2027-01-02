// Package modelservices has the drivers for the services that serve models: anthropic and openai-compatible. docs/DRIVERS.md has the contract,
// and the skills driver-anthropic and driver-openai-compatible what to watch out for.
//
// A model gateway calls these services and signs in to them. So the controller asks one thing only, and without a credential: does the
// address answer? That needs nothing of a product, so the two share this code.
//
// This is the smallest driver, and a good one to read first:
//
//	Anthropic, OpenAICompatible   the two drivers. They differ in one thing: whether the address is fixed
//	Address                       where the service is
//	Hosts                         where else its key goes
//	Check                         whether it answers
//
// The rest of the file makes one HTTP call safely, and says in plain words why it failed.
package modelservices

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"loopstrata.org/controller/drivers"
)

// Driver is the driver of one kind of service. Anthropic and OpenAICompatible make it.
type Driver struct {
	name    string // the driver's name, for the log
	address string // if it's fixed. Else the provider's url is the address
	dial    func(ctx context.Context, network, address string) (net.Conn, error)
	tls     *tls.Config
}

var _ drivers.ModelService = (*Driver)(nil)

// Anthropic is the driver for Anthropic's API, at its one address. It looks at no url.
func Anthropic() *Driver { return newDriver("anthropic", "https://api.anthropic.com") }

// OpenAICompatible is the driver for any service with OpenAI's API, at the provider's url.
func OpenAICompatible() *Driver { return newDriver("openai-compatible", "") }

// newDriver makes a driver. address is the fixed address, or empty if the provider's url counts.
func newDriver(name, address string) *Driver {
	return &Driver{name: name, address: address, dial: new(net.Dialer).DialContext, tls: &tls.Config{NextProtos: []string{"http/1.1"}}}
}

// Address is the fixed address, whatever the provider's url says, or else that url. Check asks the same one.
func (d *Driver) Address(p drivers.Provider) string { return cmp.Or(d.address, p.URL) }

// Hosts is where the model gateway sends the credential, besides the provider's url: the fixed address, or the tokenUrl. The controller itself
// sends it nowhere.
func (d *Driver) Hosts(p drivers.Provider) []string {
	var out []string
	tokenURL, _ := p.Config["tokenUrl"].(string)
	for _, address := range []string{d.address, tokenURL} {
		if address == "" {
			continue
		}
		u, err := url.Parse(address)
		if err != nil {
			u = &url.URL{} // no Secret can name the host "", so it's refused
		}
		out = append(out, u.Hostname())
	}
	return out
}

// Check says whether the address answers, with one GET. It doesn't say that the key works, or that a model is there.
//
// Any answer below 500 will do. Without a key, 401, 403 and 404 are what a healthy service gives. So are these two:
//   - 429 limits this caller, who has no key. The gateway has a limit of its own, so its calls may well go through.
//   - A redirect is an answer of the address itself. It isn't followed: nobody put the next address in the Platform.
func (d *Driver) Check(ctx context.Context, p drivers.Provider) (err error) {
	// 1. Is it an address at all?
	u, err := url.Parse(d.Address(p))
	if err != nil { // not the error itself: it has the whole address
		return drivers.Refused("its url can't be read")
	}
	if u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
		return drivers.Refused("its url isn't an http or https address")
	}
	// 2. Ask it, without a key.
	u.User, u.RawQuery = nil, "" // somebody could have put a key there
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return drivers.Refused("its url can't be read")
	}
	// 3. What does the answer mean?
	began := time.Now()
	status, err := d.ask(ctx, q)
	defer func() { drivers.Called(ctx, d.name, "GET "+u.Hostname(), began, status, err) }()
	if err != nil {
		return drivers.TryAgain("%s", why(ctx, err, u.Hostname()))
	}
	if status >= http.StatusInternalServerError {
		return drivers.TryAgain("%s answers with an error of its own, %d", u.Hostname(), status)
	}
	return nil
}

// ask sends the request on a connection of its own, and gives the status of the answer. When ctx ends, so does all of it.
//
// It isn't done with an http.Transport, which logs what a service sends before it's asked, and leaves a TLS handshake open after ctx ends.
// This uses HTTP/1.1 only, follows no redirect, and uses no proxy: a proxy's own answer would look like the service's.
func (d *Driver) ask(ctx context.Context, q *http.Request) (status int, err error) {
	port := q.URL.Port()
	if port == "" {
		port = q.URL.Scheme // "http" and "https" are names of ports too
	}
	conn, err := d.dial(ctx, "tcp", net.JoinHostPort(q.URL.Hostname(), port))
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	stream := conn
	if q.URL.Scheme == "https" {
		settings := d.tls.Clone()
		settings.ServerName = q.URL.Hostname()
		secured := tls.Client(conn, settings)
		if err := secured.HandshakeContext(ctx); err != nil {
			return 0, err
		}
		stream = secured
	}
	q.Close = true
	_ = q.Write(stream) // a service may answer and hang up before it has read all. If nothing comes, the next line says so
	from := bufio.NewReader(io.LimitReader(stream, 64<<10))
	for {
		answer, err := http.ReadResponse(from, q) // without the body, which nobody reads
		if err != nil {
			return 0, err
		}
		if answer.StatusCode >= 200 || answer.StatusCode == http.StatusSwitchingProtocols { // else the real one comes after it
			return answer.StatusCode, nil
		}
	}
}

// why says in our words what went wrong, as far as a person would do something else about it. The error's text stays here: it can have what the
// service sent.
func why(ctx context.Context, err error, host string) string {
	var slow net.Error
	if name, ok := errors.AsType[*net.DNSError](err); ok && name.IsNotFound {
		return "there's no host with the name " + host
	} else if ok {
		return "the name " + host + " can't be looked up: DNS gives no answer"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return host + " refuses the connection: nothing listens at that port"
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return "the certificate of " + host + " is from an authority that the controller doesn't trust"
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return "the certificate of " + host + " isn't valid: it has expired, or is for another name"
	}
	if ctx.Err() != nil || errors.As(err, &slow) && slow.Timeout() {
		return host + " gives no answer in time"
	}
	return "the connection to " + host + " fails, or what answers there doesn't speak HTTP as its url says"
}
