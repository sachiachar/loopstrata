package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// replica is one process of the program.
type replica struct {
	users, health string // addresses
	cmd           *exec.Cmd
	log           *output
	ended         chan error
}

func (p *place) starts(t *testing.T, more ...string) *replica {
	t.Helper()
	r := &replica{users: free(t), health: free(t), log: &output{}, ended: make(chan error, 1)}
	r.cmd = exec.Command(p.program, slices.Concat(p.args, []string{"--user-address", r.users, "--controller-address", free(t), "--health-address", r.health}, more)...)
	r.cmd.Stderr = r.log
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { r.ended <- r.cmd.Wait() }()
	t.Cleanup(func() {
		r.cmd.Process.Kill()
		if t.Failed() {
			for line := range strings.Lines(r.log.String()) {
				if !strings.Contains(line, `"status":200`) {
					t.Log(r.users, line)
				}
			}
		}
	})
	eventually(t, "a replica is ready", r.ready)
	return r
}

func (r *replica) ready() bool {
	a, err := http.Get("http://" + r.health + "/readyz")
	if err != nil {
		return false
	}
	a.Body.Close()
	return a.StatusCode == 200
}

// balancer says which replicas get new connections. A replica that stops gets them until the balancer has noticed.
type balancer struct {
	mu   sync.Mutex
	to   []string
	next int
}

func (b *balancer) pick() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	return b.to[b.next%len(b.to)]
}

func (b *balancer) set(f func([]string) []string) { b.mu.Lock(); defer b.mu.Unlock(); b.to = f(b.to) }

// The replicas are replaced one by one, as a Deployment does it, under load. No request fails, and no message comes twice.
func TestReplicasAreReplacedUnderLoad(t *testing.T) {
	t.Parallel()
	// Kubernetes needs a moment until a pod that stops gets no new connection.
	const notices = 5 * time.Second
	p := newPlace(t, "globex", "busy")
	p.router.delay = 200 * time.Millisecond
	begin := func() *replica { return p.starts(t, "--per-user", "100", "--per-user-minute", "1000000") }
	replicas := []*replica{begin(), begin()}
	b := &balancer{to: []string{replicas[0].users, replicas[1].users}}

	mine, err := tls.LoadX509KeyPair(p.edge, p.edge)
	if err != nil {
		t.Fatal(err)
	}
	send := func(c *http.Client, address, text string) (int, string) {
		r, _ := http.NewRequest("POST", "https://"+address+"/globex/busy/message:send", strings.NewReader(`{"message":{"messageId":"1","role":"ROLE_USER","parts":[{"text":"`+text+`"}]}}`))
		r.Header = http.Header{"Authorization": {"Bearer " + p.users["busy"]}, "A2a-Version": {"1.0"}, "Content-Type": {"application/json"}}
		a, err := c.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer a.Body.Close()
		body, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(body)
	}
	through := func(fresh bool) *http.Client {
		return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: fresh, MaxIdleConnsPerHost: 10,
			TLSClientConfig: &tls.Config{RootCAs: p.trusted, ServerName: "localhost", Certificates: []tls.Certificate{mine}}}}
	}
	for _, r := range replicas {
		eventually(t, "a replica answers", func() bool { status, _ := send(through(true), r.users, "first"); return status == 200 })
	}

	var sent, failed atomic.Int64
	var first atomic.Value
	var load sync.WaitGroup
	enough := make(chan struct{})
	stop := sync.OnceFunc(func() { close(enough); load.Wait() })
	defer stop()
	for i := range 20 {
		c := through(i%2 == 0) // half of them keep their connections
		load.Go(func() {
			for {
				select {
				case <-enough:
					return
				case <-time.After(10 * time.Millisecond):
				}
				address, text := b.pick(), fmt.Sprint("n", sent.Add(1))
				if status, body := send(c, address, text); status != 200 {
					failed.Add(1)
					first.CompareAndSwap(nil, fmt.Sprint(status, " ", body))
				}
			}
		})
	}

	for _, old := range replicas {
		now := begin()
		b.set(func(to []string) []string { return append(slices.Clone(to), now.users) })
		if err := old.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the old replica isn't ready", func() bool { return !old.ready() })
		time.Sleep(notices)
		b.set(func(to []string) []string {
			return slices.DeleteFunc(slices.Clone(to), func(a string) bool { return a == old.users })
		})
		select {
		case err := <-old.ended:
			if err != nil {
				t.Error("the old replica ended with", err)
			}
		case <-time.After(drain + 10*time.Second):
			t.Fatal("the old replica doesn't end")
		}
	}
	stop()

	if n := failed.Load(); n > 0 {
		t.Errorf("%d of %d requests failed. The first: %v", n, sent.Load(), first.Load())
	}
	p.router.mu.Lock()
	defer p.router.mu.Unlock()
	for i := range sent.Load() {
		if n := p.router.times[fmt.Sprint("n", i+1)]; n != 1 {
			t.Errorf("message %d arrived %d times", i+1, n)
		}
	}
	t.Log(sent.Load(), "requests")
}
