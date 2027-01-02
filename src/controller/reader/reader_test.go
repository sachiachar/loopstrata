package reader

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

// --- a name server, for tests ---

// records is what the name server says of a name: addresses, or the name it's an alias of. A function can change the answer with each question.
type records struct {
	addresses []string
	alias     string
}

type nameServer struct {
	mu    sync.Mutex
	names map[string]func(asked int) records
	asked []string // each question's name
	addr  string
}

func newNameServer(t *testing.T) *nameServer {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := &nameServer{names: map[string]func(int) records{}, addr: pc.LocalAddr().String()}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			size, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if answer := n.answer(buf[:size]); answer != nil {
				_, _ = pc.WriteTo(answer, from)
			}
		}
	}()
	return n
}

// set gives a name fixed records.
func (n *nameServer) set(name string, r records) {
	n.setFunc(name, func(int) records { return r })
}

func (n *nameServer) setFunc(name string, r func(asked int) records) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.names[name] = r
}

func (n *nameServer) questions() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.asked)
}

func (n *nameServer) answer(b []byte) []byte {
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil || len(m.Questions) != 1 {
		return nil
	}
	q := m.Questions[0]
	name := q.Name.String()
	n.mu.Lock()
	asked := 0
	for _, a := range n.asked {
		if a == name {
			asked++
		}
	}
	n.asked = append(n.asked, name)
	how, known := n.names[name]
	n.mu.Unlock()
	m.Response = true
	if !known {
		m.RCode = dnsmessage.RCodeNameError
		out, _ := m.Pack()
		return out
	}
	r := how(asked)
	header := func(name string, t dnsmessage.Type) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Type: t, Class: dnsmessage.ClassINET, TTL: 5}
	}
	if r.alias != "" {
		m.Answers = append(m.Answers, dnsmessage.Resource{Header: header(name, dnsmessage.TypeCNAME), Body: &dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName(r.alias)}})
		name = r.alias
	}
	for _, s := range r.addresses {
		a := netip.MustParseAddr(s)
		switch {
		case a.Is4() && q.Type == dnsmessage.TypeA:
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: header(name, dnsmessage.TypeA), Body: &dnsmessage.AResource{A: a.As4()}})
		case a.Is6() && q.Type == dnsmessage.TypeAAAA:
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: header(name, dnsmessage.TypeAAAA), Body: &dnsmessage.AAAAResource{AAAA: a.As16()}})
		}
	}
	out, _ := m.Pack()
	return out
}

// --- servers that answer, for tests ---

// world is a name server, and servers that answer at the addresses that it gives. Each connection goes to the server that `at` names, and
// is written down: the reader connects to what it checked, and to nothing else.
type world struct {
	t      *testing.T
	dns    *nameServer
	mu     sync.Mutex
	at     map[string]string // an address that the reader dials: the test server's real one
	dialed []string
	reader *Reader
	cert   tls.Certificate
}

// testCert is a certificate for example.net and each name under it, and the pool that trusts it.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"example.net", "*.example.net"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func newWorld(t *testing.T, alsoRefused ...string) *world {
	t.Helper()
	w := &world{t: t, dns: newNameServer(t), at: map[string]string{}}
	var ranges []netip.Prefix
	for _, p := range alsoRefused {
		ranges = append(ranges, netip.MustParsePrefix(p))
	}
	w.reader = New([]string{w.dns.addr}, ranges)
	cert, pool := testCert(t)
	w.reader.roots, w.cert = pool, cert
	w.reader.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		w.mu.Lock()
		w.dialed = append(w.dialed, address)
		real, ok := w.at[address]
		w.mu.Unlock()
		if !ok {
			return nil, errors.New("connection refused")
		}
		return new(net.Dialer).DialContext(ctx, network, real)
	}
	return w
}

