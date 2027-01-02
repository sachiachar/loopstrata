package substrate

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testcluster"
)

var cluster *testcluster.Cluster

func TestMain(m *testing.M) { testcluster.Main(m, &cluster) }

// --- a stand-in for ateapi, with certificates as Substrate makes them ---

type standIn struct {
	ateapi.UnimplementedControlServer
	mu     sync.Mutex
	spaces map[string]bool
	makes  int
	caller string                           // who called last, as its certificate says
	fail   func(method, space string) error // before anything is done
	lose   bool                             // make it, and say that it didn't answer

	templates map[string]*ateapi.ActorTemplate // these are in sandboxes_test.go, by atespace and name
	actors    map[string]*ateapi.Actor
	policies  map[string]*ateapi.EgressPolicy
	answers   chan error // how a start ends. Without one it goes on until its caller leaves
	crashes   bool       // a start that ends with FailedPrecondition crashed. Otherwise there was no worker for it
	log       []string   // what was changed, in order
}

func (s *standIn) set(change func()) { s.mu.Lock(); defer s.mu.Unlock(); change() }

func (s *standIn) who() string { s.mu.Lock(); defer s.mu.Unlock(); return s.caller }

func (s *standIn) begin(ctx context.Context, method, space string) error {
	if p, ok := peer.FromContext(ctx); ok {
		s.caller = p.AuthInfo.(credentials.TLSInfo).State.PeerCertificates[0].URIs[0].String()
	}
	if s.fail != nil {
		return s.fail(method, space)
	}
	return nil
}

func (s *standIn) ListAtespaces(ctx context.Context, r *ateapi.ListAtespacesRequest) (*ateapi.ListAtespacesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &ateapi.ListAtespacesResponse{}, s.begin(ctx, "list", "")
}

func (s *standIn) GetAtespace(ctx context.Context, r *ateapi.GetAtespaceRequest) (*ateapi.Atespace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := r.GetAtespace().GetName()
	if err := s.begin(ctx, "get", name); err != nil {
		return nil, err
	}
	if !s.spaces[name] {
		return nil, status.Error(codes.NotFound, "secret words")
	}
	return &ateapi.Atespace{Metadata: &ateapi.ResourceMetadata{Name: name}}, nil
}

func (s *standIn) CreateAtespace(ctx context.Context, r *ateapi.CreateAtespaceRequest) (*ateapi.Atespace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := r.GetAtespace().GetMetadata().GetName()
	if err := s.begin(ctx, "create", name); err != nil {
		return nil, err
	}
	if s.spaces[name] {
		return nil, status.Error(codes.AlreadyExists, "secret words")
	}
	s.spaces[name], s.makes = true, s.makes+1
	if s.lose {
		return nil, status.Error(codes.Unavailable, "secret words")
	}
	return r.GetAtespace(), nil
}

// DeleteAtespace refuses one that has an actor or a template, as Substrate does.
func (s *standIn) DeleteAtespace(ctx context.Context, r *ateapi.DeleteAtespaceRequest) (*ateapi.Atespace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := r.GetAtespace().GetName()
	if err := s.begin(ctx, "delete", name); err != nil {
		return nil, err
	}
	if !s.spaces[name] {
		return nil, status.Error(codes.NotFound, "secret words")
	}
	for in := range s.actors {
		if strings.HasPrefix(in, name+"/") {
			return nil, status.Error(codes.FailedPrecondition, "secret words")
		}
	}
	delete(s.spaces, name)
	return &ateapi.Atespace{}, nil
}

// authority signs certificates, as Substrate's own signers do.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	like := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, like, like, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return authority{cert, key}
}

func (a authority) pool() *x509.CertPool { p := x509.NewCertPool(); p.AddCert(a.cert); return p }

