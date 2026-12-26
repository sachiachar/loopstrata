// Package reader opens what an Org's team points to, a Tool's OpenAPI document or MCP server, for the controller. It runs as a program
// of its own, cmd/reader, without rights and without credentials. docs/CONTROLLER.md#reading-what-an-org-points-to has the design.
//
// An Org's team wrote the address, so it could lead to another Org's Service, the API server or a cloud's metadata service. The reader:
//   - checks the name as CI does (checks.AddressError), and looks up the full name only, without the cluster's search list;
//   - refuses a name that leads to a private, loopback or link-local address, and a Service that's an alias (ExternalName);
//   - connects to the address that it checked, and to no other: a name whose address changes meanwhile changes nothing;
//   - follows no redirect, uses no proxy, sends no credential, and stops at 10 seconds and 5 MiB;
//   - gives the same check to each server that the document names;
//   - asks an MCP server for its tools under the same rules (mcp.go);
//   - keeps nothing from one read to the next. "Not read" says nothing of what answered. A refusal names only the rule, an operation that the
//     Tool named, and a header of a fixed list.
//
// When it reads a document, it gives back a trimmed copy, which it writes again as JSON: only the operations that the controller asked for
// and the document has, with one server and the components that they reference. It refuses a document that no gateway can serve safely
// (trim, in openapi.go).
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

// The limits of one read, of a document or of a list of tools.
const (
	longest = 10 * time.Second
	largest = 5 << 20
)

// Question is what the controller asks: which of these operations the OpenAPI document, or the MCP server, at an address has. Org is the namespace
// of the Tool.
type Question struct {
	Address    string   `json:"address"`
	Org        string   `json:"org"`
	Operations []string `json:"operations"`
}