// serve puts a handler at an IP address and port, behind a name. It gives what the handler received.
func (w *world) serve(name, ip, port string, secure bool, h http.HandlerFunc) *[]*http.Request {
	w.t.Helper()
	got := &[]*http.Request{}
	wrapped := func(rw http.ResponseWriter, q *http.Request) {
		w.mu.Lock()
		*got = append(*got, q.Clone(context.Background()))
		w.mu.Unlock()
		h(rw, q)
	}
	var s *httptest.Server
	if secure {
		s = httptest.NewUnstartedServer(http.HandlerFunc(wrapped))
		s.TLS = &tls.Config{Certificates: []tls.Certificate{w.cert}}
		s.StartTLS()
	} else {
		s = httptest.NewServer(http.HandlerFunc(wrapped))
	}
	w.t.Cleanup(s.Close)
	w.mu.Lock()
	w.at[net.JoinHostPort(ip, port)] = s.Listener.Addr().String()
	w.mu.Unlock()
	if name != "" {
		w.dns.set(name, records{addresses: []string{ip}})
	}
	return got
}

func (w *world) count(got *[]*http.Request) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(*got)
}

func (w *world) dials() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.dialed)
}

func (w *world) read(address string, operations ...string) Answer {
	w.t.Helper()
	a := w.reader.Read(context.Background(), Question{Address: address, Org: "acme", Operations: operations})
	if a.Refused == "" && !a.Unread && !recheck(context.Background(), a.Document, a.Server, "acme", a.Found) {
		w.t.Errorf("%s: the copy doesn't pass the controller's check: %s", address, a.Document)
	}
	if a.Refused == "" && !a.Unread {
		api, err := APIOf(context.Background(), a.Document)
		if err != nil || api.Server != a.Server || len(api.Calls) != len(a.Found) {
			w.t.Errorf("%s: the copy says %+v, %v", address, api, err)
		}
	}
	return a
}

// openapi is an OpenAPI document with these operations, and more parts if given.
func openapi(servers string, ids ...string) string {
	var paths []string
	for _, id := range ids {
		paths = append(paths, fmt.Sprintf(`"/%s": {"get": {"operationId": %q}}`, id, id))
	}
	return fmt.Sprintf(`{"openapi": "3.1.0", %s "paths": {%s}}`, servers, strings.Join(paths, ","))
}

func text(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

const public = "93.184.215.14" // an address on the internet

// --- what it reads ---

// The reader finds the operations that were asked for, in JSON and in YAML. One that isn't in the document isn't in the answer.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestItFindsTheOperations(t *testing.T) {
	w := newWorld(t)
	w.serve("docs.example.net.", public, "443", true, text(openapi("", "get_order", "list_orders")))
	if a := w.read("https://docs.example.net/openapi.json", "get_order", "issue_refund"); !slices.Equal(a.Found, []string{"get_order"}) || a.Refused != "" || a.Unread {
		t.Errorf("%+v", a)
	}

	yaml := "openapi: 3.0.3\npaths:\n  /orders:\n    get: { operationId: list_orders }\n    post: { operationId: create_order }\n"
	w.serve("yaml.example.net.", "93.184.215.15", "443", true, text(yaml))
	if a := w.read("https://yaml.example.net/openapi.yaml", "create_order", "list_orders"); !slices.Equal(a.Found, []string{"create_order", "list_orders"}) {
		t.Errorf("YAML: %+v", a)
	}
}

// A Service in the Org's own namespace has an address of the cluster.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestItReadsAServiceOfTheOrg(t *testing.T) {
	w := newWorld(t)
	w.serve("orders.acme.svc.cluster.local.", "10.96.4.20", "8080", false, text(openapi("", "get_order")))
	for _, address := range []string{"http://orders.acme.svc:8080/openapi.json", "http://orders.acme.svc.cluster.local:8080/openapi.json"} {
		if a := w.read(address, "get_order"); !slices.Equal(a.Found, []string{"get_order"}) {
			t.Errorf("%s: %+v", address, a)
		}
	}
}

// --- what it refuses ---