func (a authority) write(t *testing.T, file string) {
	t.Helper()
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sign is a key and its certificate in one file, as the kubelet writes them.
func (a authority) sign(t *testing.T, dns, spiffe string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	like := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	if dns != "" {
		like.DNSNames = []string{dns}
	}
	if spiffe != "" {
		u, _ := url.Parse(spiffe)
		like.URIs = []*url.URL{u}
	}
	der, err := x509.CreateCertificate(rand.Reader, like, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	private, _ := x509.MarshalPKCS8PrivateKey(key)
	return append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
}

const self = "spiffe://cluster.local/ns/loopstrata-system/sa/controller"

type files struct{ own, roots string }

// begin starts a stand-in whose certificate has this name, and a driver that calls it.
func begin(t *testing.T, name string) (*standIn, *Driver, files, authority, authority) {
	t.Helper()
	servers, clients := newAuthority(t), newAuthority(t)
	f := files{filepath.Join(t.TempDir(), "own.pem"), filepath.Join(t.TempDir(), "roots.pem")}
	if err := os.WriteFile(f.own, clients.sign(t, "", self), 0o600); err != nil {
		t.Fatal(err)
	}
	servers.write(t, f.roots)
	bundle := servers.sign(t, name, "")
	cert, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &standIn{spaces: map[string]bool{}, templates: map[string]*ateapi.ActorTemplate{}, actors: map[string]*ateapi.Actor{}, policies: map[string]*ateapi.EgressPolicy{},
		answers: make(chan error, 10)}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients.pool()})),
		grpc.KeepaliveParams(keepalive.ServerParameters{MaxConnectionAge: time.Second, MaxConnectionAgeGrace: time.Second}))
	ateapi.RegisterControlServer(server, s)
	go func() { _ = server.Serve(l) }()
	d := New(nil)
	d.dial = func() (*grpc.ClientConn, error) { return dialWith("dns:///"+l.Addr().String(), f.own, f.roots) }
	t.Cleanup(func() {
		if d.conn != nil {
			d.conn.Close()
		}
		server.Stop()
	})
	return s, d, f, servers, clients
}

var acme = drivers.Org{Name: "acme", UID: "3f9c21ab-1111-2222-3333-444444444444"}

// is fails unless the error has this reason, and says whether to try again soon. Nothing that ateapi said may be in it.
func is(t *testing.T, err error, reason string, again bool) {
	t.Helper()
	e, ok := errors.AsType[*drivers.Error](err)
	if !ok || e.Reason != reason || e.Again != again {
		t.Fatalf("%v, and not %s, again %v", err, reason, again)
	}
	if strings.Contains(e.Message, "secret words") {
		t.Errorf("the message repeats the product: %s", e.Message)
	}
}

// An Org gets one space, with part of its uid in the name. An Org that's made again gets another.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestTheSpace(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	for range 2 { // again, with nothing to do
		space, err := d.KeepSpace(t.Context(), drivers.Provider{}, acme)
		if err != nil || space != "acme-3f9c21ab" {
			t.Fatal(space, err)
		}
	}
	if s.makes != 1 || s.caller != self {
		t.Errorf("made %d, called by %s", s.makes, s.caller)
	}
	// The same name, and another uid: an Org that was made again gets another space.
	if space, err := d.KeepSpace(t.Context(), drivers.Provider{}, drivers.Org{Name: "acme", UID: "77aa11bb-1111"}); err != nil || space != "acme-77aa11bb" {
		t.Error(space, err)
	}
}

