package sandboxes

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

const maxHeaders = 32 << 10 // of an answer

// tunnel is a connection to one sandbox, through Substrate's router. It's HTTP/1.1. It carries /healthz and then one message at most, and no
// other request ever uses it: what's left of one user's reply reaches nobody else.
//
// Go's http.Client isn't used: it repeats requests and follows redirects by itself.
type tunnel struct {
	net.Conn
	reader *bufio.Reader
	forget func() bool
}

func (t *tunnel) Close() error {
	t.forget()
	return t.Conn.Close()
}

// readFiles reads the certificates.
func (b *Sandboxes) readFiles() error {
	pair, err := tls.LoadX509KeyPair(b.Certificate, b.Certificate)
	if err != nil {
		return err
	}
	pem, err := os.ReadFile(b.Authorities)
	if err != nil {
		return err
	}
	trusted := x509.NewCertPool()
	if !trusted.AppendCertsFromPEM(pem) {
		return fmt.Errorf("%s has no certificate", b.Authorities)
	}
	name, _, err := net.SplitHostPort(b.Router)
	if err != nil {
		return err
	}
	b.tls.Store(&tls.Config{RootCAs: trusted, ServerName: name, Certificates: []tls.Certificate{pair}})
	return nil
}

// open opens a tunnel. It closes when the context ends.
func (b *Sandboxes) open(ctx context.Context, to target) (*tunnel, error) {
	short, cancel := context.WithTimeout(ctx, b.times.open)
	defer cancel()
	c, err := (&tls.Dialer{Config: b.tls.Load()}).DialContext(short, "tcp", b.Router)
	if err != nil {
		return nil, err
	}
	t := &tunnel{Conn: c, reader: bufio.NewReader(c), forget: context.AfterFunc(ctx, func() { c.Close() })}
	until, _ := short.Deadline()
	t.SetDeadline(until)
	if err := t.connect(to); err != nil {
		t.Close()
		return nil, err
	}
	t.SetDeadline(time.Time{})
	return t, nil
}

// connect asks the router for the sandbox. Nothing is written into the tunnel before the router's whole answer is read.
func (t *tunnel) connect(to target) error {
	address := net.JoinHostPort(to.name, strconv.FormatInt(to.port, 10))
	if _, err := fmt.Fprintf(t, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nAte-Target-Actor: %s/%s\r\n\r\n", address, address, to.atespace, to.name); err != nil {
		return err
	}
	head, err := t.head()
	if err != nil {
		return err
	}
	a, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(head)), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	if a.StatusCode/100 != 2 {
		return fmt.Errorf("the router answers %d", a.StatusCode)
	}
	if t.reader.Buffered() > 0 {
		return errors.New("something is in the tunnel already")
	}
	return nil
}

// head is a request without its body.
func head(method, path, host string, headers http.Header, length int) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "%s %s HTTP/1.1\r\nHost: %s\r\n", method, path, host)
	if method != http.MethodGet {
		fmt.Fprintf(&out, "Content-Length: %d\r\n", length)
	}
	// Those that say where a request ends are only ours.
	headers.WriteSubset(&out, map[string]bool{"Host": true, "Content-Length": true, "Transfer-Encoding": true, "Trailer": true, "Connection": true})
	out.WriteString("\r\n")
	return out.Bytes()
}

type reply struct {
	status int
	header http.Header
	body   []byte
	last   bool // nothing may follow it in this tunnel: the sandbox ends the connection, or has sent more than the answer
}

// errForm is for an answer that two programs could read in two ways, or that's too long.
var errForm = errors.New("the answer has no good form")

// head reads an answer up to the empty line.
func (t *tunnel) head() ([]byte, error) {
	var head []byte
	for {
		line, err := t.reader.ReadSlice('\n')
		head = append(head, line...)
		if len(head) > maxHeaders {
			return nil, errForm
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
		if bytes.HasSuffix(head, []byte("\r\n\r\n")) || bytes.HasSuffix(head, []byte("\n\n")) {
			return head, nil
		}
	}
}

// read reads an answer, with at most this many bytes.
func (t *tunnel) read(most int64) (*reply, error) {
	head, err := t.head()
	if err != nil {
		return nil, err
	}
	// Go hides some of these headers when it reads the answer, so they're looked for first.
	lines := http.Header{}
	for line := range bytes.Lines(head) {
		if name, _, ok := bytes.Cut(line, []byte(":")); ok {
			lines.Add(string(bytes.TrimSpace(name)), "")
		}
	}
	if lines["Transfer-Encoding"] != nil && lines["Content-Length"] != nil || lines["Trailer"] != nil || lines["Content-Encoding"] != nil {
		return nil, errForm
	}
	all := bufio.NewReader(io.MultiReader(bytes.NewReader(head), t.reader))
	a, err := http.ReadResponse(all, nil)
	if err != nil || a.StatusCode < 200 {
		return nil, errForm
	}
	body, err := io.ReadAll(io.LimitReader(a.Body, most+1))
	if int64(len(body)) > most {
		return nil, errForm
	}
	if err != nil {
		return nil, err
	}
	return &reply{a.StatusCode, a.Header, body, a.Close || all.Buffered() > 0 || t.reader.Buffered() > 0}, nil
}
