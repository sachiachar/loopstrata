package main

import (
	"crypto/hpke"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

type broker struct {
	proofs       *verifier
	key          hpke.PrivateKey
	to           map[string]*url.URL // `model` and `mcp`: where each goes
	gatewayToken string
	replica      string
	open         atomic.Int64
}

func (b *broker) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /open", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]any{"replica": b.replica, "open": b.open.Load()})
	})
	// Who calls, as the broker sees it. The real one has nothing like it.
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		sandbox, err := b.proofs.sandbox(r, time.Now())
		if err != nil {
			b.refuse(w, sandbox, err)
			return
		}
		answer(w, 200, map[string]any{"sandbox": sandbox, "replica": b.replica})
	})
	for path, target := range b.to {
		mux.Handle("/"+path+"/", b.forward(path, target))
	}
	return mux
}

func (b *broker) forward(path string, target *url.URL) http.Handler {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns, transport.MaxIdleConnsPerHost = 0, 4096 // the default keeps 2, and would open a connection for nearly every call
	transport.ResponseHeaderTimeout = 0
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1, // pass on each piece of an answer at once
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Path = strings.TrimPrefix(p.In.URL.Path, "/"+path)
			p.Out.URL.RawPath = ""
			p.SetURL(target)
			// What proves the sandbox and the request is for the broker only.
			p.Out.Header.Del("Authorization")
			p.Out.Header.Del("Loopstrata-Request")
			if b.gatewayToken != "" {
				p.Out.Header.Set("Authorization", "Bearer "+b.gatewayToken)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil { // otherwise the sandbox went away
				log.Printf("/%s: no answer: %v", path, err)
			}
			answer(w, http.StatusBadGateway, map[string]any{"error": "NoAnswer"})
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sandbox, err := b.proofs.sandbox(r, time.Now())
		if err == nil {
			_, err = openID(b.key, r.Header.Get("Loopstrata-Request"), sandbox, time.Now())
		}
		if err != nil {
			b.refuse(w, sandbox, err)
			return
		}
		b.open.Add(1)
		defer b.open.Add(-1)
		w.Header().Set("X-Broker-Replica", b.replica)
		// Without this, Go's server closes the question once the answer begins, while the end of the question may still be read to forward it.
		// The forwarding fails then, and cuts off the answer. HTTP/2 doesn't have the problem, and says that it doesn't support this.
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			log.Printf("/%s: no full duplex: %v", path, err)
		}
		proxy.ServeHTTP(w, r)
	})
}

// refuse says why, and never shows a token or an id.
func (b *broker) refuse(w http.ResponseWriter, sandbox string, why error) {
	log.Printf("refused %q: %v", sandbox, why)
	answer(w, http.StatusUnauthorized, map[string]any{"error": why.Error(), "replica": b.replica})
}

func answer(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
