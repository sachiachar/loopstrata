package modelservices

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testlog"
)

// secret is in all that the stand-in gets and sends where it must not show up.
const secret = "hunter2"

// begin starts a stand-in for a service, and gives a driver that connects there, whatever the host. Its certificate is for example.com and its
// subdomains, and the driver trusts it. At the end, no connection may be left.
func begin(t *testing.T, address string, answer http.HandlerFunc) *Driver {
	t.Helper()
	s := httptest.NewUnstartedServer(answer)
	s.Config.ErrorLog = log.New(io.Discard, "", 0) // a driver that refuses its certificate
	var open atomic.Int64
	s.Config.ConnState = func(_ net.Conn, now http.ConnState) {
		switch now {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed:
			open.Add(-1)
		}
	}
	s.StartTLS()
	t.Cleanup(func() {
		for end := time.Now().Add(5 * time.Second); open.Load() > 0 && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if n := open.Load(); n > 0 {
			t.Errorf("the driver left %d connections open", n)
			s.CloseClientConnections()
		}
		s.Close()
	})
	d := newDriver("openai-compatible", address)
	d.tls.RootCAs = s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	d.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, s.Listener.Addr().String())
	}
	return d
}

func provider(url string) drivers.Provider {
	return drivers.Provider{Name: "models", URL: url, Credential: drivers.NewCredential(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "models", Annotations: map[string]string{drivers.HostsAnnotation: "models.example.com"}},
		Data:       map[string][]byte{"api-key": []byte(secret)}})}
}

// noAnswer checks an error: its reason, its words, and that it has nothing but the host.
func noAnswer(t *testing.T, err error, says string) {
	t.Helper()
	e, ok := errors.AsType[*drivers.Error](err)
	if !ok || e.Reason != "NoAnswer" || !e.Again || !strings.Contains(e.Message, says) || !strings.Contains(e.Message, "models.example.com") {
		t.Errorf("%v, and not NoAnswer with %q", err, says)
	}
	for _, never := range []string{secret, "/v1", "https:", "127.0.0.1"} {
		if err != nil && strings.Contains(err.Error(), never) {
			t.Errorf("the message has %q: %v", never, err)
		}
	}
}

// Any status below 500 shows that a model service answers, and 500 or more that it doesn't. The driver asks once and follows no
// redirect.
func TestAnAnswerBelow500IsEnough(t *testing.T) {
	asked := 0
	status := 0
	d := begin(t, "", func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Location", "https://models.example.com/elsewhere")
		w.Header().Set("Set-Cookie", "session="+secret)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, secret)
	})
	for _, status = range []int{200, 204, 301, 307, 400, 401, 403, 404, 405, 421, 429, 500, 501, 502, 503, 529} {
		asked = 0
		err := d.Check(t.Context(), provider("https://models.example.com/v1"))
		if status < 500 && err != nil {
			t.Errorf("%d: %v", status, err)
		} else if status >= 500 {
			noAnswer(t, err, "an error of its own")
		}
		if asked != 1 { // so no redirect was followed
			t.Errorf("%d: asked %d times", status, asked)
		}
	}
}

// The check sends no credential, no cookie and nothing else from the url that could be secret. What it got from one call, it doesn't
// send with the next.
//
// Rule: SECURITY.md#what-counts
func TestItSendsNoCredential(t *testing.T) {
	var got []*http.Request
	d := begin(t, "", func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		w.Header().Set("Set-Cookie", "session="+secret)
	})
	for range 2 { // the second must not bring the first one's cookie
		if err := d.Check(t.Context(), provider("https://user:"+secret+"@models.example.com/v1?key="+secret)); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range got {
		if r.Method != http.MethodGet || r.URL.String() != "/v1" || r.Host != "models.example.com" || r.ContentLength != 0 {
			t.Errorf("%s %s at %s", r.Method, r.URL, r.Host)
		}
		for name := range r.Header {
			if name != "User-Agent" && name != "Connection" {
				t.Errorf("sends the header %s", name)
			}
		}
	}
	if len(got) != 2 {
		t.Errorf("asked %d times", len(got))
	}
}

// The status alone is the answer. A body that never ends doesn't hold up the check.
func TestItReadsNoBody(t *testing.T) {
	d := begin(t, "", func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done() // the body never ends
	})
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute) // so only the driver can end it
	t.Cleanup(cancel)
	if err := d.Check(ctx, provider("https://models.example.com")); err != nil {
		t.Error(err)
	}
}

