// Package reader opens what an Org's team points to, such as a Tool's OpenAPI document, for the controller. It runs as a program of its own,
// cmd/reader, without rights and without credentials. docs/CONTROLLER.md#reading-what-an-org-points-to has the design.
//
// An Org's team wrote the address, so it could lead to another Org's Service, the API server or a cloud's metadata service. The reader:
//   - checks the name as CI does (checks.AddressError), and looks up the full name only, without the cluster's search list;
//   - refuses a name that leads to a private, loopback or link-local address, and a Service that's an alias (ExternalName);
//   - connects to the address that it checked, and to no other: a name whose address changes meanwhile changes nothing;
//   - follows no redirect, uses no proxy, sends no credential, and stops at 10 seconds and 5 MiB;
//   - gives the same check to each server that the document names;
//   - keeps nothing from one read to the next, and says nothing of what answered: only found, refused or not read.
package reader

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"loopstrata.org/controller/checks"
)

// The limits of one read of a document.
const (
	longest = 10 * time.Second
	largest = 5 << 20
)

// Question is what the controller asks: which of these operations the OpenAPI document at an address has. Org is the namespace of the Tool.
type Question struct {
	Address    string   `json:"address"`
	Org        string   `json:"org"`
	Operations []string `json:"operations"`
}

// Answer is one of three: the operations found, an address that's refused, or a document that wasn't read. It never has what answered there.
type Answer struct {
	// Found is the operations of the question that the document has.
	Found []string `json:"found,omitempty"`
	// Refused says which address is refused: "address" for the question's, or "server" for one that the document names.
	Refused string `json:"refused,omitempty"`
	// Why says why: "name" for the name itself, "private" for where it leads, or "alias" for a Service that's another name's alias.
	Why string `json:"why,omitempty"`
	// Unread is a document that couldn't be read: no answer, another status than 200, a redirect, too slow, too large, or not OpenAPI 3.
	Unread bool `json:"unread,omitempty"`
}

// Reader reads documents. It's safe to use from many goroutines, and keeps nothing of one read for the next.
type Reader struct {
	nameservers []string
	alsoRefused []netip.Prefix
	// Tests change these. dial is for documents, and dialDNS for name servers.
	dial, dialDNS func(ctx context.Context, network, address string) (net.Conn, error)
	roots         *x509.CertPool // nil: the system's
	longest       time.Duration
}

// New makes a reader that asks these name servers (host:port), and refuses the ranges `alsoRefused` too, for a public name.
func New(nameservers []string, alsoRefused []netip.Prefix) *Reader {
	d := &net.Dialer{}
	return &Reader{nameservers: nameservers, alsoRefused: alsoRefused, dial: d.DialContext, dialDNS: d.DialContext, longest: longest}
}

// refusal is an address that's refused.
type refusal struct{ which, why string }

func (r refusal) Error() string { return r.which + " " + r.why }

// errUnread is a document that couldn't be read. Why isn't said: it could show what answered.
var errUnread = errors.New("unread")

// Read answers a question. It takes 10 seconds at most.
func (r *Reader) Read(ctx context.Context, q Question) Answer {
	ctx, cancel := context.WithTimeout(ctx, r.longest)
	defer cancel()
	found, err := r.read(ctx, q)
	if ref, ok := errors.AsType[refusal](err); ok {
		return Answer{Refused: ref.which, Why: ref.why}
	}
	if err != nil {
		return Answer{Unread: true}
	}
	return Answer{Found: found}
}

func (r *Reader) read(ctx context.Context, q Question) ([]string, error) {
	at, ip, err := r.check(ctx, q.Address, q.Org, "address")
	if err != nil {
		return nil, err
	}
	body, err := r.get(ctx, at, ip)
	if err != nil {
		return nil, errUnread
	}
	ids, servers, err := parse(ctx, body, at)
	if ref, ok := errors.AsType[refusal](err); ok {
		return nil, ref
	}
	if err != nil {
		return nil, errUnread
	}
	for _, s := range servers {
		if _, _, err := r.check(ctx, s, q.Org, "server"); err != nil {
			return nil, err
		}
	}
	var found []string
	for _, o := range q.Operations {
		if ids[o] && !slices.Contains(found, o) {
			found = append(found, o)
		}
	}
	slices.Sort(found)
	return found, nil
}

// check checks an address, and gives the IP address to connect to. `which` says whose it is, for the refusal.
func (r *Reader) check(ctx context.Context, address, org, which string) (*url.URL, netip.Addr, error) {
	none := netip.Addr{}
	if checks.AddressError(address, org) != "" {
		return nil, none, refusal{which, "name"}
	}
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Scheme != "https" && u.Scheme != "http" { // AddressError refuses these. Here is a second look
		return nil, none, refusal{which, "name"}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	name, service := fullName(host)
	if !service && u.Scheme != "https" {
		return nil, none, refusal{which, "name"}
	}
	got, err := r.lookup(ctx, name)
	if err != nil {
		return nil, none, errUnread
	}
	if service && got.alias {
		return nil, none, refusal{which, "alias"}
	}
	for _, a := range got.addresses {
		if r.refused(a, service) {
			return nil, none, refusal{which, "private"}
		}
	}
	return u, got.addresses[0].Unmap(), nil
}

// fullName is the name to look up, with a dot at its end, and whether it's a Service. AddressError accepts a Service of the Org's namespace
// only, as `<name>.<namespace>.svc` or with `.cluster.local` after it.
func fullName(host string) (string, bool) {
	if strings.HasSuffix(host, ".svc") {
		return host + ".cluster.local.", true
	}
	return host + ".", strings.HasSuffix(host, ".svc.cluster.local")
}

// get reads the document at an address, from the IP address that was checked. It's done without http.Transport, which takes a proxy from the
// environment, keeps connections, and could connect to another address. It follows no redirect, and sends no credential.
func (r *Reader) get(ctx context.Context, u *url.URL, ip netip.Addr) ([]byte, error) {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	conn, err := r.dial(ctx, "tcp", net.JoinHostPort(ip.String(), port))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	stream := conn
	if u.Scheme == "https" {
		secured := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), RootCAs: r.roots, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
		if err := secured.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		stream = secured
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("User-Agent", "loopstrata-reader")
	q.Header.Set("Accept", "application/json, application/yaml, */*")
	q.Close = true
	if err := q.Write(stream); err != nil {
		return nil, err
	}
	from := bufio.NewReader(io.LimitReader(stream, largest+1<<20)) // the headers too
	for {
		answer, err := http.ReadResponse(from, q)
		if err != nil {
			return nil, err
		}
		if answer.StatusCode >= 200 || answer.StatusCode == http.StatusSwitchingProtocols {
			if answer.StatusCode != http.StatusOK { // a redirect too: it isn't followed
				return nil, errUnread
			}
			body, err := io.ReadAll(io.LimitReader(answer.Body, largest+1))
			if err != nil {
				return nil, err
			}
			if len(body) > largest {
				return nil, errUnread
			}
			return body, nil
		}
	}
}