// These are refused by their name. Nothing is looked up, and nothing is opened.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestNamesThatAreRefused(t *testing.T) {
	w := newWorld(t)
	for _, address := range []string{
		"http://orders.birch.svc:8080/openapi.json",               // another Org's Service
		"http://orders.birch.svc.cluster.local:8080/openapi.json", // the same, with the cluster's domain
		"https://kubernetes.default.svc/openapi/v3",               // the API server
		"https://kubernetes.default.svc.cluster.local/openapi/v3", //
		"https://kubernetes/openapi/v3",                           // a name of one label: the search list would complete it
		"https://ateapi.ate-system.svc:443/",                      // Substrate's API
		"https://10.96.0.1/openapi/v3",                            // an IP address
		"https://169.254.169.254/latest/meta-data/",               // a cloud's metadata service
		"http://metadata.google.internal/computeMetadata/v1/",     //
		"https://[::1]/", "https://[fd00:ec2::254]/", // IPv6
		"https://127.1/", "https://0x7f.1/", "https://2130706433/", // IPv4, written oddly
		"https://017700000001/", "https://0177.0.0.1/", //
		"https://user:secret@docs.example.net/",       // a user name
		"http://docs.example.net/openapi.json",        // http, which is for the Org's Services only
		"https://localhost/", "https://orders.local/", //
		"ftp://docs.example.net/", "file:///etc/passwd", "not a url", // not http
		`https://docs.example.net\@10.0.0.1/`, //
	} {
		if a := w.read(address, "x"); a.Refused != "address" || a.Why != "name" {
			t.Errorf("%s: %+v", address, a)
		}
	}
	if q, d := w.dns.questions(), w.dials(); len(q)+len(d) > 0 {
		t.Errorf("it looked up %v, and connected to %v", q, d)
	}
}

// A public name that leads into the cluster, to a private network or to a metadata service is refused. Nothing is opened.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestNamesThatLeadInsideAreRefused(t *testing.T) {
	w := newWorld(t, "45.79.0.1/32") // the API server's public address, set at installation
	for i, ip := range []string{
		"10.96.0.1",            // the API server's Service
		"172.18.0.2",           // a node, such as kind's
		"192.168.1.10",         //
		"169.254.169.254",      // a metadata service
		"100.100.100.200",      // Alibaba Cloud's
		"192.0.0.192",          // in IETF protocol assignments
		"127.0.0.1", "0.0.0.0", //
		"::1", "fe80::1", "fd00:ec2::254", "fd00:c1::a9fe:a9fe", "fd12:3456::1", // IPv6
		"2001:2::1", "3fff::1", "5f00::1", "100:0:0:1::1", // IPv6 blocks that aren't global
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", // IPv4 in IPv6
		"64:ff9b::a9fe:a9fe", "2002:a9fe:a9fe::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", //
		"224.0.0.1", "255.255.255.255", //
		"45.79.0.1", // set at installation
	} {
		name := fmt.Sprintf("inside-%d.example.net.", i)
		w.dns.set(name, records{addresses: []string{ip}})
		if a := w.read("https://"+strings.TrimSuffix(name, ".")+"/openapi.json", "x"); a.Refused != "address" || a.Why != "private" {
			t.Errorf("%s: %+v", ip, a)
		}
	}
	// One address inside is enough.
	w.dns.set("both.example.net.", records{addresses: []string{public, "10.0.0.7"}})
	if a := w.read("https://both.example.net/", "x"); a.Refused != "address" || a.Why != "private" {
		t.Errorf("both: %+v", a)
	}
	// So is an alias that leads inside.
	w.dns.set("alias.example.net.", records{alias: "kubernetes.default.svc.cluster.local.", addresses: []string{"10.96.0.1"}})
	if a := w.read("https://alias.example.net/", "x"); a.Refused != "address" || a.Why != "private" {
		t.Errorf("alias: %+v", a)
	}
	if d := w.dials(); len(d) > 0 {
		t.Errorf("it connected to %v", d)
	}
}

