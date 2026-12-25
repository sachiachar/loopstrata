package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// through reaches a sandbox as agent-proxy will: a CONNECT at the router's port 8444 with this pod's own certificate, and one request at a time in
// the tunnel. It never repeats a request by itself. Each request gives one line of JSON.
func through(args []string) error {
	f := flag.NewFlagSet("through", flag.ExitOnError)
	t := &tunnels{}
	f.StringVar(&t.router, "router", "atenet-router.ate-system.svc:8444", "the router's address for tunnels")
	f.StringVar(&t.name, "name", "atenet-router.ate-system.svc", "the name in the router's certificate")
	f.StringVar(&t.bundle, "cert", "/run/client/credential-bundle.pem", "this pod's certificate and key")
	f.StringVar(&t.ca, "ca", "/run/client/router-ca.pem", "the authorities that signed the router's certificate")
	f.StringVar(&t.sandbox, "sandbox", "", "<atespace>/<name>")
	f.IntVar(&t.port, "port", 80, "the port that the agent listens on")
	method, path := f.String("method", "GET", "the request's method"), f.String("path", "/healthz", "the request's path")
	limit := f.Duration("limit", 10*time.Second, "how long one request may take, with its tunnel")
	every, during := f.Duration("every", 0, "ask again so often"), f.Duration("for", 0, "and for so long. Without it, once")
	keep := f.Bool("keep", false, "use a tunnel again for the next request, until it fails")
	headers := http.Header{}
	f.Func("header", "a header of the request, as name=value. It can be given several times", func(s string) error {
		name, value, ok := strings.Cut(s, "=")
		if !ok {
			return fmt.Errorf("no = in it")
		}
		headers.Add(name, value)
		return nil
	})
	f.Parse(args)
	if _, name, ok := strings.Cut(t.sandbox, "/"); !ok || name == "" {
		return fmt.Errorf("-sandbox is needed, as <atespace>/<name>")
	}
	begin := time.Now()
	go func() { // `kubectl exec` can be cut on the way if nothing is written for minutes
		for range time.Tick(15 * time.Second) {
			fmt.Fprintln(os.Stderr, "still asking")
		}
	}()
	for {
		start := time.Now()
		got := t.ask(*method, *path, headers, *limit, *keep)
		got.At = start.Sub(begin).Seconds()
		json.NewEncoder(os.Stdout).Encode(got)
		if time.Since(begin) >= *during {
			return nil
		}
		time.Sleep(time.Until(start.Add(*every)))
	}
}

type tunnels struct {
	router, name, bundle, ca, sandbox string
	port                              int
	open                              *tunnel
}

type tunnel struct {
	net.Conn
	reader *bufio.Reader
}

// asked is what came of one request. Failed says in which step it ended: tls, connect or request.
type asked struct {
	At      float64 `json:"at"`      // when it began, in seconds
	Took    float64 `json:"took"`    // all of it
	Opening float64 `json:"opening"` // of which the tunnel took so long. 0 if one was open
	Status  int     `json:"status"`
	Body    string  `json:"body,omitempty"`
	Failed  string  `json:"failed,omitempty"`
	Error   string  `json:"error,omitempty"`
}

func (t *tunnels) ask(method, path string, headers http.Header, limit time.Duration, keep bool) (got asked) {
	start := time.Now()
	defer func() { got.Took = time.Since(start).Seconds() }()
	fail := func(step string, err error) asked {
		if t.open != nil {
			t.open.Close()
			t.open = nil
		}
		got.Failed, got.Error = step, err.Error()
		return got
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if t.open == nil {
		step, err := t.connect(ctx)
		got.Opening = time.Since(start).Seconds()
		if err != nil {
			return fail(step, err)
		}
	}
	t.open.SetDeadline(start.Add(limit))
	r, err := http.NewRequest(method, "http://"+strings.ReplaceAll(t.sandbox, "/", ".")+path, nil)
	if err != nil {
		return fail("request", err)
	}
	r.Header = headers.Clone()
	if err := r.Write(t.open); err != nil {
		return fail("request", err)
	}
	reply, err := http.ReadResponse(t.open.reader, r)
	if err != nil {
		return fail("request", err)
	}
	got.Status = reply.StatusCode
	body, err := io.ReadAll(io.LimitReader(reply.Body, 4<<10))
	got.Body = strings.TrimSpace(string(body))
	if err != nil {
		return fail("request", err)
	}
	if !keep || reply.Close {
		t.open.Close()
		t.open = nil
	}
	return got
}

// connect opens a tunnel, and says which step failed. The certificate is read each time, since it's replaced in the pod.
func (t *tunnels) connect(ctx context.Context) (string, error) {
	pair, err := tls.LoadX509KeyPair(t.bundle, t.bundle)
	if err != nil {
		return "tls", err
	}
	pem, err := os.ReadFile(t.ca)
	if err != nil {
		return "tls", err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return "tls", fmt.Errorf("%s has no certificate", t.ca)
	}
	d := tls.Dialer{Config: &tls.Config{RootCAs: pool, ServerName: t.name, Certificates: []tls.Certificate{pair}}}
	c, err := d.DialContext(ctx, "tcp", t.router)
	if err != nil {
		return "tls", err
	}
	if until, ok := ctx.Deadline(); ok {
		c.SetDeadline(until)
	}
	_, name, _ := strings.Cut(t.sandbox, "/")
	to := fmt.Sprintf("%s:%d", name, t.port)
	r := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: to}, Host: to, Header: http.Header{"Ate-Target-Actor": {t.sandbox}}}
	t.open = &tunnel{Conn: c, reader: bufio.NewReader(c)}
	if err := r.Write(c); err != nil {
		return "connect", err
	}
	reply, err := http.ReadResponse(t.open.reader, r)
	if err != nil {
		return "connect", err // with TLS 1.3, a certificate that the router refuses shows here
	}
	if reply.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(reply.Body, 4<<10))
		return "connect", fmt.Errorf("%s: %s", reply.Status, strings.TrimSpace(string(body)))
	}
	return "", nil
}