// The space goes, and its entry in the list. Another Org's stay, and its sandboxes are never held up by a restart.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestTheSpaceGoesWithItsOrg(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	d.kube = installed(t, "policies: []\n").kube
	d.share, d.settle = 0, 0
	one, two := drivers.Org{Name: "one", UID: "11111111-1111"}, drivers.Org{Name: "two", UID: "11111111-2222"}
	for _, o := range []drivers.Org{one, two} {
		if _, err := d.KeepSpace(t.Context(), nobody, o); err != nil {
			t.Fatal(err)
		}
	}
	ready(t, d, one.Name, two.Name)
	had := restarts(t)

	s.set(func() { s.actors[one.Marked()+"/left"] = &ateapi.Actor{} })
	is(t, d.RemoveSpace(t.Context(), nobody, one), "Refused", false)
	if !s.spaces[one.Marked()] || !strings.Contains(text(t), one.Marked()) {
		t.Error("it wasn't empty, and something of it is gone")
	}
	s.set(func() { clear(s.actors) })
	d.share = time.Minute
	for range 2 {
		if err := d.RemoveSpace(t.Context(), nobody, one); err != nil {
			t.Fatal(err)
		}
	}
	if s.spaces[one.Marked()] || !s.spaces[two.Marked()] {
		t.Errorf("there are %v", s.spaces)
	}
	if now := text(t); strings.Contains(now, one.Marked()) || !strings.Contains(now, two.Marked()) {
		t.Errorf("the list is\n%s", now)
	}
	if err := let(t, d, two.Marked(), two.Name); err != nil {
		t.Errorf("the other Org: %v", err)
	}
	if n := restarts(t) - had; n != 0 {
		t.Errorf("restarted %d times", n)
	}
}

// What can't be read is left as it is. Without a list, there's nothing to take off it.
func TestTheSpaceGoesAndItsListIsBad(t *testing.T) {
	_, d, _, _, _ := begin(t, serverName)
	d.kube = cluster.Controller
	if err := d.RemoveSpace(t.Context(), nobody, acme); err != nil {
		t.Errorf("no list: %v", err)
	}
	for _, bad := range []string{"{", "policies:\n- atespace: " + acme.Marked() + "\n  expires: never\n"} {
		t.Run("", func(t *testing.T) {
			installed(t, bad)
			is(t, d.RemoveSpace(t.Context(), nobody, acme), "Refused", false)
			if text(t) != bad {
				t.Error("it was changed")
			}
		})
	}
}

// The answer to the making of a space can be lost. The next run then finds the space, and makes no second one.
func TestALostAnswer(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	s.set(func() { s.lose = true })
	_, err := d.KeepSpace(t.Context(), drivers.Provider{}, acme)
	is(t, err, "NoAnswer", true)
	s.set(func() { s.lose = false })
	if space, err := d.KeepSpace(t.Context(), drivers.Provider{}, acme); err != nil || space != "acme-3f9c21ab" || s.makes != 1 {
		t.Error(space, err, s.makes)
	}
}

// If another run makes the space between the driver's look and its write, the driver takes it as made.
func TestTwoAtOnce(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	s.set(func() {
		s.fail = func(method, space string) error {
			if method == "create" {
				s.spaces[space] = true
			}
			return nil
		}
	})
	if space, err := d.KeepSpace(t.Context(), drivers.Provider{}, acme); err != nil || space != "acme-3f9c21ab" {
		t.Error(space, err)
	}
}

// Each error of Substrate gives the right reason, and says whether to try again. None leads to a second space.
func TestWhatItsAnswersMean(t *testing.T) {
	s, d, _, _, _ := begin(t, serverName)
	if err := d.Check(t.Context(), drivers.Provider{}); err != nil {
		t.Fatal(err)
	}
	for code, want := range map[codes.Code]struct {
		reason string
		again  bool
	}{
		codes.PermissionDenied: {"Refused", false}, codes.Unauthenticated: {"Refused", false}, codes.InvalidArgument: {"Refused", false}, codes.Unimplemented: {"Refused", false},
		codes.Unavailable: {"NoAnswer", true}, codes.ResourceExhausted: {"NoAnswer", true}, codes.Internal: {"NoAnswer", true}, codes.Unknown: {"NoAnswer", true}, codes.Aborted: {"NoAnswer", true},
	} {
		s.set(func() { s.fail = func(string, string) error { return status.Error(code, "secret words") } })
		is(t, d.Check(t.Context(), drivers.Provider{}), want.reason, want.again)
		_, err := d.KeepSpace(t.Context(), drivers.Provider{}, acme)
		is(t, err, want.reason, want.again)
	}
	if s.makes != 0 {
		t.Error("it made an atespace without knowing whether there was one")
	}
}