// A Service of type ExternalName is an alias: DNS answers with a CNAME. It could lead to another Org's Service.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestAServiceThatIsAnAliasIsRefused(t *testing.T) {
	w := newWorld(t)
	w.dns.set("orders.acme.svc.cluster.local.", records{alias: "orders.birch.svc.cluster.local.", addresses: []string{"10.96.7.7"}})
	if a := w.read("http://orders.acme.svc:8080/openapi.json", "x"); a.Refused != "address" || a.Why != "alias" {
		t.Errorf("%+v", a)
	}
	// Nor may a Service of the Org lead to the node or a metadata service.
	for i, ip := range []string{"169.254.169.254", "100.100.100.200", "fd00:ec2::254", "fd00:c1::a9fe:a9fe"} {
		name := fmt.Sprintf("meta-%d.acme.svc.cluster.local.", i)
		w.dns.set(name, records{addresses: []string{ip}})
		if a := w.read(fmt.Sprintf("http://meta-%d.acme.svc:80/", i), "x"); a.Refused != "address" || a.Why != "private" {
			t.Errorf("%s: %+v", ip, a)
		}
	}
	if d := w.dials(); len(d) > 0 {
		t.Errorf("it connected to %v", d)
	}
}

// The search list of the reader's pod would make `orders.birch` into another Org's Service. The reader asks for the full name only.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestItAsksForTheFullNameOnly(t *testing.T) {
	w := newWorld(t)
	w.serve("orders.birch.svc.cluster.local.", "10.96.8.8", "443", true, text(openapi("", "x")))
	if a := w.read("https://orders.birch/openapi.json", "x"); !a.Unread {
		t.Errorf("%+v", a)
	}
	for _, q := range w.dns.questions() {
		if q != "orders.birch." {
			t.Errorf("it asked for %s", q)
		}
	}
	if d := w.dials(); len(d) > 0 {
		t.Errorf("it connected to %v", d)
	}
}

// A name whose address changes after the check doesn't reach the new address: the reader connects to the one that it checked.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestANameWhoseAddressChanges(t *testing.T) {
	w := newWorld(t)
	w.serve("", public, "443", true, text(openapi("", "x")))
	w.serve("", "127.0.0.1", "443", true, text(openapi("", "x")))
	w.dns.setFunc("rebind.example.net.", func(asked int) records {
		if asked == 0 {
			return records{addresses: []string{public}}
		}
		return records{addresses: []string{"127.0.0.1"}}
	})
	if a := w.read("https://rebind.example.net/", "x"); !slices.Equal(a.Found, []string{"x"}) {
		t.Errorf("%+v", a)
	}
	if d := w.dials(); !slices.Equal(d, []string{public + ":443"}) {
		t.Errorf("it connected to %v", d)
	}
	// The next read looks up again, and is refused: it keeps nothing.
	if a := w.read("https://rebind.example.net/", "x"); a.Refused != "address" || a.Why != "private" {
		t.Errorf("%+v", a)
	}
}

// A redirect isn't followed, to a place inside or outside.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestARedirectIsNotFollowed(t *testing.T) {
	w := newWorld(t)
	inside := w.serve("", "10.96.0.1", "443", true, text(openapi("", "x")))
	outside := w.serve("other.example.net.", "93.184.215.20", "443", true, text(openapi("", "x")))
	for _, to := range []string{"https://10.96.0.1/", "https://kubernetes.default.svc/", "https://other.example.net/"} {
		w.serve("moved.example.net.", public, "443", true, func(rw http.ResponseWriter, q *http.Request) { http.Redirect(rw, q, to, http.StatusFound) })
		if a := w.read("https://moved.example.net/openapi.json", "x"); !a.Unread {
			t.Errorf("%s: %+v", to, a)
		}
	}
	if len(*inside)+len(*outside) > 0 {
		t.Error("it followed a redirect")
	}
}