// begin changes whom the driver trusts. This is the driver as the program has it.
func TestItTrustsNoCertificateThatNobodySigned(t *testing.T) {
	s := httptest.NewUnstartedServer(http.NotFoundHandler())
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	defer s.Close()
	d := OpenAICompatible()
	if err := d.Check(t.Context(), provider(s.URL)); err == nil || !strings.Contains(err.Error(), "an authority that the controller doesn't trust") {
		t.Errorf("%v, for a certificate that nobody signed", err)
	}
}

// A service that never answers counts as one without an answer once the time is over. The driver then closes the connection.
func TestASilentServiceLeavesNoConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ended := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			ended <- err
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = io.Copy(io.Discard, c) // it never answers
		ended <- err
	}()
	d := OpenAICompatible()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := d.Check(ctx, provider("https://"+l.Addr().String())); err == nil || !strings.Contains(err.Error(), "no answer in time") {
		t.Error(err)
	}
	if err := <-ended; err != nil {
		t.Errorf("the connection stays open: %v", err)
	}
}

// The driver `anthropic` calls Anthropic's own address, also if the provider has a url.
func TestAnthropicHasOneAddress(t *testing.T) {
	var asked string
	d := begin(t, "https://models.example.com", func(_ http.ResponseWriter, r *http.Request) { asked = r.Host })
	if err := d.Check(t.Context(), provider("https://other.example.com")); err != nil || asked != "models.example.com" {
		t.Errorf("asked %q: %v", asked, err)
	}
	if real := Anthropic(); real.address != "https://api.anthropic.com" {
		t.Error(real.address)
	}
}

// Each cause of a missing answer has a message of its own, because a person does something else about each.
func TestItSaysWhyThereIsNoAnswer(t *testing.T) {
	fine := func(http.ResponseWriter, *http.Request) {}
	fails := func(err error) func(*Driver) {
		return func(d *Driver) {
			d.dial = func(context.Context, string, string) (net.Conn, error) { return nil, err }
		}
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	garbage, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer garbage.Close()
	go func() {
		for {
			c, err := garbage.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, secret+" isn't HTTP\r\n\r\n")
			c.Close()
		}
	}()
	to := func(address string) func(*Driver) {
		return func(d *Driver) {
			d.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, network, address)
			}
		}
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	for _, c := range []struct {
		what, url string
		answer    http.HandlerFunc
		change    func(*Driver)
		says      string
	}{
		{"no such name", "", fine, fails(&net.DNSError{Err: secret, Name: secret, IsNotFound: true}), "there's no host with the name"},
		{"DNS is down", "", fine, fails(&net.DNSError{Err: secret, Name: secret, IsTimeout: true}), "can't be looked up"},
		{"nothing listens", "", fine, to(closed.Addr().String()), "refuses the connection"},
		{"nobody trusts it", "", fine, func(d *Driver) { d.tls.RootCAs = x509.NewCertPool() }, "an authority that the controller doesn't trust"},
		{"it has expired", "", fine, func(d *Driver) {
			d.tls.Time = func() time.Time { return time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC) }
		}, "isn't valid"},
		{"it's for another name", "https://not.models.example.com/v1", fine, func(*Driver) {}, "isn't valid"},
		{"it hangs", "", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, func(*Driver) {}, "no answer in time"},
		{"it isn't HTTP", "http://models.example.com/v1", fine, to(garbage.Addr().String()), "doesn't speak HTTP"},
		{"it isn't TLS", "", fine, to(garbage.Addr().String()), "doesn't speak HTTP"},
		{"an answer without an end", "", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Long", strings.Repeat(secret, 100_000))
		}, func(*Driver) {}, "fails"},
	} {
		t.Run(c.what, func(t *testing.T) {
			d := begin(t, "", c.answer)
			c.change(d)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if c.url == "" {
				c.url = "https://models.example.com/v1"
			}
			noAnswer(t, d.Check(ctx, provider(c.url)), c.says)
		})
	}
	if logged.Len() > 0 {
		t.Errorf("logged %s", &logged)
	}
}

