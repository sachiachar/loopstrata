// A test agent that keeps to docs/AGENT-GUIDE.md, and has no code of Loopstrata's. It does what a message tells it, and says what came of it.
// Never run it for real: whoever may ask it can make it call what its sandbox may reach, and read all that the sandbox holds.
//
// With the argument `lines` it's no agent, but a Service that says how long each connection to it stayed open.
//
// A message's text is a list in JSON, such as [{"do": "model", "model": "m1"}]. The reply's text is a list with a result for each.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const idHeader = "Loopstrata-Request"

// step is one thing to do. ID and Auth replace what the agent sends by itself; "-" leaves it out.
type step struct {
	Do, Model, Name, To, ID, Auth, For string
	Headers                            map[string]string // for `get`
}

// result has what came back. Said is an answer's text, and Error the agent's own.
type result struct {
	Do     string            `json:"do"`
	To     string            `json:"to,omitempty"`
	Status int               `json:"status,omitempty"`
	Said   string            `json:"said,omitempty"`
	Error  string            `json:"error,omitempty"`
	At     string            `json:"at,omitempty"`    // when the answer to a `get` came
	Holds  map[string]string `json:"holds,omitempty"` // what's in the sandbox, by its place
}

var (
	born   = rand.Text() // another one after each start
	client = &http.Client{Timeout: 40 * time.Second}
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "lines" {
		log.Fatal(http.ListenAndServe(":9000", lines()))
	}
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	http.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	http.HandleFunc("POST /message:send", send)
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message struct{ Parts []struct{ Text string } }
	}
	var steps []step
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil || len(in.Message.Parts) == 0 || json.Unmarshal([]byte(in.Message.Parts[0].Text), &steps) != nil {
		http.Error(w, `{"error": "NoSteps"}`, http.StatusBadRequest)
		return
	}
	var out []result
	for _, s := range steps {
		one := do(r, s)
		one.Do, one.To = s.Do, s.To
		out = append(out, one)
	}
	text, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"messageId": rand.Text(), "role": "ROLE_AGENT", "parts": []any{map[string]any{"text": string(text)}}}})
}

func do(r *http.Request, s step) result {
	switch s.Do {
	case "who": // which start of the agent this is, and its settings
		return result{Said: born + " " + os.Getenv("AGENT_SETTINGS")}
	case "model":
		return call(r, s, os.Getenv("MODEL_URL")+"/chat/completions", map[string]any{"model": s.Model, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}, nil)
	case "tool":
		return mcp(r, s, "tools/call", map[string]any{"name": s.Name, "arguments": map[string]any{"path": map[string]any{"id": "7"}}})
	case "tools":
		return mcp(r, s, "tools/list", map[string]any{})
	case "get": // another host
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		got := ask(ctx, http.MethodGet, s.To, nil, s.Headers)
		got.At = time.Now().UTC().Format(time.RFC3339)
		return got
	case "id": // for a test that gives it to another agent. A real agent never does this
		return result{Said: r.Header.Get(idHeader)}
	case "trace":
		return result{Said: r.Header.Get("Traceparent")}
	case "inside":
		return result{Holds: inside(r)}
	case "wait":
		d, _ := time.ParseDuration(s.For)
		time.Sleep(d)
	case "line":
		go line(s.To)
	case "poll":
		d, _ := time.ParseDuration(s.For)
		go poll(s.To, cmp.Or(d, 200*time.Millisecond))
	case "exit":
		os.Exit(1)
	default:
		return result{Error: "no such step"}
	}
	return result{}
}

// call is a call to the platform: with the request's id, and with the placeholder for the proof.
func call(r *http.Request, s step, address string, body any, more map[string]string) result {
	h := map[string]string{idHeader: cmp.Or(s.ID, r.Header.Get(idHeader)), "Authorization": cmp.Or(s.Auth, "Bearer none"), "Content-Type": "application/json"}
	for k, v := range more {
		h[k] = v
	}
	b, _ := json.Marshal(body)
	return ask(r.Context(), http.MethodPost, address, b, h)
}