// Each server that the document names gets the same check as its address.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestTheServersInTheDocument(t *testing.T) {
	w := newWorld(t)
	w.dns.set("api.example.net.", records{addresses: []string{public}})
	w.dns.set("internal.example.net.", records{addresses: []string{"10.0.0.9"}})
	w.dns.set("orders.acme.svc.cluster.local.", records{addresses: []string{"10.96.4.20"}})
	for i, c := range []struct {
		doc, which, why string
	}{
		{openapi(`"servers": [{"url": "https://api.example.net/v1"}],`, "x"), "", ""},
		// Both are checked, and allowed. Then the document is refused: a gateway sends a Tool's calls to one server.
		{openapi(`"servers": [{"url": "https://api.example.net/v1"}, {"url": "/v2"}],`, "x"), "document", "hosts"},
		{openapi(`"servers": [{"url": "http://orders.acme.svc:8080"}],`, "x"), "", ""},
		{openapi(`"servers": [{"url": "https://kubernetes.default.svc"}],`, "x"), "server", "name"},
		{openapi(`"servers": [{"url": "http://orders.birch.svc:8080"}],`, "x"), "server", "name"},
		{openapi(`"servers": [{"url": "http://169.254.169.254/latest"}],`, "x"), "server", "name"},
		{openapi(`"servers": [{"url": "//internal.example.net/v1"}],`, "x"), "server", "private"},
		{openapi(`"servers": [{"url": "https://{host}/v1", "variables": {"host": {"default": "api.example.net", "enum": ["api.example.net", "internal.example.net"]}}}],`, "x"), "server", "private"},
		{`{"openapi": "3.0.0", "paths": {"/a": {"servers": [{"url": "https://10.0.0.1"}], "get": {"operationId": "x"}}}}`, "server", "name"},
		{`{"openapi": "3.0.0", "paths": {"/a": {"get": {"operationId": "x", "servers": [{"url": "https://internal.example.net"}]}}}}`, "server", "private"},
		// A variable that the server doesn't define: the document was read, so it isn't "not read", which would be tried again and again.
		{openapi(`"servers": [{"url": "https://{tenant}.example.net"}],`, "x"), "server", "name"},
		{openapi(`"servers": [{"url": "https://api.example.net/{version}"}],`, "x"), "server", "name"},
	} {
		name := fmt.Sprintf("doc-%d.example.net.", i)
		w.serve(name, fmt.Sprintf("93.184.216.%d", i+1), "443", true, text(c.doc))
		a := w.read("https://"+strings.TrimSuffix(name, ".")+"/openapi.json", "x")
		if c.which == "" && !slices.Equal(a.Found, []string{"x"}) || a.Refused != c.which || a.Why != c.why {
			t.Errorf("%d: %+v", i, a)
		}
	}
	for _, d := range w.dials() {
		if !strings.HasPrefix(d, "93.184.216.") {
			t.Errorf("it connected to a server in a document, %s", d)
		}
	}
}

// Too many servers is "not read", and it's found out before they are made: an Org's document mustn't keep one of the five slots for long, or
// fill the reader's memory.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestTooManyServers(t *testing.T) {
	w := newWorld(t)
	enum := make([]string, 100_000) // before the fix, 200 MB of addresses, and minutes
	for i := range enum {
		enum[i] = fmt.Sprintf("%q", fmt.Sprint(i))
	}
	long := "https://api.example.net/" + strings.Repeat("a", 2000) + "/{v}"
	three := `{"a": {"default": "0", "enum": ["0","1","2","3","4","5","6","7"]}, "b": {"default": "0", "enum": ["0","1","2","3","4","5","6","7"]}, "c": {"default": "0", "enum": ["0","1"]}}`
	for i, servers := range []string{
		`"servers": [{"url": "` + long + `", "variables": {"v": {"default": "0", "enum": [` + strings.Join(enum, ",") + `]}}}],`,
		`"servers": [{"url": "https://{a}{b}{c}.example.net", "variables": ` + three + `}],`, // 128 addresses, from three short lists
	} {
		name := fmt.Sprintf("many-%d.example.net.", i)
		w.serve(name, fmt.Sprintf("93.184.219.%d", i+1), "443", true, text(openapi(servers, "x")))
		start := time.Now()
		if a := w.read("https://"+strings.TrimSuffix(name, ".")+"/openapi.json", "x"); !a.Unread {
			t.Errorf("%d: %+v", i, a)
		}
		if took := time.Since(start); took > longest/2 { // the race detector makes reading the document slow
			t.Errorf("%d: it took %s", i, took)
		}
	}
	// 64 are allowed.
	w.dns.set("api.example.net.", records{addresses: []string{public}})
	enum = enum[:mostServers-1]
	w.serve("sixty-four.example.net.", "93.184.219.9", "443", true,
		text(openapi(`"servers": [{"url": "https://api.example.net/{v}", "variables": {"v": {"default": "x", "enum": [`+strings.Join(enum, ",")+`]}}}],`, "x")))
	if a := w.read("https://sixty-four.example.net/openapi.json", "x"); !slices.Equal(a.Found, []string{"x"}) {
		t.Errorf("64: %+v", a)
	}
}