// Answer is one of three: the operations found with the trimmed copy, a refusal, or a document that wasn't read. "Not read" never has what
// answered there, and a refusal names only the rule, an operation of the question and a header of a fixed list. For an MCP server, the operations
// found have no copy, hash or server.
type Answer struct {
	// Found is the operations of the question that the document or the MCP server has.
	Found []string `json:"found,omitempty"`
	// Document is the trimmed copy of the document, with only the operations found. The reader wrote it again as JSON. In JSON, it's in base64.
	Document []byte `json:"document,omitempty"`
	// Hash is the copy's sha256, in hex.
	Hash string `json:"hash,omitempty"`
	// Server is the copy's one server: an address that the reader checked.
	Server string `json:"server,omitempty"`

	// Refused says what's refused: "address" for the question's address, "server" for one that the document names, "document" for the
	// document itself, or "tools" for the list of an MCP server.
	Refused string `json:"refused,omitempty"`
	// Why says why. For an address: "name" for the name itself, "private" for where it leads, or "alias" for a Service that's another name's alias.
	// For a document: "duplicate", "hosts", "ref", "path", "header" or "size", as in trim. For a list of tools: "duplicate".
	Why string `json:"why,omitempty"`
	// Operation is the operation of a refused document or list, if one has the fault. It's one of the question's.
	Operation string `json:"operation,omitempty"`
	// Header is the header parameter that a model may not set, for "header": a name of the fixed list, or x-forwarded-* for each that starts
	// with x-forwarded-. Never a name as the document wrote it.
	Header string `json:"header,omitempty"`

	// Unread is a document that couldn't be read: no answer, another status than 200, a redirect, too slow, too large, or not OpenAPI 3. Or a list of
	// tools that couldn't.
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

// refusal is an address that's refused, or a document. operation and header are for a document only.
type refusal struct{ which, why, operation, header string }

func (r refusal) Error() string { return r.which + " " + r.why }

// errUnread is a document that couldn't be read. Why isn't said: it could show what answered.
var errUnread = errors.New("unread")

// Read answers a question. It takes 10 seconds at most.
func (r *Reader) Read(ctx context.Context, q Question) Answer { return r.answer(ctx, q, r.read) }

func (r *Reader) answer(ctx context.Context, q Question, read func(context.Context, Question) (Answer, error)) Answer {
	ctx, cancel := context.WithTimeout(ctx, r.longest)
	defer cancel()
	a, err := read(ctx, q)
	if ref, ok := errors.AsType[refusal](err); ok {
		return Answer{Refused: ref.which, Why: ref.why, Operation: ref.operation, Header: ref.header}
	}
	if err != nil {
		return Answer{Unread: true}
	}
	return a
}

func (r *Reader) read(ctx context.Context, q Question) (Answer, error) {
	none := Answer{}
	at, ip, err := r.check(ctx, q.Address, q.Org, "address")
	if err != nil {
		return none, err
	}
	body, err := r.get(ctx, at, ip)
	if err != nil {
		return none, errUnread
	}
	s, servers, err := parse(ctx, body, at)
	if ref, ok := errors.AsType[refusal](err); ok {
		return none, ref
	}
	if err != nil {
		return none, errUnread
	}
	for _, sv := range servers {
		if _, _, err := r.check(ctx, sv, q.Org, "server"); err != nil {
			return none, err
		}
	}
	var found []string
	for _, o := range q.Operations {
		if s.has(o) && !slices.Contains(found, o) {
			found = append(found, o)
		}
	}
	slices.Sort(found)
	c, err := trim(ctx, s, at, found)
	if ref, ok := errors.AsType[refusal](err); ok {
		return none, ref
	}
	if err != nil {
		return none, errUnread
	}
	return Answer{Found: found, Document: c.document, Hash: c.hash, Server: c.server}, nil
}

// check checks an address, and gives the IP address to connect to. `which` says whose it is, for the refusal.
func (r *Reader) check(ctx context.Context, address, org, which string) (*url.URL, netip.Addr, error) {
	none := netip.Addr{}
	if checks.AddressError(address, org) != "" {
		return nil, none, refusal{which: which, why: "name"}
	}
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Scheme != "https" && u.Scheme != "http" { // AddressError refuses these. Here is a second look
		return nil, none, refusal{which: which, why: "name"}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	name, service := fullName(host)
	if !service && u.Scheme != "https" {
		return nil, none, refusal{which: which, why: "name"}
	}
	got, err := r.lookup(ctx, name)
	if err != nil {
		return nil, none, errUnread
	}
	if service && got.alias {
		return nil, none, refusal{which: which, why: "alias"}
	}
	for _, a := range got.addresses {
		if r.refused(a, service) {
			return nil, none, refusal{which: which, why: "private"}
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

// get reads the document at an address, from the IP address that was checked.
func (r *Reader) get(ctx context.Context, u *url.URL, ip netip.Addr) ([]byte, error) {
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("Accept", "application/json, application/yaml, */*")
	left := int64(largest + 1<<20) // the headers too
	var body []byte
	err = r.send(ctx, u, ip, q, &left, func(answer *http.Response) error {
		if answer.StatusCode != http.StatusOK { // a redirect too: it isn't followed
			return errUnread
		}
		body, err = io.ReadAll(io.LimitReader(answer.Body, largest+1))
		if err == nil && len(body) > largest {
			return errUnread
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return body, nil
}

// send sends one request to the IP address that was checked, over a connection of its own, and gives the answer to `use`. It's done without
// http.Transport, which takes a proxy from the environment, keeps connections, and could connect to another address. It follows no redirect,
// and sends no credential. `left` is the bytes that the server may still send, with its headers.
func (r *Reader) send(ctx context.Context, u *url.URL, ip netip.Addr, q *http.Request, left *int64, use func(*http.Response) error) error {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	conn, err := r.dial(ctx, "tcp", net.JoinHostPort(ip.String(), port))
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	stream := conn
	if u.Scheme == "https" {
		secured := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), RootCAs: r.roots, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
		if err := secured.HandshakeContext(ctx); err != nil {
			return err
		}
		stream = secured
	}
	q.Header.Set("User-Agent", "loopstrata-reader")
	q.Close = true
	if err := q.Write(stream); err != nil {
		return err
	}
	from := bufio.NewReader(meter{stream, left})
	for {
		answer, err := http.ReadResponse(from, q)
		if err != nil {
			return err
		}
		if answer.StatusCode >= 200 || answer.StatusCode == http.StatusSwitchingProtocols {
			return use(answer)
		}
	}
}

// meter reads until nothing is left.
type meter struct {
	from io.Reader
	left *int64
}

func (m meter) Read(p []byte) (int, error) {
	if *m.left <= 0 {
		return 0, errUnread
	}
	n, err := m.from.Read(p[:min(int64(len(p)), *m.left)])
	*m.left -= int64(n)
	return n, err
}