// Go's own client logs what comes before it has asked.
func TestItLogsNothingThatAServiceSends(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, secret+" isn't HTTP\r\n\r\n")
			c.Close()
		}
	}()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	for range 1000 { // whether it comes first is chance
		if err := OpenAICompatible().Check(t.Context(), provider("http://"+l.Addr().String())); err == nil {
			t.Fatal("that's no answer")
		}
	}
	if logged.Len() > 0 {
		t.Errorf("logged %.200s", &logged)
	}
}

// An early answer, such as 103, isn't the answer. The one after it counts.
func TestTheAnswerAfterAnEarlyOneCounts(t *testing.T) {
	d := begin(t, "", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	noAnswer(t, d.Check(t.Context(), provider("https://models.example.com")), "503")
}

// An address that isn't a usable http address is refused. The message doesn't repeat it, since it can hold a secret.
func TestAnAddressThatCantBeRead(t *testing.T) {
	for _, address := range []string{"https://models.example.com/%zz" + secret, "https:///" + secret, "ftp://models.example.com/" + secret} {
		err := OpenAICompatible().Check(t.Context(), provider(address))
		if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != "Refused" || strings.Contains(e.Message, secret) {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// The gateway sends the credential there, so the Secret must name them.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestHostsAreWhereTheGatewaySendsTheCredential(t *testing.T) {
	oauth := func(to string) drivers.Provider {
		return drivers.Provider{URL: "https://models.example.com", Config: map[string]any{"auth": "oauth", "tokenUrl": to}}
	}
	for _, c := range []struct {
		d    *Driver
		p    drivers.Provider
		want []string
	}{
		{Anthropic(), drivers.Provider{}, []string{"api.anthropic.com"}},
		{OpenAICompatible(), provider("https://models.example.com"), nil}, // engine.Kit adds the url's
		{OpenAICompatible(), oauth("https://login.example.com:8443/token"), []string{"login.example.com"}},
		{OpenAICompatible(), oauth("https://login.example.com/%zz"), []string{""}},
	} {
		if got := c.d.Hosts(c.p); !slices.Equal(got, c.want) {
			t.Errorf("%q, not %q", got, c.want)
		}
	}
	if provider("").Credential.Allows("") == nil {
		t.Error("a Secret allows a tokenUrl that can't be read")
	}
}

// The gateway gets a whole address, also for a service whose provider has no url. A url doesn't change an address that's fixed.
func TestAddressIsWhereTheGatewayCalls(t *testing.T) {
	for _, c := range []struct {
		d         *Driver
		url, want string
	}{
		{Anthropic(), "", "https://api.anthropic.com"},
		{Anthropic(), "https://models.example.com", "https://api.anthropic.com"},
		{OpenAICompatible(), "https://models.example.com/v1", "https://models.example.com/v1"},
		{OpenAICompatible(), "", ""},
	} {
		if got := c.d.Address(drivers.Provider{URL: c.url}); got != c.want {
			t.Errorf("with the url %q: %q, not %q", c.url, got, c.want)
		}
	}
}

// TestRealServices asks each real service once, without a key. It runs only with TRY_MODEL_SERVICES=1: CI must not depend on them.
//
// Runs with: Anthropic's and OpenAI's APIs (docs/COMPATIBILITY.md)
func TestRealServices(t *testing.T) {
	if os.Getenv("TRY_MODEL_SERVICES") == "" {
		t.Skip("TRY_MODEL_SERVICES isn't set")
	}
	for name, c := range map[string]struct {
		d   *Driver
		url string
	}{"anthropic": {Anthropic(), ""}, "openai-compatible": {OpenAICompatible(), "https://api.openai.com/v1"}} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		began := time.Now()
		err := c.d.Check(ctx, drivers.Provider{URL: c.url})
		cancel()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		t.Logf("%s: error %v, after %s", name, err, time.Since(began).Round(time.Millisecond))
	}
}

// With --debug, the call has a line. It has the host and the status, and not the path or what the service said.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestTheCallIsInTheDebugLog(t *testing.T) {
	d := begin(t, "", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, secret)
	})
	ctx, lines := testlog.Debug(t.Context())
	_ = d.Check(ctx, provider("https://models.example.com/v1"))
	text := strings.Join(lines(), "\n")
	if len(lines()) != 1 || !strings.Contains(text, `"driver":"openai-compatible","call":"GET models.example.com","answer":503`) || !strings.Contains(text, "NoAnswer") {
		t.Error(text)
	}
	if strings.Contains(text, secret) || strings.Contains(text, "/v1") {
		t.Error("it shows too much: " + text)
	}
}
