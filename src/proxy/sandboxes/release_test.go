package sandboxes

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"loopstrata.org/controller/proxies"
	"loopstrata.org/proxy/view"
)

// late holds back what the API server says, for as long as it's shut.
type late struct {
	next http.RoundTripper
	mu   sync.Mutex
	shut chan struct{} // nil if it's open
}

func (l *late) close() { l.mu.Lock(); defer l.mu.Unlock(); l.shut = make(chan struct{}) }

func (l *late) open() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.shut != nil {
		close(l.shut)
		l.shut = nil
	}
}

func (l *late) wait() {
	l.mu.Lock()
	shut := l.shut
	l.mu.Unlock()
	if shut != nil {
		<-shut
	}
}

func (l *late) RoundTrip(r *http.Request) (*http.Response, error) {
	a, err := l.next.RoundTrip(r)
	if err == nil {
		a.Body = lateBody{a.Body, l}
	}
	return a, err
}

type lateBody struct {
	io.ReadCloser
	late *late
}

func (b lateBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.late.wait()
	return n, err
}

// crowd is agents that take a moment for each message, and count it. One that's gone answers nothing, and cuts what it has.
type crowd struct {
	mu       sync.Mutex
	got      map[string]int // how often each message came
	at       map[string]int // how many came to each sandbox
	underWay map[string]int
	gone     map[string]chan struct{}
}

