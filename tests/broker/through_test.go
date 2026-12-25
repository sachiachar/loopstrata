package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// aRouter plays Substrate's router: it wants a client's certificate, and gives tunnels to one agent.
func aRouter(t *testing.T, agent http.Handler) (*tunnels, *atomic.Int64) {
	t.Helper()
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	of := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		DNSNames: []string{"router.test"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, of, of, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, _ := x509.MarshalPKCS8PrivateKey(key)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	bundle := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), cert...)
	os.WriteFile(filepath.Join(dir, "bundle"), bundle, 0o600)
	os.WriteFile(filepath.Join(dir, "ca"), cert, 0o600)
	pair, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(cert)

	behind := httptest.NewServer(agent)
	t.Cleanup(behind.Close)
	var opened atomic.Int64
	router := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Header.Get("Ate-Target-Actor") != "space/one" || r.Host != "one:8080" {
			http.Error(w, "no such sandbox", http.StatusServiceUnavailable)
			return
		}
		opened.Add(1)
		to, err := net.Dial("tcp", behind.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		from, _, _ := http.NewResponseController(w).Hijack()
		io.WriteString(from, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { io.Copy(to, from); to.Close() }()
		go func() { io.Copy(from, to); from.Close() }()
	}))
	router.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	router.StartTLS()
	t.Cleanup(router.Close)
	return &tunnels{router: router.Listener.Addr().String(), name: "router.test", bundle: filepath.Join(dir, "bundle"), ca: filepath.Join(dir, "ca"), sandbox: "space/one", port: 8080}, &opened
}

func TestARequestThroughATunnel(t *testing.T) {
	up := httptest.NewServer(upstream())
	defer up.Close()
	r, opened := aRouter(t, newAgent("", up.URL).handler())
	for range 2 {
		if got := r.ask("POST", "/message?id=a", http.Header{}, time.Second, true); got.Status != 200 || got.Failed != "" {
			t.Fatalf("got %+v", got)
		}
	}
	if n := opened.Load(); n != 1 {
		t.Errorf("a kept tunnel is used again, and %d were opened", n)
	}
	if got := r.ask("GET", "/arrived?id=a", http.Header{}, time.Second, false); !strings.Contains(got.Body, `"arrived":2`) {
		t.Errorf("both messages count: %+v", got)
	}
	r.sandbox = "space/two"
	if got := r.ask("GET", "/healthz", http.Header{}, time.Second, false); got.Failed != "connect" || !strings.Contains(got.Error, "503") {
		t.Errorf("a refused tunnel is said: %+v", got)
	}
}

// A message in a tunnel that breaks is never sent again, not even on a tunnel that was used before.
func TestThroughNeverRepeats(t *testing.T) {
	var got atomic.Int64
	r, _ := aRouter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			return
		}
		got.Add(1)
		c, _, _ := http.NewResponseController(w).Hijack()
		c.Close()
	}))
	if a := r.ask("GET", "/healthz", http.Header{}, time.Second, true); a.Status != 200 {
		t.Fatalf("got %+v", a)
	}
	if a := r.ask("POST", "/message", http.Header{}, time.Second, true); a.Failed != "request" || a.Status != 0 {
		t.Errorf("got %+v", a)
	}
	if n := got.Load(); n != 1 {
		t.Errorf("it was sent %d times", n)
	}
}

// Without a certificate that the router knows, the request ends before it's sent.
func TestThroughNeedsItsCertificate(t *testing.T) {
	r, opened := aRouter(t, http.NotFoundHandler())
	c, err := tls.Dial("tcp", r.router, &tls.Config{InsecureSkipVerify: true})
	if err == nil {
		io.WriteString(c, "CONNECT one:8080 HTTP/1.1\r\nHost: one:8080\r\nAte-Target-Actor: space/one\r\n\r\n")
		_, err = http.ReadResponse(bufio.NewReader(c), nil)
	}
	if err == nil || opened.Load() != 0 {
		t.Error("the stand-in for the router takes anybody, so the other tests show nothing")
	}
	r.name = "another.test"
	if got := r.ask("GET", "/healthz", http.Header{}, time.Second, false); got.Failed != "tls" {
		t.Errorf("a router with another name gets nothing: %+v", got)
	}
}
