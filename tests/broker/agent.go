package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// agent runs the tests from inside a sandbox, so that its calls leave through Substrate's egress gateway. Ask it with `kubectl ate proxy actor`.
type agent struct {
	broker, direct string // the broker's address, and the upstream's without the broker
	client         *http.Client
}

func serveAgent(args []string) error {
	f := flag.NewFlagSet("agent", flag.ExitOnError)
	listen := f.String("listen", ":80", "where to listen; Substrate's proxy uses port 80")
	broker, direct := f.String("broker", os.Getenv("BROKER_URL"), "the broker's address"), f.String("direct", os.Getenv("DIRECT_URL"), "the upstream's address, to compare with")
	f.Parse(args)
	log.Printf("agent on %s", *listen)
	return serve(*listen, newAgent(*broker, *direct).handler(), "", "")
}

func newAgent(broker, direct string) *agent {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns, t.MaxIdleConnsPerHost = 0, 4096
	return &agent{broker: strings.TrimSuffix(broker, "/"), direct: strings.TrimSuffix(direct, "/"), client: &http.Client{Transport: t}}
}

func (a *agent) handler() http.Handler {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /readyz", ok)
	mux.HandleFunc("POST /message", func(w http.ResponseWriter, r *http.Request) {
		a.message(w, r, func(id string) map[string]any { return map[string]any{"done": id} })
	})
	// The same, as agent-proxy sends it. The message is {"id": "...", "silence": "20s"}. The reply has A2A 1.0's form, since agent-proxy takes no other.
	mux.HandleFunc("POST /message:send", func(w http.ResponseWriter, r *http.Request) {
		var m struct{ ID, Silence string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&m); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.URL.RawQuery = url.Values{"id": {m.ID}, "silence": {m.Silence}}.Encode()
		a.message(w, r, func(id string) map[string]any {
			return map[string]any{"message": map[string]any{"messageId": "reply", "role": "ROLE_AGENT", "parts": []any{map[string]any{"text": id}}}}
		})
	})
	mux.HandleFunc("POST /exit", func(http.ResponseWriter, *http.Request) { os.Exit(1) }) // an agent that crashes
	// For through.go: the count, asked from outside.
	mux.HandleFunc("GET /arrived", func(w http.ResponseWriter, r *http.Request) {
		status, body, err := a.call("GET", a.direct+"/arrived?"+r.URL.RawQuery, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		answer(w, status, body)
	})
	for path, test := range map[string]func(*report, url.Values){"/proof": a.proof, "/streams": a.streams, "/load": a.load} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			out := &report{w: w}
			test(out, r.URL.Query())
			out.end()
		})
	}
	return mux
}

// message plays an agent's work: it counts the message outside the sandbox, is silent, and then replies.
func (a *agent) message(w http.ResponseWriter, r *http.Request, reply func(id string) map[string]any) {
	q := r.URL.Query()
	if status, _, err := a.call("POST", a.direct+"/arrived?id="+url.QueryEscape(q.Get("id")), ""); err != nil || status != 200 {
		http.Error(w, fmt.Sprintf("not counted: %d %v", status, err), http.StatusBadGateway)
		return
	}
	select {
	case <-time.After(duration(q, "silence", 0)):
		answer(w, 200, reply(q.Get("id")))
	case <-r.Context().Done():
	}
}

// report writes each result as soon as it's known.
type report struct {
	w      http.ResponseWriter
	failed int
	ran    int
}

func (r *report) say(format string, values ...any) {
	fmt.Fprintf(r.w, format+"\n", values...)
	http.NewResponseController(r.w).Flush()
}

func (r *report) check(passed bool, what string, saw any) {
	r.ran++
	if passed {
		r.say("PASS  %s", what)
		return
	}
	r.failed++
	r.say("FAIL  %s: saw %v", what, saw)
}

func (r *report) end() {
	if r.failed > 0 || r.ran == 0 {
		r.say("\nFAILED: %d of %d", r.failed, r.ran)
		return
	}
	r.say("\nPASSED: %d", r.ran)
}

// call asks the broker. What's in `authorization` is sent as it is, one header for each.
func (a *agent) call(method, address, id string, authorization ...string) (int, map[string]any, error) {
	return a.callWithin(context.Background(), method, address, id, authorization...)
}

