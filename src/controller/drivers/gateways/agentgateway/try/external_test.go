package try

// The step external: one Model of Acme at a real model service outside the cluster, Anthropic's API, in the format anthropic-messages.
// run.sh runs it only when EXTERNAL_KEY_FILE names a file with a key. The key goes into a Secret, and is never printed.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/drivers"
)

const (
	externalAt    = "https://api.anthropic.com"
	externalModel = "claude-haiku-5-5"
)

// withExternal is step 1, with the Model m2 at Anthropic's API, granted to Acme's agent a only.
func withExternal(part, key string) drivers.Accepted {
	in := accepted(part, 1)
	cred := drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "anthropic",
		Annotations: map[string]string{drivers.HostsAnnotation: gwHost + ",api.anthropic.com"}},
		Data: map[string][]byte{"api-key": []byte(key)}})
	in.Models = append(in.Models, drivers.Model{Name: "m2", UID: "uid-of-m2", Upstream: externalModel, API: "anthropic-messages",
		Service: drivers.Service{Name: "anthropic", Driver: "anthropic", URL: externalAt, Auth: "api-key", Credential: cred, Version: "1"}})
	for i := range in.Orgs {
		if in.Orgs[i].Org.Name == "acme" {
			in.Orgs[i].Agents[0].Models = append(in.Orgs[i].Agents[0].Models, "m2")
		}
	}
	return in
}

var slow = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, Proxy: nil}}

// ask sends one request in Anthropic's format, for at most 16 tokens. It gives the status, and the model and type that came back.
func ask(copyIP, path, tok, model string, openai bool) (int, string) {
	body := map[string]any{"model": model, "max_tokens": 16, "messages": []any{map[string]any{"role": "user", "content": "Say OK."}}}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, "http://"+net.JoinHostPort(copyIP, "80")+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if !openai {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	r, err := slow.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer r.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	var a struct {
		Type   string `json:"type"`
		Object string `json:"object"`
		Model  string `json:"model"`
		Error  any    `json:"error"`
	}
	if json.Unmarshal(out, &a) != nil {
		return r.StatusCode, short(out)
	}
	if a.Error != nil {
		e, _ := json.Marshal(a.Error)
		return r.StatusCode, "error " + short(e)
	}
	return r.StatusCode, fmt.Sprintf("type=%s%s model=%s", a.Type, a.Object, a.Model)
}

// external: an agent calls one Model at Anthropic's real API. The key isn't in the configuration or its hash, and the other Org's agent
// can't use the Model.
//
// Rule: SECURITY.md#what-counts
func external(t *testing.T) {
	key := os.Getenv("EXTERNAL_KEY")
	if key == "" {
		t.Skip("no EXTERNAL_KEY")
	}
	r := start(t)
	want := map[string]drivers.Rendered{}
	for _, part := range []string{"models", "tools"} {
		x, err := r.d.Render(provider(), withExternal(part, key))
		if err != nil || len(x.Left) > 0 {
			t.Fatalf("Render %s: %v %+v", part, err, x.Left)
		}
		if strings.Contains(string(x.Config), key) {
			t.Fatal("the key is in the rendered configuration")
		}
		if strings.Contains(x.Hash, key) {
			t.Fatal("the key is in the hash")
		}
		if err := r.d.Deploy(r.ctx, provider(), x); err != nil {
			t.Fatalf("Deploy %s: %v", part, err)
		}
		want[part] = x
	}
	if _, ok := r.untilLive(want, 2*time.Minute); !ok {
		t.Fatal("Live never said all")
	}
	result(t, "A Model at "+externalAt+", format anthropic-messages, deployed", "Live said `all`. The key isn't in the configuration or the hash")

	acmeA := agentToken(t, "acme", "models", "agent-acme--a")
	type check struct {
		what string
		got  func(ip string) string
		want string // empty: only written down
	}
	checks := []check{
		{"Acme's agent a asks Anthropic, in its format, for another model", func(ip string) string {
			c, s := ask(ip, "/models/acme/m2/v1/messages", acmeA, "claude-opus-5-5", false)
			return fmt.Sprint(c, " ", s)
		}, "200 type=message model=" + externalModel},
		{"The same, in OpenAI's format", func(ip string) string {
			c, s := ask(ip, "/models/acme/m2/v1/chat/completions", acmeA, "claude-opus-5-5", true)
			return fmt.Sprint(c, " ", s)
		}, ""},
		{"Globex's agent a at Acme's route to Anthropic", func(ip string) string {
			c, _ := ask(ip, "/models/acme/m2/v1/messages", agentToken(t, "globex", "models", "agent-globex--a"), externalModel, false)
			return fmt.Sprint(c)
		}, "401"},
		{"Acme's agent b, granted nothing", func(ip string) string {
			c, _ := ask(ip, "/models/acme/m2/v1/messages", agentToken(t, "acme", "models", "agent-acme--b"), externalModel, false)
			return fmt.Sprint(c)
		}, "403"},
		{"No token", func(ip string) string {
			c, _ := ask(ip, "/models/acme/m2/v1/messages", "", externalModel, false)
			return fmt.Sprint(c)
		}, "401"},
	}
	ips := r.copies()
	for _, c := range checks {
		var got []string
		for _, name := range slices.Sorted(maps.Keys(ips)) {
			g := c.got(ips[name])
			if strings.Contains(g, key) {
				t.Fatal("an answer holds the key")
			}
			got = append(got, g)
			if c.want != "" && g != c.want {
				t.Errorf("%s, at %s: got %q, want %q", c.what, name, g, c.want)
			}
		}
		slices.Sort(got)
		result(t, c.what, strings.Join(slices.Compact(got), "; "))
	}
}