func (c *crowd) add(p *place, name string) {
	gone := make(chan struct{})
	c.mu.Lock()
	c.gone[name] = gone
	c.mu.Unlock()
	is := func() bool {
		select {
		case <-gone:
			return true
		default:
			return false
		}
	}
	p.set(name, func(b *box) {
		b.health = func(to net.Conn, _ *http.Request) {
			if is() {
				to.Close()
				return
			}
			io.WriteString(to, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}
		b.message = func(to net.Conn, _ *bufio.Reader, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			c.mu.Lock()
			if is() {
				c.mu.Unlock()
				return
			}
			c.got[string(body)]++
			c.at[name]++
			c.underWay[name]++
			c.mu.Unlock()
			select {
			case <-time.After(50 * time.Millisecond):
			case <-gone:
			}
			c.mu.Lock()
			c.underWay[name]--
			answers := !is()
			c.mu.Unlock()
			if answers {
				io.WriteString(to, okay)
			}
		}
	})
}

func (c *crowd) came(name string) int { c.mu.Lock(); defer c.mu.Unlock(); return c.at[name] }

// remove deletes a sandbox, as the controller does. With `busy`, it waits until a request is under way there.
func (c *crowd) remove(name string, busy bool) (is bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if busy && c.underWay[name] == 0 {
		return false
	}
	close(c.gone[name])
	return true
}

// Two replicas under load, and one sees the change late. The old sandboxes go when the controller would let them go, and no request fails.
func TestAReleaseUnderLoad(t *testing.T) {
	const longest = time.Second // for a request. The controller waits as long after the last replica has seen the change
	for name, x := range map[string]struct {
		template string
		now, old []string // the first is in the status after the change, and the second not
	}{
		"a new version":     {"v2", []string{"c", "d"}, []string{"a", "b"}},
		"fewer replicas":    {"v1", []string{"a"}, []string{"b"}},
		"the same template": {"v1", []string{"c", "d"}, []string{"a", "b"}},
	} {
		run := func(t *testing.T, early bool) {
			steady := fast
			steady.open, steady.health, steady.first, steady.rest = 5*time.Second, 5*time.Second, 5*time.Second, 5*time.Second
			p := newPlace(t, steady, "a", "b")
			agents := &crowd{got: map[string]int{}, at: map[string]int{}, underWay: map[string]int{}, gone: map[string]chan struct{}{}}
			for _, name := range []string{"a", "b", "c", "d"} {
				agents.add(p, name)
			}

			// The second replica has a view of its own.
			news := &late{}
			config := rest.CopyConfig(server)
			config.Wrap(func(next http.RoundTripper) http.RoundTripper { news.next = next; return news })
			own, err := view.New(config, controllers, slog.New(slog.DiscardHandler))
			p.must(err)
			second, err := New(p.router.settings, own, slog.New(slog.DiscardHandler))
			p.must(err)
			second.times = steady
			ctx, cancel := context.WithCancel(context.Background())
			var running sync.WaitGroup
			running.Go(func() { own.Run(ctx) })
			running.Go(func() { second.Run(ctx) })
			t.Cleanup(func() { cancel(); news.open(); running.Wait() })
			r := p.request()
			eventually(t, "the second replica knows the agent", func() (knows bool) {
				own.Look(func(n view.Now) error { knows = r.may(n) == nil && len(current(n, p.name, "helper")) == 2; return nil })
				return knows
			})

			replicas := []*Sandboxes{p.proxy, second}
			var sent, failed atomic.Int64
			var first atomic.Value
			var load sync.WaitGroup
			enough := make(chan struct{})
			stop := sync.OnceFunc(func() { close(enough); load.Wait() })
			defer stop()
			for i := range 20 {
				load.Go(func() {
					for {
						select {
						case <-enough:
							return
						default:
						}
						r := r
						r.Message = fmt.Appendf(nil, `{"message":%d}`, sent.Add(1))
						ctx, cancel := context.WithTimeout(context.Background(), longest)
						if _, err := replicas[i%2].Send(ctx, r); err != nil {
							failed.Add(1)
							first.CompareAndSwap(nil, fmt.Sprintf("replica %d: %v (%s)", i%2, err, err.(*Refused).Why))
						}
						cancel()
					}
				})
			}
			for _, name := range []string{"a", "b"} {
				eventually(t, "messages at "+name, func() bool { return agents.came(name) > 20 })
			}

			// asks is the controller's step 8, with its own reading of the answers.
			asks := func() bool {
				for _, b := range replicas {
					text, err := json.Marshal(b.State())
					p.must(err)
					var s proxies.State
					p.must(json.Unmarshal(text, &s))
					serves, known := s.Serves(p.uid)
					if !known || serves.Template != x.template || slices.ContainsFunc(x.old, serves.Sends) {
						return false
					}
				}
				return true
			}

			news.close()
			p.serves(x.template, 8080, x.now...)
			if early {
				for _, name := range x.old {
					eventually(t, "a request at "+name, func() bool { return agents.remove(name, true) })
				}
				eventually(t, "a request that fails", func() bool { return failed.Load() > 0 })
				return
			}
			before := map[string]int{}
			for _, name := range x.old {
				before[name] = agents.came(name)
			}
			for _, name := range x.old {
				eventually(t, "the late replica still sends to "+name, func() bool { return agents.came(name) > before[name]+40 })
			}
			if asks() {
				t.Error("the controller would delete the old sandboxes, and a replica still sends to them")
			}
			news.open()
			eventually(t, "both replicas have seen the change", asks)
			time.Sleep(longest)
			for _, name := range x.old {
				agents.remove(name, false)
			}
			before = map[string]int{}
			for _, name := range x.now {
				before[name] = agents.came(name)
			}
			for _, name := range x.now {
				eventually(t, "messages at "+name, func() bool { return agents.came(name) > before[name]+40 })
			}
			stop()

			if n := failed.Load(); n > 0 {
				t.Errorf("%d of %d requests failed. The first: %v", n, sent.Load(), first.Load())
			}
			agents.mu.Lock()
			defer agents.mu.Unlock()
			for i := range sent.Load() {
				if n := agents.got[fmt.Sprintf(`{"message":%d}`, i+1)]; n != 1 {
					t.Errorf("message %d arrived %d times", i+1, n)
				}
			}
		}
		t.Run(name, func(t *testing.T) { run(t, false) })
		// Without the wait, requests fail. So this test would see it.
		t.Run(name+", too early", func(t *testing.T) { run(t, true) })
	}
}
