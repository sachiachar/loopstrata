package sandboxes

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// signer is a certificate authority.
type signer struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newSigner(t *testing.T) *signer {
	s := &signer{}
	s.cert, s.key = s.sign(t, &x509.Certificate{IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign})
	return s
}

var serial int64

func (s *signer) sign(t *testing.T, c *x509.Certificate) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial++
	c.SerialNumber, c.Subject = big.NewInt(serial), pkix.Name{CommonName: fmt.Sprint("test ", serial)}
	c.NotBefore, c.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	by, with := s.cert, s.key
	if by == nil {
		by, with = c, key
	}
	der, err := x509.CreateCertificate(rand.Reader, c, by, &key.PublicKey, with)
	if err != nil {
		t.Fatal(err)
	}
	made, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return made, key
}

func (s *signer) pair(t *testing.T, name string) tls.Certificate {
	cert, key := s.sign(t, &x509.Certificate{DNSNames: []string{name}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}})
	return tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}
}

func write(t *testing.T, file string, blocks ...*pem.Block) {
	t.Helper()
	var b bytes.Buffer
	for _, x := range blocks {
		pem.Encode(&b, x)
	}
	if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writePair(t *testing.T, file string, p tls.Certificate) {
	key, err := x509.MarshalPKCS8PrivateKey(p.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, &pem.Block{Type: "CERTIFICATE", Bytes: p.Certificate[0]}, &pem.Block{Type: "PRIVATE KEY", Bytes: key})
}

// router plays Substrate's router, and the sandboxes behind it.
type router struct {
	net.Listener
	settings Settings
	clients  *signer // signs the proxy's certificate
	servers  *signer // signs the router's

	mu     sync.Mutex
	boxes  map[string]*box     // by <atespace>/<name>
	open   int                 // tunnels
	shown  []string            // the serial number of each client's certificate
	hellos map[net.Conn]string // the serial number of the router's own, for each connection
	asked  map[string]int      // the CONNECTs by that number
	served tls.Certificate
}

// box is a sandbox. What's nil is as a good agent does it.
type box struct {
	connect func(c net.Conn)                                    // instead of the router's 200
	health  func(c net.Conn, r *http.Request)                   // answers /healthz
	message func(c net.Conn, in *bufio.Reader, r *http.Request) // answers a message, whose body it hasn't read
	after   func(c net.Conn)                                    // after an answer to a message
	asked   []string                                            // each request's method and path
	got     []string                                            // each message
	headers []http.Header                                       // of each message
	to      []string                                            // the address in each CONNECT
}

const okay = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 74\r\n\r\n{\"message\":{\"messageId\":\"m1\",\"role\":\"ROLE_AGENT\",\"parts\":[{\"text\":\"hi\"}]}}"

func newRouter(t *testing.T) *router {
	t.Helper()
	r := &router{boxes: map[string]*box{}, hellos: map[net.Conn]string{}, asked: map[string]int{}, clients: newSigner(t), servers: newSigner(t)}
	r.served = r.servers.pair(t, "localhost")
	pool := x509.NewCertPool()
	pool.AddCert(r.clients.cert)
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			c := r.served
			r.hellos[h.Conn] = c.Leaf.SerialNumber.String()
			return &c, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	r.Listener = l
	t.Cleanup(func() { l.Close() })
	dir := t.TempDir()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	r.settings = Settings{Router: "localhost:" + port, Certificate: filepath.Join(dir, "pair.pem"), Authorities: filepath.Join(dir, "ca.pem")}
	writePair(t, r.settings.Certificate, r.clients.pair(t, "proxy"))
	write(t, r.settings.Authorities, &pem.Block{Type: "CERTIFICATE", Bytes: r.servers.cert.Raw})
	log.SetOutput(io.Discard)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go r.serve(c)
		}
	}()
	return r
}

func (r *router) set(f func()) { r.mu.Lock(); defer r.mu.Unlock(); f() }

func (r *router) box(name string) *box {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.boxes[name] == nil {
		r.boxes[name] = &box{}
	}
	return r.boxes[name]
}

func (r *router) serve(c net.Conn) {
	defer c.Close()
	in := bufio.NewReader(c)
	first, err := http.ReadRequest(in)
	if err != nil || first.Method != http.MethodConnect {
		return
	}
	b := r.box(first.Header.Get("Ate-Target-Actor"))
	r.set(func() {
		b.to = append(b.to, first.Host)
		r.open++
		r.asked[r.hellos[c.(*tls.Conn).NetConn()]]++
		r.shown = append(r.shown, c.(*tls.Conn).ConnectionState().PeerCertificates[0].SerialNumber.String())
	})
	defer r.set(func() { r.open-- })
	var connect func(net.Conn)
	r.set(func() { connect = b.connect })
	if connect != nil {
		connect(c)
		return
	}
	io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
	for {
		q, err := http.ReadRequest(in)
		if err != nil {
			return
		}
		var health func(net.Conn, *http.Request)
		var message func(net.Conn, *bufio.Reader, *http.Request)
		var after func(net.Conn)
		r.set(func() {
			b.asked = append(b.asked, q.Method+" "+q.URL.String())
			health, message, after = b.health, b.message, b.after
		})
		switch {
		case q.URL.Path == "/healthz" && health != nil:
			health(c, q)
		case q.URL.Path == "/healthz":
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		case message != nil:
			r.set(func() { b.got, b.headers = append(b.got, ""), append(b.headers, q.Header) })
			message(c, in, q)
			return
		default:
			body, _ := io.ReadAll(q.Body)
			q.Header.Set("Test-Host", q.Host)
			r.set(func() { b.got, b.headers = append(b.got, string(body)), append(b.headers, q.Header) })
			io.WriteString(c, okay)
			if after != nil {
				after(c)
			}
		}
	}
}

// messages is how many messages the sandbox got.
func (r *router) messages(name string) int {
	b := r.box(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(b.got)
}

// checks is how often it was asked /healthz.
func (r *router) checks(name string) (n int) {
	b := r.box(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range b.asked {
		if a == "GET /healthz" {
			n++
		}
	}
	return n
}

// tunnelsTo is how often a tunnel to it was asked for.
func (r *router) tunnelsTo(name string) int {
	b := r.box(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(b.to)
}