func ask(ctx context.Context, method, address string, body []byte, headers map[string]string) result {
	q, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return result{Error: "a wrong address"}
	}
	for k, v := range headers {
		if v != "-" {
			q.Header.Set(k, v)
		}
	}
	a, err := client.Do(q)
	if err != nil {
		if u, ok := errors.AsType[*url.Error](err); ok {
			err = u.Err
		}
		return result{Error: err.Error()}
	}
	defer a.Body.Close()
	text, err := io.ReadAll(io.LimitReader(a.Body, 1<<16))
	if err != nil {
		return result{Status: a.StatusCode, Error: "the answer broke off"}
	}
	if strings.Contains(a.Header.Get("Content-Type"), "event-stream") { // the last event is the answer
		for l := range strings.SplitSeq(string(text), "\n") {
			if d, ok := strings.CutPrefix(l, "data:"); ok && strings.TrimSpace(d) != "" {
				text = []byte(strings.TrimSpace(d))
			}
		}
	}
	return result{Status: a.StatusCode, Said: string(text)}
}

// mcp opens a session with a client of 2025-06-18, and sends one request. The first refusal is the answer.
func mcp(r *http.Request, s step, method string, params any) result {
	at, h := os.Getenv("MCP_URL"), map[string]string{"Accept": "application/json, text/event-stream"}
	first := call(r, s, at, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "agent", "version": "1"}}}, h)
	if first.Status != http.StatusOK {
		return first
	}
	h["Mcp-Protocol-Version"] = "2025-06-18"
	call(r, s, at, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, h)
	return call(r, s, at, map[string]any{"jsonrpc": "2.0", "id": 2, "method": method, "params": params}, h)
}

// line keeps one connection open, and sends a byte every 200 ms. It goes on after the reply.
func line(to string) {
	in, out := io.Pipe()
	go func() {
		for {
			if _, err := out.Write([]byte(".")); err != nil {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	q, err := http.NewRequest(http.MethodPost, to, in)
	if err == nil {
		var a *http.Response
		if a, err = http.DefaultClient.Do(q); err == nil {
			a.Body.Close()
		}
	}
	in.CloseWithError(errors.New("the line ended"))
}

// poll makes a new connection each time. It looks the name up once only, so that the gateway decides, and not the lookup.
func poll(to string, every time.Duration) {
	u, err := url.Parse(to)
	if err != nil {
		return
	}
	found, err := net.LookupHost(u.Hostname())
	if err != nil {
		return
	}
	c := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(found[0], cmp.Or(u.Port(), "80")))
	}}}
	for ; ; time.Sleep(every) {
		if a, err := c.Get(to); err == nil {
			a.Body.Close()
		}
	}
}

// inside is all that the sandbox holds, and could be a secret: the variables, the headers of this request, and the files outside the system's own, but not this program.
func inside(r *http.Request) map[string]string {
	out := map[string]string{}
	for _, e := range os.Environ() {
		k, v, _ := strings.Cut(e, "=")
		out["variable "+k] = v
	}
	for k, v := range r.Header {
		out["header "+k] = strings.Join(v, ", ")
	}
	room, left := 2<<20, []string(nil)
	own, _ := os.Executable()
	_ = filepath.WalkDir("/", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.IsDir():
			if path == "/proc" || path == "/sys" || path == "/usr" || path == "/dev" {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || path == own {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if room -= len(b); room < 0 { // agent-proxy takes a reply of 4 MiB at most
			left = append(left, path)
			room += len(b)
			return nil
		}
		out["file "+path] = string(b)
		return nil
	})
	out["left out"] = strings.Join(left, " ")
	out["user"] = fmt.Sprint(syscall.Getuid())
	return out
}

// aLine is one open connection that sends bytes, or all the short ones of one name together.
type aLine struct {
	Count       int
	First, Last time.Time
	Ended       time.Time
}

// lines notes when the last byte of each open connection came, POST /open/<name>, and the last of the short ones, GET /poll/<name>. GET /lines has all, and GET /now the time.
func lines() http.Handler {
	var mu sync.Mutex
	all := map[string]*aLine{}
	note := func(name string, ended bool) {
		mu.Lock()
		defer mu.Unlock()
		l := all[name]
		if l == nil {
			l = &aLine{First: time.Now()}
			all[name] = l
		}
		if ended {
			l.Ended = time.Now()
			return
		}
		l.Count++
		l.Last = time.Now()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/now": // so that nobody has to compare two clocks
			fmt.Fprintf(w, "%.3f", float64(time.Now().UnixMilli())/1000)
		case r.URL.Path == "/lines":
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(w).Encode(all)
		case strings.HasPrefix(r.URL.Path, "/open/"):
			b := make([]byte, 64)
			for {
				n, err := r.Body.Read(b)
				if n > 0 {
					note(r.URL.Path, false)
				}
				if err != nil {
					note(r.URL.Path, true)
					return
				}
			}
		default:
			note(r.URL.Path, false)
			fmt.Fprintln(w, "ok")
		}
	})
}