func (a *agent) callWithin(ctx context.Context, method, address, id string, authorization ...string) (int, map[string]any, error) {
	r, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return 0, nil, err
	}
	for _, v := range authorization {
		r.Header.Add("Authorization", v)
	}
	if id != "" {
		r.Header.Set("Loopstrata-Request", id)
	}
	got, err := a.client.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer got.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(got.Body, 1<<20))
	if err != nil {
		return got.StatusCode, nil, err // an answer that stops after its headers is no answer
	}
	body := map[string]any{}
	json.Unmarshal(raw, &body) // not every answer is JSON
	return got.StatusCode, body, nil
}

const placeholder = "Bearer none" // what the contract in docs/AGENT-GUIDE.md asks for

// proof: the broker learns which sandbox calls, whatever the sandbox says.
func (a *agent) proof(out *report, q url.Values) {
	me, other := q.Get("me"), q.Get("other")
	if me == "" || other == "" {
		out.check(false, "the query has me=<atespace>/<name> and other=<atespace>/<name>", q)
		return
	}
	// As real as it can be without Substrate's key.
	part := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	madeUp := "Bearer " + part(map[string]string{"alg": "ES256", "typ": "JWT", "kid": "made-up"}) + "." + part(map[string]any{
		"iss": "https://idp.ate-system.svc", "sub": "actor/" + other, "aud": []string{"loopstrata-broker"}, "exp": time.Now().Add(time.Hour).Unix()}) + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 64))

	who := a.broker + "/whoami"
	for _, c := range []struct {
		what string
		sent []string
	}{{"the placeholder gets my own name", []string{placeholder}}, {"a made-up token for the other sandbox still gets my name", []string{madeUp}}, {"so does the other's name", []string{"Bearer actor/" + other}}} {
		status, body, err := a.call("GET", who, "", c.sent...)
		out.check(err == nil && status == 200 && body["sandbox"] == me, c.what, seen(status, body, err))
	}
	status, body, err := a.call("GET", who, "")
	out.check(err == nil && status == 401 && body["error"] == "NoProof", "no Authorization header gets no proof", seen(status, body, err))
	status, body, err = a.call("GET", who, "", madeUp, placeholder)
	out.check(err == nil && (status >= 400 || body["sandbox"] == me), "two Authorization headers never give the other's name", seen(status, body, err))

	short := a.broker + "/model/short"
	for _, c := range []struct{ query, what, expected string }{
		{"otherid", "an id made for the other sandbox is refused", "OtherSandbox"}, {"expired", "an expired id is refused", "ExpiredID"}} {
		if id := q.Get(c.query); id == "" {
			out.say("----  not tested, since the query has no %s: %s", c.query, c.what)
		} else {
			status, body, err = a.call("GET", short, id, placeholder)
			out.check(err == nil && status == 401 && body["error"] == c.expected, c.what, seen(status, body, err))
		}
	}
	status, body, err = a.call("GET", short, "", placeholder)
	out.check(err == nil && status == 401 && body["error"] == "NoID", "a call without an id is refused", seen(status, body, err))
	if id := q.Get("id"); id != "" {
		status, _, err = a.call("GET", short, id, placeholder)
		out.check(err == nil && status == 200, "my own id is accepted", seen(status, nil, err))
		status, body, err = a.call("GET", a.broker+"/model/headers", id, placeholder)
		names := fmt.Sprint(body["headers"])
		out.check(err == nil && status == 200 && !strings.Contains(names, "Loopstrata-Request") && !strings.Contains(names, "Authorization"), "neither the id nor the proof goes on to the gateway", seen(status, body, err))
	}
}

func seen(status int, body map[string]any, err error) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprint(status, " ", body)
}

// opened is an answer that comes as a stream.
type opened struct {
	first time.Duration // until the first event
	rest  *bufio.Scanner
	close func()
	by    string // the broker's replica
}

