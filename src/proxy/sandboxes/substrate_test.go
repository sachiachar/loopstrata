package sandboxes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"loopstrata.org/proxy/message"
	"loopstrata.org/proxy/view"
)

// These run in a pod on a cluster with Substrate: tests/cluster/sandboxes.sh starts them. Elsewhere they're skipped, but for the reply's own. The agents are those of
// tests/broker. The API server is the pod's own, so no controller on the cluster sees these Orgs.
const (
	realOne, realTwo = "proxy-one", "proxy-two"
	realPort         = 8080
)

func realPlace(t *testing.T, names ...string) *place {
	t.Helper()
	router := os.Getenv("SUBSTRATE_ROUTER")
	if router == "" {
		t.Skip("SUBSTRATE_ROUTER isn't set: tests/cluster/sandboxes.sh does it")
	}
	return newPlaceAt(t, usual, &Settings{Router: router, Certificate: "/run/client/credential-bundle.pem", Authorities: "/run/client/router-ca.pem"}, "broker-test", names...)
}

// asks sends a message, whose reply comes after the silence.
func (p *place) asks(ctx context.Context, id string, silence time.Duration) (string, *Refused) {
	p.t.Helper()
	r := p.request()
	r.Message = toAgent(id, silence)
	reply, err := p.proxy.Send(ctx, r)
	if err == nil {
		return string(reply), nil
	}
	return "", err.(*Refused)
}

// toAgent is what the agent of tests/broker reads.
func toAgent(id string, silence time.Duration) []byte {
	return fmt.Appendf(nil, `{"id": %q, "silence": %q}`, id, silence)
}

func is(reply, id string) bool {
	var got struct {
		Message struct{ Parts []struct{ Text string } }
	}
	return json.Unmarshal([]byte(reply), &got) == nil && len(got.Message.Parts) == 1 && got.Message.Parts[0].Text == id
}

// This one needs no cluster: the proxy takes the reply of the agent that the others here use. Without it, only a run on a cluster would show that it doesn't.
func TestTheReplyOfTheTestAgent(t *testing.T) {
	program := filepath.Join(t.TempDir(), "agent")
	build := exec.Command("go", "build", "-o", program, ".")
	build.Dir = filepath.Join("..", "..", "..", "tests", "broker")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	counts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})) // where it counts its messages
	defer counts.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	agent := exec.Command(program, "agent", "-listen", address, "-direct", counts.URL)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer agent.Wait()
	defer agent.Process.Kill()
	eventually(t, "the agent answers", func() bool {
		a, err := http.Get("http://" + address + "/healthz")
		if err != nil {
			return false
		}
		a.Body.Close()
		return a.StatusCode == 200
	})
	a, err := http.Post("http://"+address+"/message:send", "application/json", bytes.NewReader(toAgent("one", 0)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	body, err := io.ReadAll(a.Body)
	if err != nil || a.StatusCode != 200 || !message.IsJSON(a.Header.Values("Content-Type")) {
		t.Fatal(a.Status, a.Header, err)
	}
	reply, err := message.Reply(body, "c1")
	if err != nil {
		t.Fatalf("the proxy refuses %s: %#v", body, err)
	}
	if !is(string(reply), "one") || is(string(reply), "two") {
		t.Errorf("the tests here don't read %s", reply)
	}
}

// realTunnels is how many connections this pod has to the router's port 8444.
func realTunnels(t *testing.T) (n int) {
	t.Helper()
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		all, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(all)) {
			if f := strings.Fields(line); len(f) > 3 && strings.HasSuffix(f[2], ":20FC") && f[3] == "01" {
				n++
			}
		}
	}
	return n
}

func half(all []time.Duration) string {
	slices.Sort(all)
	return fmt.Sprintf("half within %s, 99 of 100 within %s, the slowest %s", all[len(all)/2].Round(100*time.Microsecond),
		all[len(all)*99/100].Round(100*time.Microsecond), all[len(all)-1].Round(100*time.Microsecond))
}

// One after another: each gets its own reply. It also says what a request costs.
func TestSubstrateReplies(t *testing.T) {
	p := realPlace(t, realOne, realTwo)
	var took []time.Duration
	for i := range 200 {
		id, began := fmt.Sprint(p.name, "-", time.Now().UnixNano(), "-", i), time.Now()
		reply, no := p.asks(t.Context(), id, 0)
		if no != nil || !is(reply, id) {
			t.Fatal(i, reply, no, no.why())
		}
		took = append(took, time.Since(began))
	}
	t.Logf("SAW a whole request, with a new tunnel and /healthz: %s", half(took))
	w := &work{target: p.target(realOne)}
	took = nil
	for range 200 {
		began := time.Now()
		c, err := p.proxy.answers(t.Context(), w)
		if err != nil {
			t.Fatal(err)
		}
		took = append(took, time.Since(began))
		c.Close()
	}
	t.Logf("SAW only the tunnel and /healthz: %s", half(took))
}

