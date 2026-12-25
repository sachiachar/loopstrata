package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"sync"
	"time"
)

// serveUpstream plays a model and an MCP server whose answers can be slow. It stands behind the broker, or behind the real gateways.
func serveUpstream(args []string) error {
	f := flag.NewFlagSet("upstream", flag.ExitOnError)
	listen := f.String("listen", ":8080", "where to listen")
	f.Parse(args)
	log.Printf("upstream on %s", *listen)
	return serve(*listen, upstream(), "", "")
}

func upstream() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	// A model's answer in OpenAI's format, as a stream. The silence is from the query, or from the prompt, since a gateway drops a query it doesn't know.
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var asked struct {
			Messages []struct{ Content string }
		}
		json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&asked)
		silence := silenceOf(r)
		if n := len(asked.Messages); silence == 0 && n > 0 {
			silence, _ = time.ParseDuration(asked.Messages[n-1].Content)
		}
		piece := func(text, finish string) string {
			return fmt.Sprintf(`{"id":"test","object":"chat.completion.chunk","created":0,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":%s}]}`, text, finish)
		}
		stream(w, r, silence, piece("first", "null"), piece("last", `"stop"`), "[DONE]")
	})
	// A tool call over MCP (streamable HTTP): a notice at once, and the result after the silence.
	mux.HandleFunc("POST /tool", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		stream(w, r, silenceOf(r),
			`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"first"}}`,
			`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"last"}]}}`)
	})
	// A short call, to measure with.
	mux.HandleFunc("GET /short", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	// The names of the headers that arrived, and never their values.
	mux.HandleFunc("GET /headers", func(w http.ResponseWriter, r *http.Request) {
		names := []string{}
		for n := range r.Header {
			names = append(names, n)
		}
		sort.Strings(names)
		answer(w, 200, map[string]any{"headers": names})
	})
	// How often a message arrived at an agent. The count is here, since the sandbox that got it can die.
	var mu sync.Mutex
	arrived := map[string]int{}
	mux.HandleFunc("/arrived", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		id := r.URL.Query().Get("id")
		if r.Method == http.MethodPost {
			arrived[id]++
		}
		answer(w, 200, map[string]any{"arrived": arrived[id]})
	})
	return mux
}

func silenceOf(r *http.Request) time.Duration {
	d, _ := time.ParseDuration(r.URL.Query().Get("silence"))
	return d
}

// stream sends the first event at once, the others after the silence.
func stream(w http.ResponseWriter, r *http.Request, silence time.Duration, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	for i, e := range events {
		if i == 1 {
			select {
			case <-time.After(min(silence, time.Hour)):
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprintf(w, "data: %s\n\n", e)
		http.NewResponseController(w).Flush()
	}
}
