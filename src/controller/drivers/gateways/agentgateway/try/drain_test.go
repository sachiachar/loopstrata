package try

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// These steps are for scale.sh. It runs the Gateway with the settings of the skill driver-agentgateway, and stops or adds copies. The step
// says when: a line that begins with NOW.

const longest = 300 // seconds: the longest request

// long is a call that takes long. done says why it isn't whole, or nothing.
type long struct {
	kind    string
	seconds int
	began   time.Time
	ended   time.Time
	why     string
}

// http1 makes a connection for each call. http2 has all of its calls on one.
func http1() *http.Client { return &http.Client{Transport: &http.Transport{}} }
func http2() *http.Client {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return &http.Client{Transport: &http.Transport{Protocols: p}}
}

// stream asks for an answer of some seconds, a piece a second, and reads it to its end.
func (l *long) stream(ctx context.Context, c *http.Client, host, tok string, open func()) {
	l.model(ctx, c, host, tok, "stream", open, func(body io.Reader) string {
		pieces, done := 0, false
		for s := bufio.NewScanner(body); s.Scan(); {
			switch d, ok := strings.CutPrefix(s.Text(), "data:"); {
			case ok && strings.TrimSpace(d) == "[DONE]":
				done = true
			case ok:
				pieces++
			}
		}
		if !done || pieces < l.seconds {
			return fmt.Sprintf("cut after %d of %d pieces", pieces, l.seconds)
		}
		return ""
	})
}

// silent asks for an answer that has no byte for some seconds.
func (l *long) silent(ctx context.Context, c *http.Client, host, tok string) {
	l.model(ctx, c, host, tok, "wait", func() {}, func(body io.Reader) string {
		if b, err := io.ReadAll(body); err != nil || !bytes.Contains(b, []byte("made-up-model-1")) {
			return fmt.Sprintf("no whole answer: %v", err)
		}
		return ""
	})
}

func (l *long) model(ctx context.Context, c *http.Client, host, tok, how string, open func(), read func(io.Reader) string) {
	l.began = time.Now()
	defer func() { l.ended = time.Now() }()
	b, _ := json.Marshal(map[string]any{"model": "m", "stream": how == "stream",
		"messages": []any{map[string]any{"role": "user", "content": how + " " + strconv.Itoa(l.seconds)}}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+net.JoinHostPort(host, "80")+"/models/acme/m1/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	a, err := c.Do(req)
	if err != nil {
		l.why = err.Error()
		open()
		return
	}
	defer a.Body.Close()
	open()
	if a.StatusCode != http.StatusOK {
		l.why = fmt.Sprint("status ", a.StatusCode)
		return
	}
	l.why = read(a.Body)
}

// tool is a call of a Tool that takes some seconds.
func (l *long) tool(host, tok string) {
	l.began = time.Now()
	h := map[string]string{"Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-06-18", drivers.ToolCallHeader: "true"}
	c := &http.Client{Timeout: 6 * time.Minute, Transport: &http.Transport{DisableKeepAlives: true}}
	code, b := callWith(c, host, "/tools/acme", tok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "orders_refund", "arguments": map[string]any{"seconds": l.seconds}}}, h)
	l.ended = time.Now()
	if code != http.StatusOK || !bytes.Contains(b, []byte("refund ran at orders")) {
		l.why = fmt.Sprint(code, " ", short(b))
	}
}

// steady sends short calls to the Service all the time, over new connections and over one that stays open. It counts those that fail.
type steady struct {
	mu     sync.Mutex
	calls  int
	failed []string
	stop   chan struct{}
	all    sync.WaitGroup
}