// parse stops when its time is up.
func TestParseStopsInTime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	doc := openapi(`"servers": [{"url": "https://{v}.example.net", "variables": {"v": {"default": "a"}}}],`, "x")
	if _, _, err := parse(ctx, []byte(doc), &url.URL{Scheme: "https", Host: "docs.example.net"}); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

// What can't be read is only "not read": nothing says what answered.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestWhatCantBeRead(t *testing.T) {
	w := newWorld(t)
	w.reader.longest = 500 * time.Millisecond
	huge := `{"openapi": "3.0.0", "paths": {}, "x": "` + strings.Repeat("a", largest) + `"}`
	bomb := "openapi: 3.0.0\na: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\n" +
		"d: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: &f [*e,*e,*e,*e,*e,*e,*e,*e,*e,*e]\n" +
		"g: &g [*f,*f,*f,*f,*f,*f,*f,*f,*f,*f]\nh: &h [*g,*g,*g,*g,*g,*g,*g,*g,*g,*g]\ni: &i [*h,*h,*h,*h,*h,*h,*h,*h,*h,*h]\n"
	for i, h := range []http.HandlerFunc{
		func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "internal banner: ateapi 1.0.1", http.StatusInternalServerError)
		},
		func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "the kubelet's own page", http.StatusNotFound)
		},
		func(rw http.ResponseWriter, _ *http.Request) { http.Error(rw, "", http.StatusUnauthorized) },
		text(huge),
		text("not a document"),
		text(`{"swagger": "2.0", "paths": {"/a": {"get": {"operationId": "x"}}}}`),
		text(bomb),
		func(rw http.ResponseWriter, q *http.Request) { <-q.Context().Done() }, // too slow
	} {
		name := fmt.Sprintf("unread-%d.example.net.", i)
		w.serve(name, fmt.Sprintf("93.184.217.%d", i+1), "443", true, h)
		start := time.Now()
		a := w.read("https://"+strings.TrimSuffix(name, ".")+"/openapi.json", "x")
		if !a.Unread || a.Found != nil || a.Refused != "" {
			t.Errorf("%d: %+v", i, a)
		}
		if b, _ := json.Marshal(a); string(b) != `{"unread":true}` {
			t.Errorf("%d: it says more: %s", i, b)
		}
		if time.Since(start) > 2*time.Second {
			t.Errorf("%d: it took %s", i, time.Since(start))
		}
	}
	// No name, and nothing that listens.
	if a := w.read("https://nobody.example.net/", "x"); !a.Unread {
		t.Errorf("no such name: %+v", a)
	}
	w.dns.set("closed.example.net.", records{addresses: []string{"93.184.218.1"}})
	if a := w.read("https://closed.example.net/", "x"); !a.Unread {
		t.Errorf("closed: %+v", a)
	}
}

