package try

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The stand-ins run in the cluster, from this test's own binary: tests/agentgateway/run.sh starts them. Each is a role.
//
//   - standin-issuer: an issuer of tokens for each Org, with a key each. It signs what the test asks: so the test can also forge.
//   - standin-model: a model service in the format openai-chat. It says which model was asked for, and whether the key came.
//     It can also stream, or take long.
//   - standin-api: an Org's API with an OpenAPI document (two_tools_test.go). It says what was called, and for which user and agent.
//   - standin-dial: tries which addresses its pod can connect to, and ends.
//   - standin-mcp: an Org's MCP server, with the tools get_order and refund. It says its name and its Org, and whether a token came.
//     The argument seconds says how long a call takes.
//   - standin-tls: a server whose certificate no authority signed (toolkeys_test.go).
//   - standin-hangs: a server that takes each request and never answers.
//
// None repeats a token or a key.

// Not a test: the scripts start it in a pod as one of the stand-ins, whose name is in AGENTGATEWAY_TRY.
func TestStandIn(t *testing.T) {
	var h http.Handler
	switch role {
	case "standin-issuer":
		h = issuer()
	case "standin-model":
		h = counted(model)
	case "standin-api":
		h = api()
	case "standin-dial":
		dial(t)
		return
	case "standin-tls":
		t.Fatal(badTLS())
	case "standin-mcp":
		h = http.HandlerFunc(mcpServer)
	case "standin-hangs":
		h = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	default:
		t.Skip("not a stand-in")
	}
	// Also HTTP/2 without TLS: agentgateway calls a backend in the version that its own client used.
	both := new(http.Protocols)
	both.SetHTTP1(true)
	both.SetUnencryptedHTTP2(true)
	t.Fatal((&http.Server{Addr: ":9000", Handler: h, Protocols: both}).ListenAndServe())
}

// jwks is a key set with one key.
func jwks(kid string, k *rsa.PublicKey) map[string]any {
	return map[string]any{"keys": []any{map[string]any{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
		"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}}}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// sign makes a token. With no key, it's `alg: none`.
func sign(kid string, k *rsa.PrivateKey, claims map[string]any) string {
	header := map[string]any{"typ": "JWT", "alg": "none"}
	if k != nil {
		header = map[string]any{"typ": "JWT", "alg": "RS256", "kid": kid}
	}
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	body := b64(h) + "." + b64(c)
	if k == nil {
		return body + "."
	}
	sum := sha256.Sum256([]byte(body))
	s, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return body + "." + b64(s)
}

// issuer serves /<org>/jwks, and signs at /<org>/sign the claims that it's given, with that Org's key. /<org>/new/<any> gives the same keys,
// and /<org>/late/<any> too, but only 3 s after it was first asked. agentgateway fetches the keys of each address, so a new one is as a new Org.
func issuer() http.Handler {
	keys := map[string]*rsa.PrivateKey{}
	for _, org := range append(slices.Clone(orgs), "initech") { // initech is for tool-keys only
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		keys[org] = k
	}
	var mu sync.Mutex
	asked := map[string]time.Time{}
	late := func(path string) bool {
		mu.Lock()
		defer mu.Unlock()
		if asked[path].IsZero() {
			asked[path] = time.Now()
		}
		return time.Since(asked[path]) < 3*time.Second
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		org, what, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		k := keys[org]
		switch {
		case k == nil:
			http.NotFound(w, r)
		case strings.HasPrefix(what, "late/") && late(r.URL.Path):
			w.WriteHeader(http.StatusServiceUnavailable)
		case (what == "jwks" || strings.HasPrefix(what, "new/") || strings.HasPrefix(what, "late/")) && r.Method == http.MethodGet:
			answer(w, jwks(org+"-1", &k.PublicKey))
		case what == "sign" && r.Method == http.MethodPost:
			var claims map[string]any
			if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&claims) != nil {
				http.Error(w, "claims", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, sign(org+"-1", k, claims))
		default:
			http.NotFound(w, r)
		}
	})
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// model answers a chat with the model that it was asked for, and whether the gateway sent the key.
func model(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Model    string `json:"model"`
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<26)).Decode(&in)
	if len(in.Messages) > 0 && takesLong(w, r, in.Messages[0].Content) {
		return
	}
	total := 2 // `tokens <n>` asks for an answer that says it used n tokens
	if len(in.Messages) > 0 {
		if n, ok := strings.CutPrefix(in.Messages[0].Content, "tokens "); ok {
			total, _ = strconv.Atoi(n)
		}
	}
	key := "none"
	if a := r.Header.Get("Authorization"); a != "" {
		key = "wrong"
		if a == "Bearer "+os.Getenv("MODEL_KEY") {
			key = "right"
		}
	}
	answer(w, map[string]any{"id": "x", "object": "chat.completion", "created": 1, "model": in.Model,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": "model=" + in.Model + " key=" + key + " path=" + r.URL.Path}}},
		"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": total - 1, "total_tokens": total}})
}

// takesLong does what a message asks for. `stream <n>` is an answer in n pieces, one a second. `wait <n>` says nothing for n seconds, and then answers
// as always. It says whether it answered.
func takesLong(w http.ResponseWriter, r *http.Request, message string) bool {
	how, n, _ := strings.Cut(message, " ")
	seconds, err := strconv.Atoi(n)
	if err != nil || seconds < 1 || seconds > 600 {
		return false
	}
	pause := func() bool {
		select {
		case <-r.Context().Done():
			return false
		case <-time.After(time.Second):
			return true
		}
	}
	switch how {
	case "wait":
		for range seconds {
			if !pause() {
				return true
			}
		}
	case "stream":
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range seconds {
			b, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": strconv.Itoa(i) + " "}}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
			w.(http.Flusher).Flush()
			if !pause() {
				return true
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		return true
	}
	return false
}

// serverName is the name of the pod, which is that of its Tool.
func serverName() string {
	n, _ := os.Hostname()
	return n
}

// mcpServer is an Org's MCP server, without sessions.
func mcpServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name            string `json:"name"`
			ProtocolVersion string `json:"protocolVersion"`
			Arguments       struct {
				Seconds int `json:"seconds"` // how long the call takes
			} `json:"arguments"`
		} `json:"params"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<26)).Decode(&in)
	if in.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result := map[string]any{}
	switch in.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": in.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "orders", "version": "1"}}
	case "tools/list":
		var tools []any
		for _, n := range []string{"get_order", "refund"} {
			tools = append(tools, map[string]any{"name": n, "description": n, "inputSchema": map[string]any{"type": "object"}})
		}
		result = map[string]any{"tools": tools}
	case "tools/call":
		time.Sleep(time.Duration(min(in.Params.Arguments.Seconds, 300)) * time.Second)
		token := "none"
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			token = "bearer"
		}
		result = map[string]any{"content": []any{map[string]any{"type": "text", "text": in.Params.Name + " ran at " + serverName() + " of " + os.Getenv("ORG") + ", token " + token}}}
	}
	answer(w, map[string]any{"jsonrpc": "2.0", "id": in.ID, "result": result})
}