func short20(tok string, since func() string) *steady {
	s := &steady{stop: make(chan struct{})}
	open := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}
	h2 := http2()
	h2.Timeout = 10 * time.Second
	for name, c := range map[string]*http.Client{"a new connection": plain, "an open connection": open, "HTTP/2": h2} {
		for range 2 {
			s.all.Go(func() {
				for tick := time.NewTicker(100 * time.Millisecond); ; {
					select {
					case <-s.stop:
						return
					case <-tick.C:
					}
					at := since()
					code, b := callWith(c, gwHost, "/models/acme/m1/v1/chat/completions", tok,
						map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}, nil)
					s.mu.Lock()
					s.calls++
					if code != http.StatusOK {
						s.failed = append(s.failed, fmt.Sprintf("%s, over %s: %d %s", at, name, code, short(b)))
					}
					s.mu.Unlock()
				}
			})
		}
	}
	return s
}

func (s *steady) end(t *testing.T, what string) {
	close(s.stop)
	s.all.Wait()
	for _, f := range s.failed[:min(len(s.failed), 10)] {
		t.Log("failed: " + f)
	}
	result(t, what, fmt.Sprintf("%d of %d failed", len(s.failed), s.calls))
}

// gone waits until a copy is told to stop, and then until it's gone.
func (r *run) gone(name string, stopped func(time.Time)) (time.Time, error) {
	told := false
	for {
		pods := &corev1.PodList{} // the controller may list pods here, and not get one
		err := r.kube.List(r.ctx, pods, client.InNamespace(gatewayNS), client.MatchingLabels{"gateway.networking.k8s.io/gateway-name": "gateway"})
		if err != nil && r.ctx.Err() != nil {
			return time.Time{}, err
		}
		if err == nil {
			i := slices.IndexFunc(pods.Items, func(p corev1.Pod) bool { return p.Name == name })
			if i < 0 {
				return time.Now(), nil
			}
			if !told && pods.Items[i].DeletionTimestamp != nil {
				told = true
				stopped(time.Now())
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// drain: a copy is told to stop while it has long calls. scale.sh runs it with agentgateway's own settings first, and then with the skill's.
// The step gives what happened, and doesn't fail for a call that's cut.
func drain(t *testing.T) {
	r := start(t)
	want := r.deploy(1)
	if _, ok := r.untilLive(want, 2*time.Minute); !ok {
		t.Fatal("Live never said all")
	}
	mt, tt := agentToken(t, "acme", "models", "agent-acme--a"), agentToken(t, "acme", "tools", "agent-acme--a", "support")
	ips := r.copies()
	var victim string
	for n := range ips {
		if victim == "" || n < victim {
			victim = n
		}
	}
	ip := ips[victim]

	var calls []*long
	var all, open sync.WaitGroup
	add := func(n int, kind string, seconds int, f func(*long)) {
		for range n {
			l := &long{kind: kind, seconds: seconds}
			calls = append(calls, l)
			all.Go(func() { f(l) })
		}
	}
	one := http2()
	opened := func() func() { open.Add(1); return sync.OnceFunc(open.Done) }
	add(20, "A stream of 4 minutes, HTTP/1.1", 240, func(l *long) { l.stream(r.ctx, http1(), ip, mt, opened()) })
	add(20, "A stream of 4 minutes, HTTP/2, all on one connection", 240, func(l *long) { l.stream(r.ctx, one, ip, mt, opened()) })
	add(5, "An answer that has no byte for 4 minutes 50", longest-10, func(l *long) { l.silent(r.ctx, http1(), ip, mt) })
	add(5, "A tool call of 4 minutes 50", longest-10, func(l *long) { l.tool(ip, tt) })
	ready := time.AfterFunc(30*time.Second, func() { panic("the streams didn't all begin within 30 s") })
	open.Wait()
	ready.Stop()
	time.Sleep(3 * time.Second) // so that the others are at the backend too

	var at atomic.Pointer[time.Time]
	since := func() string {
		if s := at.Load(); s != nil {
			return fmt.Sprintf("%.1f s after the signal", time.Since(*s).Seconds())
		}
		return "before the signal"
	}
	background := short20(mt, since)

	// How long Live doesn't say `all`, though nothing changed.
	watch, unwatch := context.WithCancel(r.ctx)
	var notAll []time.Time
	var problem string
	all2 := make(chan struct{})
	go func() {
		defer close(all2)
		for watch.Err() == nil {
			now := time.Now()
			if has, copies := r.live(want); has != "all" {
				notAll = append(notAll, now)
				for _, c := range copies {
					if c.Problem != "" {
						problem = c.Problem
					}
				}
			}
			time.Sleep(time.Second)
		}
	}()

	fmt.Println("NOW stop " + victim)
	told := make(chan time.Time, 1)
	left := make(chan time.Time, 1)
	go func() {
		end, _ := r.gone(victim, func(when time.Time) { at.Store(&when); told <- when })
		left <- end
	}()
	stopped := <-told
	time.Sleep(10 * time.Second)
	add(5, "A stream of 5 minutes that begins 10 s after the signal", longest, func(l *long) { l.stream(r.ctx, http1(), ip, mt, func() {}) })
	all.Wait()
	end := <-left
	time.Sleep(3 * time.Second)
	unwatch()
	<-all2

	kinds := []string{}
	for _, l := range calls {
		if !slices.Contains(kinds, l.kind) {
			kinds = append(kinds, l.kind)
		}
	}
	for _, k := range kinds {
		n, cut := 0, 0
		var why string
		for _, l := range calls {
			if l.kind == k {
				if n++; l.why != "" {
					cut++
					why = fmt.Sprintf(". The first ended %.0f s after the signal: %s", l.ended.Sub(stopped).Seconds(), l.why)
				}
			}
		}
		result(t, k, fmt.Sprintf("%d of %d were cut%s", cut, n, why))
	}
	background.end(t, "Short calls to the Service, all this time")
	result(t, "The copy was gone after", fmt.Sprintf("%.0f s", end.Sub(stopped).Seconds()))
	if len(notAll) == 0 {
		result(t, "Live, all this time", "`all`")
	} else {
		result(t, "Live didn't say `all`", fmt.Sprintf("%d times, from %.0f to %.0f s after the signal: %s", len(notAll),
			notAll[0].Sub(stopped).Seconds(), notAll[len(notAll)-1].Sub(stopped).Seconds(), problem))
	}
}

// scale: enough streams for a third copy, and then few. The copies come and go by the autoscaler, and no stream may be cut.
func scale(t *testing.T) {
	r := start(t)
	if _, ok := r.untilLive(r.deploy(1), 2*time.Minute); !ok {
		t.Fatal("Live never said all")
	}
	mt := agentToken(t, "acme", "models", "agent-acme--a")
	began := time.Now()
	since := func() string { return fmt.Sprintf("after %.0f s", time.Since(began).Seconds()) }
	background := short20(mt, since)
	var mu sync.Mutex
	streams, cut := 0, 0
	var all sync.WaitGroup
	lanes := func(n, seconds int, until func() bool) { // n streams at a time
		for i := range n {
			all.Go(func() {
				time.Sleep(time.Duration(i) * 20 * time.Millisecond)
				for !until() {
					l := &long{seconds: seconds}
					at := since()
					l.stream(r.ctx, http1(), gwHost, mt, func() {})
					mu.Lock()
					streams++
					if l.why != "" {
						cut++
						t.Logf("cut: a stream that began %s: %s", at, l.why)
					}
					mu.Unlock()
				}
			})
		}
	}
	most, ready := 0, 0
	count := func() (int, int) {
		pods := &corev1.PodList{}
		if err := r.kube.List(r.ctx, pods, client.InNamespace(gatewayNS), client.MatchingLabels{"gateway.networking.k8s.io/gateway-name": "gateway"}); err != nil {
			return 0, 0
		}
		stay := 0
		for _, p := range pods.Items {
			if p.DeletionTimestamp == nil && slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
				return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
			}) {
				stay++
			}
		}
		return stay, len(pods.Items)
	}
	var quiet, over atomic.Bool
	lanes(270, 30, quiet.Load)
	lanes(30, 120, over.Load)
	last, down := 0, time.Time{}
	for time.Since(began) < 20*time.Minute {
		stay, have := count()
		if stay != last {
			t.Logf("%s: %d copies take calls, and %d are there", since(), stay, have)
			last = stay
		}
		most = max(most, stay)
		if most >= 3 && ready == 0 {
			ready = int(time.Since(began).Seconds())
			result(t, "300 streams at a time: a third copy was ready", since())
		}
		if ready > 0 && time.Since(began) > time.Duration(ready+60)*time.Second {
			quiet.Store(true)
		}
		if quiet.Load() && stay == 2 {
			if down.IsZero() {
				down = time.Now()
				result(t, "30 streams at a time: two copies again", since())
			}
			if have == 2 { // the last one has gone
				break
			}
		}
		time.Sleep(time.Second)
	}
	quiet.Store(true)
	over.Store(true)
	all.Wait()
	result(t, "The most copies at once", fmt.Sprint(most))
	result(t, "Streams that were cut", fmt.Sprintf("%d of %d", cut, streams))
	background.end(t, "Short calls to the Service, all this time")
	if most < 3 || down.IsZero() {
		t.Error("the number of copies didn't go up and down again")
	}
}

// sizes: how large a prompt and a tool call may be. It only writes down the answers, and no answer makes it fail.
func sizes(t *testing.T) {
	r := start(t)
	if _, ok := r.untilLive(r.deploy(1), 2*time.Minute); !ok {
		t.Fatal("Live never said all")
	}
	mt, tt := agentToken(t, "acme", "models", "agent-acme--a"), agentToken(t, "acme", "tools", "agent-acme--a", "support")
	var ip string
	for _, at := range r.copies() {
		ip = at
	}
	for _, mib := range []int{1, 3, 20, 31, 33} {
		prompt := strings.Repeat("word ", mib<<20/5)
		body := map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": prompt}}}
		c := &http.Client{Timeout: time.Minute, Transport: &http.Transport{DisableKeepAlives: true}}
		code, b := callWith(c, ip, "/models/acme/m1/v1/chat/completions", mt, body, nil)
		result(t, fmt.Sprintf("A prompt of %d MiB", mib), fmt.Sprint(code, " ", short(b)))
	}
	for _, mib := range []int{1, 3} {
		c := &http.Client{Timeout: time.Minute, Transport: &http.Transport{DisableKeepAlives: true}}
		code, b := callWith(c, ip, "/tools/acme", tt, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]any{"name": "orders_refund", "arguments": map[string]any{"text": strings.Repeat("word ", mib<<20/5)}}},
			map[string]string{"Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-06-18", drivers.ToolCallHeader: "true"})
		result(t, fmt.Sprintf("A tool call of %d MiB", mib), fmt.Sprint(code, " ", short(b)))
	}
}

// memory: more and more streams at one copy. scale.sh reads the copy's memory at each line NOW. It only measures, and no number makes it
// fail.
func memory(t *testing.T) {
	r := start(t)
	if _, ok := r.untilLive(r.deploy(1), 2*time.Minute); !ok {
		t.Fatal("Live never said all")
	}
	mt := agentToken(t, "acme", "models", "agent-acme--a")
	var name, ip string
	for n, at := range r.copies() {
		name, ip = n, at
	}
	hold := func(what string) {
		fmt.Printf("NOW read %s %s\n", name, what)
		time.Sleep(35 * time.Second)
	}
	hold("idle")
	ctx, stop := context.WithCancel(r.ctx)
	var all, open sync.WaitGroup
	have := 0
	for _, n := range []int{250, 500, 1000, 2000} {
		for ; have < n; have++ {
			open.Add(1)
			all.Go(func() { (&long{seconds: 600}).stream(ctx, http1(), ip, mt, sync.OnceFunc(open.Done)) })
		}
		open.Wait()
		hold(fmt.Sprintf("%d-streams", n))
	}
	stop()
	all.Wait()
	hold("streams-ended")
}