// The driver talks only to a server with Substrate's name, signed by Substrate's authority. It takes new certificates without a restart,
// and stops believing an old authority.
func TestWhoItTrusts(t *testing.T) {
	t.Run("a server with another name", func(t *testing.T) {
		s, d, _, _, _ := begin(t, "atenet-router.ate-system.svc")
		is(t, d.Check(t.Context(), drivers.Provider{}), "NoAnswer", true)
		if s.caller != "" {
			t.Error("it was called")
		}
	})
	t.Run("a server of another authority", func(t *testing.T) {
		s, d, f, _, _ := begin(t, serverName)
		newAuthority(t).write(t, f.roots)
		is(t, d.Check(t.Context(), drivers.Provider{}), "NoAnswer", true)
		if s.caller != "" {
			t.Error("it was called")
		}
	})
	t.Run("no files yet, and then they're there", func(t *testing.T) {
		_, d, f, servers, _ := begin(t, serverName)
		if err := os.Remove(f.roots); err != nil {
			t.Fatal(err)
		}
		is(t, d.Check(t.Context(), drivers.Provider{}), "NoAnswer", true)
		servers.write(t, f.roots)
		testcluster.Eventually(t, func() error { return d.Check(t.Context(), drivers.Provider{}) }) // the same driver
	})
	// Substrate ends a connection after an hour. The same driver must show the new certificate then, and believe the new authorities.
	t.Run("new files, and the same driver", func(t *testing.T) {
		s, d, f, _, clients := begin(t, serverName)
		if err := d.Check(t.Context(), drivers.Provider{}); err != nil || s.who() != self {
			t.Fatal(err, s.who())
		}
		if err := os.WriteFile(f.own, clients.sign(t, "", self+"-2"), 0o600); err != nil {
			t.Fatal(err)
		}
		testcluster.Eventually(t, func() error {
			if err := d.Check(t.Context(), drivers.Provider{}); err != nil || s.who() != self+"-2" {
				return fmt.Errorf("%v, called by %s", err, s.who())
			}
			return nil
		})
		newAuthority(t).write(t, f.roots)
		testcluster.Eventually(t, func() error {
			if d.Check(t.Context(), drivers.Provider{}) == nil {
				return errors.New("it still believes the old authority")
			}
			return nil
		})
	})
}

// A node that loses its power closes nothing: the connection stays, and nothing answers on it.
func TestADeadConnection(t *testing.T) {
	_, d, f, _, _ := begin(t, serverName)
	first, err := d.connection()
	if err != nil {
		t.Fatal(err)
	}
	behind := strings.TrimPrefix(first.Target(), "dns:///")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var mu sync.Mutex
	dead := false
	go func() {
		for n := 0; ; n++ {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", behind)
			if err != nil {
				return
			}
			pass := func(to, from net.Conn) { // the first connection goes silent
				b := make([]byte, 4096)
				for {
					k, err := from.Read(b)
					mu.Lock()
					silent := dead && n == 0
					mu.Unlock()
					if err != nil {
						if !silent { // a dead node doesn't close either
							to.Close()
						}
						return
					}
					if !silent {
						_, _ = to.Write(b[:k])
					}
				}
			}
			go pass(in, out)
			go pass(out, in)
		}
	}()
	through := New(nil)
	through.dial = func() (*grpc.ClientConn, error) { return dialWith("dns:///"+l.Addr().String(), f.own, f.roots) }
	defer func() { through.conn.Close() }()
	if err := through.Check(t.Context(), drivers.Provider{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	dead = true
	mu.Unlock()
	is(t, through.Check(t.Context(), drivers.Provider{}), "NoAnswer", true)
	if err := through.Check(t.Context(), drivers.Provider{}); err != nil {
		t.Error("it stays with the dead connection:", err)
	}
}