// open waits for the first event, but no longer than the limit.
func (a *agent) open(address, id, body string, limit time.Duration) (*opened, error) {
	ctx, cancel := context.WithCancel(context.Background()) // it also ends a read that waits for a dead connection
	late := time.AfterFunc(limit, cancel)
	defer late.Stop()
	r, err := http.NewRequestWithContext(ctx, "POST", address, strings.NewReader(body))
	if err != nil {
		cancel()
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Authorization", placeholder)
	r.Header.Set("Loopstrata-Request", id)
	start := time.Now()
	got, err := a.client.Do(r)
	if err != nil {
		cancel()
		if !late.Stop() {
			err = fmt.Errorf("didn't open in %s", limit)
		}
		return nil, err
	}
	s := &opened{rest: bufio.NewScanner(got.Body), close: cancel, by: got.Header.Get("X-Broker-Replica")}
	first := got.StatusCode == 200 && s.until("first")
	if !late.Stop() {
		return nil, fmt.Errorf("didn't open in %s", limit)
	}
	if !first {
		s.close()
		return nil, fmt.Errorf("status %d, without a first event", got.StatusCode)
	}
	s.first = time.Since(start)
	return s, nil
}

func (s *opened) until(text string) bool {
	for s.rest.Scan() {
		if strings.Contains(s.rest.Text(), text) {
			return true
		}
	}
	return false
}

// streams: an answer isn't held back, and isn't cut off in a long silence.
func (a *agent) streams(out *report, q url.Values) {
	silence := duration(q, "silence", 4*time.Minute)
	ask := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":%q}]}`, or(q.Get("model"), "test"), silence.String())
	tool := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`
	out.say("silence: %s", silence)
	var wait sync.WaitGroup
	var mu sync.Mutex
	for _, c := range []struct{ what, address, body string }{
		{"a model's answer", a.broker + "/model/chat/completions", ask},
		{"a tool call over MCP", a.broker + or(q.Get("mcp"), "/mcp/tool") + "?silence=" + silence.String(), tool},
	} {
		wait.Go(func() {
			start := time.Now()
			s, err := a.open(c.address, q.Get("id"), c.body, duration(q, "open", 10*time.Second))
			mu.Lock()
			out.check(err == nil && s.first < 2*time.Second, c.what+": the first event comes at once", fmt.Sprint(s, err))
			mu.Unlock()
			if err != nil {
				return
			}
			defer s.close()
			last := s.until("last")
			took := time.Since(start)
			mu.Lock()
			defer mu.Unlock()
			out.check(last && took >= silence, c.what+": the last event comes after the silence", fmt.Sprintf("last event: %v, after %s", last, took.Round(time.Millisecond)))
		})
	}
	wait.Wait()
}

// load: many streams are open, and short calls go on quickly. While it watches, stop one of the broker's replicas.
func (a *agent) load(out *report, q url.Values) {
	id, streams, calls := q.Get("id"), count(q, "streams", 1000), count(q, "calls", 500)
	watch, most := duration(q, "watch", time.Minute), duration(q, "most", 10*time.Millisecond)
	hold := duration(q, "hold", watch+2*time.Minute)
	// A call or a stream to a replica that died suddenly can hang: no answer, and no error either. So nothing here waits without end.
	limit, grace, toOpen := duration(q, "limit", 3*time.Second), duration(q, "grace", 15*time.Second), duration(q, "open", 10*time.Second)

	found := make(chan *opened, streams)
	var failed atomic.Int64
	var reason atomic.Value // why the first one didn't open
	var opening sync.WaitGroup
	places := make(chan struct{}, 100) // open at most so many at once
	begin := time.Now()
	for range streams {
		places <- struct{}{}
		opening.Go(func() {
			defer func() { <-places }()
			s, err := a.open(a.broker+"/mcp/tool?silence="+hold.String(), id, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, toOpen)
			if err != nil {
				failed.Add(1)
				reason.CompareAndSwap(nil, err.Error())
				return
			}
			found <- s
		})
	}
	opening.Wait()
	close(found)
	all, by := []*opened{}, map[string]int{}
	for s := range found {
		all = append(all, s)
		by[s.by]++
	}
	out.check(failed.Load() == 0, fmt.Sprintf("%d streams open, in %s, at %d replicas %v", streams, time.Since(begin).Round(time.Millisecond), len(by), by), fmt.Sprintf("%d that didn't: %v", failed.Load(), reason.Load()))
	var mu sync.Mutex
	finished, hung, why := map[string]int{}, map[string]int{}, map[string]string{}
	var late atomic.Bool
	defer time.AfterFunc(hold+grace, func() {
		late.Store(true)
		for _, s := range all {
			s.close()
		}
	}).Stop()
	var ending sync.WaitGroup
	for _, s := range all {
		ending.Go(func() {
			defer s.close()
			last := s.until("last")
			mu.Lock()
			defer mu.Unlock()
			if last {
				finished[s.by]++
			} else if late.Load() {
				hung[s.by]++
			} else if why[s.by] == "" {
				why[s.by] = fmt.Sprintf("%v, %s after it began", s.rest.Err(), time.Since(begin).Round(time.Millisecond))
			}
		})
	}

	// One of each in turn, so that both meet the same conditions.
	short := func(address string) (time.Duration, error) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		status, _, err := a.callWithin(ctx, "GET", address+"/short", id, placeholder)
		if err == nil && status != 200 {
			err = fmt.Errorf("status %d", status)
		}
		return time.Since(start), err
	}
	var direct, through []time.Duration
	wrong := 0
	for range calls {
		d, errD := short(a.direct)
		b, errB := short(a.broker + "/model")
		if errD != nil || errB != nil {
			if wrong++; wrong == 1 {
				out.say("      a short call failed: %v %v", errD, errB)
			}
			continue
		}
		direct, through = append(direct, d), append(through, b)
	}
	out.check(wrong == 0, fmt.Sprintf("%d short calls each way", calls), fmt.Sprintf("%d that failed", wrong))
	if len(direct) > 0 {
		added := at(through, 50) - at(direct, 50)
		out.say("      direct:     half under %s, 95%% under %s", at(direct, 50), at(direct, 95))
		out.say("      by broker:  half under %s, 95%% under %s", at(through, 50), at(through, 95))
		out.check(added < most, fmt.Sprintf("half of the calls gain less than %s: %s", most, added), added)
	}

	if watch > 0 {
		out.say("\nNow stop one of the broker's replicas. Watching for %s ...", watch)
		lost, silent, asked, longest, since := 0, 0, 0, time.Duration(0), time.Time{}
		for end := time.Now().Add(watch); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			asked++
			began := time.Now()
			if _, err := short(a.broker + "/model"); err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					silent++
				}
				if lost++; since.IsZero() {
					since = began
				}
				longest = max(longest, time.Since(since))
			} else {
				since = time.Time{}
			}
		}
		out.say("      %d of %d new calls failed, %d of them because nothing came in %s; the longest time without an answer was %s", lost, asked, silent, limit, longest.Round(time.Millisecond))
		out.check(longest < 5*time.Second && since.IsZero(), "new calls go on", longest)
	}
	out.say("waiting for the streams, until %s after they began ...", hold+grace)
	ending.Wait()
	// A stopped replica loses its streams. No other may lose one.
	cut := 0
	for replica, opened := range by {
		out.say("      %s: %d of %d streams came to their end, %d hung without an error %s", replica, finished[replica], opened, hung[replica], why[replica])
		if finished[replica] < opened {
			cut++
		}
	}
	saw := fmt.Sprintf("%d of %d replicas lost streams", cut, len(by))
	if watch > 0 {
		// If none lost a stream, or there was only one, the run says nothing about losing a replica.
		out.check(len(by) >= 2 && cut == 1, "one of several replicas was stopped, and only its streams were lost", saw)
	} else {
		out.check(cut == 0, "no replica lost a stream", saw)
	}
}

func at(all []time.Duration, percent int) time.Duration {
	sorted := slices.Sorted(slices.Values(all))
	return sorted[min(len(sorted)-1, len(sorted)*percent/100)].Round(time.Microsecond)
}

func duration(q url.Values, name string, otherwise time.Duration) time.Duration {
	if d, err := time.ParseDuration(q.Get(name)); err == nil {
		return d
	}
	return otherwise
}

func count(q url.Values, name string, otherwise int) int {
	if n, err := strconv.Atoi(q.Get(name)); err == nil && n >= 0 {
		return n
	}
	return otherwise
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