func (r *Refused) why() string {
	if r == nil {
		return ""
	}
	return r.Why
}

func (p *place) target(name string) (is target) {
	cluster.Look(func(n view.Now) error {
		for _, t := range current(n, p.name, "helper") {
			if t.name == name {
				is = t
			}
		}
		return nil
	})
	return is
}

// Tunnels are as many as requests, and none at rest.
func TestSubstrateTunnels(t *testing.T) {
	p := realPlace(t, realOne, realTwo)
	p.proxy.times.every = time.Hour // no health check is counted
	eventually(t, "no tunnel at rest", func() bool { return realTunnels(t) == 0 })
	var all sync.WaitGroup
	var good atomic.Int64
	for i := range 80 {
		all.Go(func() {
			id := fmt.Sprint(p.name, "-", time.Now().UnixNano(), "-", i)
			if reply, no := p.asks(t.Context(), id, 10*time.Second); no != nil || !is(reply, id) {
				t.Error(i, reply, no, no.why())
			} else {
				good.Add(1)
			}
		})
	}
	most := 0
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		most = max(most, realTunnels(t))
	}
	all.Wait()
	rest := time.Now()
	eventually(t, "no tunnel after them", func() bool { return realTunnels(t) == 0 })
	t.Logf("SAW 80 requests at once: %d good replies, %d tunnels at most, and none %s after the last reply", good.Load(), most, time.Since(rest).Round(time.Millisecond))
	if most > 80 {
		t.Error("there are more tunnels than requests")
	}
}

// The script kills the worker when it reads KILL.
func TestSubstrateDeath(t *testing.T) {
	p := realPlace(t, realOne)
	eventually(t, "the sandbox", func() bool { return p.health(realOne) != nil })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	id := fmt.Sprint("death-", time.Now().UnixNano())
	ended := make(chan *Refused, 1)
	go func() { _, no := p.asks(ctx, id, 4*time.Minute); ended <- no }()
	time.Sleep(3 * time.Second)
	if p.underWay() == 0 {
		t.Fatal("the message isn't under way")
	}
	fmt.Println("KILL", id)
	began := time.Now()
	no := <-ended
	t.Logf("SAW the worker's death: %v, %s, %s after the script was told to kill it", no, no.why(), time.Since(began).Round(100*time.Millisecond))
	if no == nil || no.Answer != Interrupted {
		t.Error("it isn't Interrupted")
	}
	// The next message isn't sent: the sandbox is dead, and there's no other.
	began = time.Now()
	_, no = p.asks(ctx, id+"-next", 0)
	t.Logf("SAW the next message: %v, %s, after %s", no, no.why(), time.Since(began).Round(time.Millisecond))
	if no == nil || no.Answer != view.NotReady {
		t.Error("it isn't NotReady")
	}
	// With another sandbox on the list, that one gets each message.
	p.serves("v1", realPort, realOne, realTwo)
	for i := range 20 {
		next := fmt.Sprint(id, "-", i)
		if reply, no := p.asks(ctx, next, 0); no != nil || !is(reply, next) {
			t.Error(i, reply, no, no.why())
		}
	}
}

func TestSubstrateHold(t *testing.T) {
	p := realPlace(t, realTwo)
	ended := make(chan *Refused, 1)
	go func() {
		_, no := p.asks(t.Context(), fmt.Sprint("hold-", time.Now().UnixNano()), time.Minute)
		ended <- no
	}()
	time.Sleep(3 * time.Second)
	if p.underWay() == 0 {
		t.Fatal("the message isn't under way")
	}
	began := time.Now()
	p.hold()
	no := <-ended
	t.Logf("SAW a Hold: %v after %s", no, time.Since(began).Round(time.Millisecond))
	if no == nil || no.Answer != Interrupted || no.Hold == nil {
		t.Error("it isn't Interrupted by the Hold")
	}
	eventually(t, "no tunnel", func() bool { return realTunnels(t) == 0 })
	if _, no := p.asks(t.Context(), "never", 0); no == nil || no.Answer != view.Held {
		t.Error("the next one isn't Held:", no)
	}
}