// It sends no credential, uses no proxy of the environment, and follows no reference to another document.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestItSendsNothingElsewhere(t *testing.T) {
	proxied := make(chan string, 10)
	proxy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) { proxied <- q.Host }))
	defer proxy.Close()
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("ALL_PROXY", proxy.URL)

	w := newWorld(t)
	other := w.serve("other.example.net.", "93.184.215.30", "443", true, text(openapi("", "x")))
	doc := `{"openapi": "3.0.0", "paths": {"/a": {"$ref": "https://other.example.net/paths.json"}, "/b": {"get": {"$ref": "https://other.example.net/op.json"}}}}`
	got := w.serve("docs.example.net.", public, "443", true, text(doc))
	// The path item that's a $ref is refused: the operation could be there, and nothing would check it.
	if a := w.read("https://docs.example.net/openapi.json?version=2", "x"); a.Found != nil || a.Unread || a.Refused != "document" || a.Why != "path" {
		t.Errorf("%+v", a)
	}
	if len(*got) != 1 {
		t.Fatalf("%d requests", len(*got))
	}
	q := (*got)[0]
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if q.Header.Get(h) != "" {
			t.Errorf("it sent %s", h)
		}
	}
	if q.URL.RequestURI() != "/openapi.json?version=2" || q.Host != "docs.example.net" {
		t.Errorf("it asked for %s at %s", q.URL.RequestURI(), q.Host)
	}
	if len(*other) > 0 {
		t.Error("it followed a reference")
	}
	select {
	case host := <-proxied:
		t.Errorf("it used the proxy, for %s", host)
	default:
	}
	if d := w.dials(); !slices.Equal(d, []string{public + ":443"}) {
		t.Errorf("it connected to %v", d)
	}
}

// --- the program's two sides ---

// The reader answers the controller's question for a document. A question that's broken, or has a field that it doesn't know, is
// refused.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestTheHandler(t *testing.T) {
	w := newWorld(t)
	w.serve("docs.example.net.", public, "443", true, text(openapi("", "x")))
	s := httptest.NewServer(w.reader.Handler(discard()))
	defer s.Close()
	c := NewClient(s.URL)
	if found, err := c.Operations(t.Context(), "https://docs.example.net/openapi.json", "acme", []string{"x", "y"}); err != nil || !slices.Equal(found.Operations, []string{"x"}) || found.Hash == "" {
		t.Errorf("%v %v", found, err)
	}
	for _, body := range []string{"", "{", `{"address": "https://docs.example.net/", "org": "acme", "credential": "x"}`} {
		answer, err := http.Post(s.URL+Path, "application/json", strings.NewReader(body))
		if err != nil || answer.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %v %v", body, answer.StatusCode, err)
		}
	}
	if answer, err := http.Get(s.URL + Path); err != nil || answer.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %v %v", answer.StatusCode, err)
	}
}

// Five at once in one replica, for all Orgs. The sixth gets an answer at once, and tries again later.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestItReadsFiveAtOnce(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	waiting := w.serve("slow.example.net.", public, "443", true, func(rw http.ResponseWriter, _ *http.Request) { <-release; _, _ = rw.Write([]byte(openapi("", "x"))) })
	s := httptest.NewServer(w.reader.Handler(discard()))
	defer s.Close()
	c := NewClient(s.URL)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(release)
	for range AtOnce {
		wg.Go(func() { _, _ = c.Operations(context.Background(), "https://slow.example.net/", "acme", []string{"x"}) })
	}
	for deadline := time.Now().Add(5 * time.Second); w.count(waiting) < AtOnce; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the five don't arrive")
		}
	}
	if _, err := c.Operations(t.Context(), "https://slow.example.net/", "acme", []string{"x"}); err == nil || err.Error() != "NoAnswer: the reader is busy" {
		t.Errorf("the sixth: %v", err)
	}
}

// The controller's messages have only words of its own, and names that it asked for. Any other answer of the reader counts as not read.
// No message shows the address's query.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
// Rule: SECURITY.md#what-counts
func TestTheClientSaysOnlyWhatItKnows(t *testing.T) {
	for _, c := range []struct {
		answer, reason, says string
	}{
		{`{"found": ["x"]}`, "NoAnswer", "its copy of the document doesn't pass"},
		{`{"unread": true}`, "NoAnswer", "openapi https://docs.example.net: the document could not be read"},
		{`{"refused": "address", "why": "private"}`, "HostNotAllowed", "openapi https://docs.example.net leads to an address inside the cluster or in a private network"},
		{`{"refused": "server", "why": "alias"}`, "HostNotAllowed", "a server that the document names is a Service"},
		{`{"refused": "server", "why": "the kubelet said hello"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"found": ["not asked"]}`, "NoAnswer", "the reader's answer can't be read"},
		{`not json`, "NoAnswer", "the reader's answer can't be read"},
		// A refused document. The message names only an operation that was asked for, and a header that a model may not set.
		{`{"refused": "document", "why": "header", "operation": "x", "header": "authorization"}`, "UnsafeDocument", "operation x has the header parameter authorization"},
		{`{"refused": "document", "why": "header", "operation": "x", "header": "x-forwarded-*"}`, "UnsafeDocument", "operation x has a header parameter that starts with x-forwarded-"},
		// Only a name of the fixed list: never one that the document wrote.
		{`{"refused": "document", "why": "header", "operation": "x", "header": "x-forwarded-for"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"refused": "document", "why": "header", "operation": "x", "header": "x-request-id"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"refused": "document", "why": "header", "operation": "x", "header": "x-forwarded-for: the kubelet"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"refused": "document", "why": "header", "operation": "not asked", "header": "host"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"refused": "document", "why": "duplicate", "operation": "x"}`, "UnsafeDocument", "two operations have the operationId x"},
		{`{"refused": "document", "why": "duplicate", "operation": "get_secret"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"refused": "document", "why": "ref", "operation": "x"}`, "UnsafeDocument", "operation x has a $ref"},
		{`{"refused": "document", "why": "path"}`, "UnsafeDocument", "a path item is a $ref"},
		{`{"refused": "document", "why": "hosts"}`, "UnsafeDocument", "more than one host"},
		{`{"refused": "document", "why": "hosts", "operation": "x"}`, "NoAnswer", "the reader's answer can't be read"},
		{`{"refused": "document", "why": "size"}`, "TooLarge", "more than 960 KiB"},
		{`{"refused": "document", "why": "the kubelet said hello"}`, "NoAnswer", "the reader's answer can't be read"},
	} {
		s := httptest.NewServer(text(c.answer))
		found, err := NewClient(s.URL).Operations(t.Context(), "https://docs.example.net/openapi.json?token=secret", "acme", []string{"x"})
		s.Close()
		switch {
		case c.reason == "" && (err != nil || !slices.Equal(found.Operations, []string{"x"})):
			t.Errorf("%s: %v %v", c.answer, found, err)
		case c.reason != "" && (err == nil || !strings.HasPrefix(err.Error(), c.reason+": ") || !strings.Contains(err.Error(), c.says)):
			t.Errorf("%s: %v", c.answer, err)
		case err != nil && strings.Contains(err.Error(), "secret"):
			t.Errorf("%s: it shows the address's query: %v", c.answer, err)
		}
	}
	if _, err := NewClient("").Operations(t.Context(), "https://docs.example.net/", "acme", nil); err == nil || !strings.HasPrefix(err.Error(), "NoAnswer") {
		t.Errorf("no reader: %v", err)
	}
	if _, err := NewClient("http://127.0.0.1:1").Operations(t.Context(), "https://docs.example.net/", "acme", nil); err == nil || !strings.HasPrefix(err.Error(), "NoAnswer") {
		t.Errorf("reader down: %v", err)
	}
}

// The reader asks the name servers of its pod, for IPv4 and IPv6, and doesn't use the pod's search list.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestNameservers(t *testing.T) {
	file := t.TempDir() + "/resolv.conf"
	conf := "search acme.svc.cluster.local svc.cluster.local cluster.local\nnameserver 10.96.0.10\nnameserver fd00::a\noptions ndots:5\n"
	if err := os.WriteFile(file, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Nameservers(file); err != nil || !slices.Equal(got, []string{"10.96.0.10:53", "[fd00::a]:53"}) {
		t.Errorf("%v %v", got, err)
	}
}
