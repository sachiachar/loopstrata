package agentgateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"loopstrata.org/controller/drivers"
)

var smallOnes = smallSettings{namespace: "loopstrata-gateways-openapi", image: "cr.agentgateway.dev/agentgateway@sha256:" + strings.Repeat("0", 64),
	gatewayNamespace: "loopstrata-gateways", gateway: "gateway", controllerNamespace: "loopstrata-system"}

const ordersDocument = `{"components":{"parameters":{"Limit":{"in":"query","name":"limit","schema":{"type":"integer"}}}},
"info":{"title":"Orders","version":"1"},"openapi":"3.0.3","paths":{
"/orders/{id}":{"parameters":[{"in":"path","name":"id","required":true,"schema":{"type":"string"}}],
 "get":{"operationId":"get_order","parameters":[{"$ref":"#/components/parameters/Limit"},{"in":"header","name":"X-Trace","schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}},
 "delete":{"operationId":"delete_order","responses":{"200":{"description":"ok"}}}},
"/orders/{id}/refund":{"parameters":[{"in":"path","name":"id","required":true,"schema":{"type":"string"}}],
 "post":{"operationId":"refund","requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"amount":{"type":"integer"}}}}}},"responses":{"200":{"description":"ok"}}}},
"/admin":{"get":{"operationId":"admin","responses":{"200":{"description":"ok"}}}}},
"servers":[{"url":"http://orders.acme.svc:9000/v1"}]}`

// ordersTool has two of the document's four operations.
func ordersTool(document string) drivers.Tool {
	sum := sha256.Sum256([]byte(document))
	return drivers.Tool{Name: "orders", UID: "tool-uid", Backend: "openapi", URL: "http://orders.acme.svc:9000/openapi.json", ActsAs: "user",
		Operations: map[string]string{"get_order": "get_order", "issue_refund": "refund"},
		API: &drivers.API{Hash: hex.EncodeToString(sum[:]), Server: "http://orders.acme.svc:9000/v1", Calls: map[string]drivers.Call{
			"get_order": {Method: "GET", Path: "/orders/{id}"}, "refund": {Method: "POST", Path: "/orders/{id}/refund"},
			"admin": {Method: "GET", Path: "/admin"}}}}
}

func smallOf(t *testing.T, tool drivers.Tool, document string) small {
	t.Helper()
	s, err := smallGateway(smallOnes, "gateway", drivers.Org{Name: "acme", UID: "uid-of-acme"}, tool, []byte(document))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func files(t *testing.T, s small) map[string]string {
	t.Helper()
	for _, o := range s.objects {
		if o["kind"] == "ConfigMap" {
			out := map[string]string{}
			for k, v := range o["data"].(map[string]any) {
				out[k] = v.(string)
			}
			return out
		}
	}
	t.Fatal("it has no ConfigMap")
	return nil
}

// A small gateway knows only the operations that were approved, and carries its Org's mark. Its NetworkPolicy is written before its
// pods.
//
// Rule: SECURITY.md#what-counts
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestASmallGatewayHasOnlyWhatWasApproved(t *testing.T) {
	s := smallOf(t, ordersTool(ordersDocument), ordersDocument)
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(files(t, s)["openapi.json"]), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Paths) != 2 || len(doc.Paths["/orders/{id}"]) != 2 || doc.Paths["/orders/{id}"]["get"] == nil || doc.Paths["/orders/{id}/refund"]["post"] == nil {
		t.Errorf("its paths: %v", doc.Paths)
	}
	for file, text := range files(t, s) {
		if strings.Contains(text, "delete_order") || strings.Contains(text, "admin\"") {
			t.Errorf("%s has an operation that nobody approved:\n%s", file, text)
		}
	}
	var kinds []string
	for _, o := range s.objects {
		kinds = append(kinds, o["kind"].(string))
		m := o["metadata"].(map[string]any)
		if m["name"] != s.name || m["namespace"] != smallOnes.namespace || m["labels"].(map[string]any)[ownerLabel] != "uid-of-acme" {
			t.Errorf("%s: %v", o["kind"], m)
		}
	}
	if !slices.Equal(kinds, []string{"NetworkPolicy", "ConfigMap", "Service", "Deployment"}) {
		t.Errorf("the NetworkPolicy must come before the pods: %v", kinds)
	}
	if s.calls != (target{host: s.name + ".loopstrata-gateways-openapi.svc.cluster.local", path: "/mcp", port: callsPort}) {
		t.Errorf("the first gateway sends calls to %+v", s.calls)
	}
}

// Live's way to a small gateway needs no token. So it leads to nothing but the port that tells the name, at one exact path.
func TestTheWayWithoutATokenLeadsOnlyToTheName(t *testing.T) {
	r := renderSmall(t, openapiOrgs(nil))
	acme, found := smallNameOf(t, r, "acme"), map[string]int{}
	for _, o := range objectsOf(t, r) {
		if o.GetName() != "gateway.tools.acme.orders.live" {
			continue
		}
		found[o.GetKind()]++
		if l := o.GetLabels(); l[probeLabel] != "true" || l[smallLabel] != acme || l[ownerLabel] != "uid-of-acme" {
			t.Errorf("%s: %v", o.GetKind(), l)
		}
		spec, _ := json.Marshal(o.Object["spec"])
		want := map[string]string{
			"AgentgatewayBackend": `{"static":{"host":"` + acme + `.loopstrata-gateways-openapi.svc.cluster.local","port":3001}}`,
			"AgentgatewayPolicy": `{"targetRefs":[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"gateway.tools.acme.orders.live"}],` +
				`"traffic":{"authorization":{"action":"Allow","policy":{"matchExpressions":["true"]}}}}`,
			"HTTPRoute": `{"parentRefs":[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"gateway"}],"rules":[{"backendRefs":[{"group":"agentgateway.dev","kind":"AgentgatewayBackend","name":"gateway.tools.acme.orders.live","weight":1}],` +
				`"matches":[{"path":{"type":"Exact","value":"/.loopstrata/small/` + acme + `"}}]}]}`,
		}[o.GetKind()]
		if string(spec) != want {
			t.Errorf("%s is\n%s\nand not\n%s", o.GetKind(), spec, want)
		}
	}
	if len(found) != 3 {
		t.Errorf("it has %v", found)
	}
}

// The same input gives the same small gateway, byte for byte. Any change gives one with another name, so one that runs is never changed.
func TestASmallGatewayIsNeverChanged(t *testing.T) {
	first := smallOf(t, ordersTool(ordersDocument), ordersDocument)
	a, _ := json.Marshal(first.objects)
	for range 20 {
		b, _ := json.Marshal(smallOf(t, ordersTool(ordersDocument), ordersDocument).objects)
		if !bytes.Equal(a, b) {
			t.Fatalf("the same input gives other bytes:\n%s\n%s", a, b)
		}
	}
	other := strings.Replace(ordersDocument, "integer", "string", 1)
	fewer := ordersTool(ordersDocument)
	fewer.Operations = map[string]string{"get_order": "get_order"}
	again := ordersTool(ordersDocument)
	again.UID = "tool-uid-2"
	for name, s := range map[string]small{
		"another document":     smallOf(t, ordersTool(other), other),
		"fewer operations":     smallOf(t, fewer, ordersDocument),
		"the Tool, made again": smallOf(t, again, ordersDocument),
	} {
		if s.name == first.name {
			t.Errorf("%s: the same name, so it would change one that runs", name)
		}
	}
}

// What a small gateway can't serve safely is refused, with the reason. Examples are another OpenAPI version, another Org's address and a
// document that nobody approved.
//
// Rule: SECURITY.md#what-counts
func TestWhatASmallGatewayCannotServe(t *testing.T) {
	in := func(old, new string) func(*drivers.Tool) string {
		return func(tool *drivers.Tool) string {
			d := strings.Replace(ordersDocument, old, new, 1)
			if d == ordersDocument {
				t.Fatalf("the document has no %s", old)
			}
			return d
		}
	}
	server := func(address string) func(*drivers.Tool) string {
		return func(tool *drivers.Tool) string { tool.API.Server = address; return ordersDocument }
	}
	for name, c := range map[string]struct {
		change func(*drivers.Tool) string
		reason string
		text   string
	}{
		"OpenAPI 3.1":                  {in("3.0.3", "3.1.0"), "NotSupported", "3.0 only"},
		"OpenAPI 3.1, without a patch": {in("3.0.3", "3.1"), "NotSupported", "3.0 only"},
		"a cookie":                     {in(`"in":"header"`, `"in":"cookie"`), "NotSupported", "cookie"},
		"a parameter as content":       {in(`"name":"X-Trace","schema":{"type":"string"}`, `"name":"X-Trace","content":{"application/json":{}}`), "NotSupported", "content"},
		"a body in a form":             {in("application/json", "multipart/form-data"), "NotSupported", "a body only as"},
		"a parameter that isn't there": {in("parameters/Limit", "parameters/Other"), "NotSupported", "can't be found"},
		"a variable in a parameter":    {in("X-Trace", "${HOME}"), "NotSupported", "a $"},
		"a quote in a parameter":       {in("X-Trace", `x\" in [`), "NotSupported", "a character"},
		"an operation that's gone":     {in(`"operationId":"refund"`, `"operationId":"refund2"`), "NotSupported", "each approved operation"},
		"another method":               {in(`"post":`, `"put":`), "NotSupported", "each approved operation"},
		"another path":                 {in("/orders/{id}/refund", "/orders/{id}/delete"), "NotSupported", "each approved operation"},
		"TLS":                          {server("https://orders.acme.svc/v1"), "NotSupported", "TLS"},
		"another Org's Service":        {server("http://orders.globex.svc/v1"), "HostNotAllowed", "outside the Org's namespace"},
		"a public address":             {server("https://api.example.net/v1"), "HostNotAllowed", "own namespace"},
		"a query":                      {server("http://orders.acme.svc/v1?a=b"), "HostNotAllowed", "plain path"},
		"no document":                  {func(tool *drivers.Tool) string { tool.API = nil; return ordersDocument }, "NotSupported", "no document"},
	} {
		t.Run(name, func(t *testing.T) {
			tool := ordersTool(ordersDocument)
			document := c.change(&tool)
			if tool.API != nil {
				sum := sha256.Sum256([]byte(document))
				tool.API.Hash = hex.EncodeToString(sum[:])
			}
			_, err := smallGateway(smallOnes, "gateway", drivers.Org{Name: "acme", UID: "uid-of-acme"}, tool, []byte(document))
			e, ok := errors.AsType[*drivers.Error](err)
			if !ok || e.Reason != c.reason || !strings.Contains(e.Message, c.text) {
				t.Errorf("it says %v", err)
			}
		})
	}
	t.Run("another document than the approved one", func(t *testing.T) {
		_, err := smallGateway(smallOnes, "gateway", drivers.Org{Name: "acme", UID: "uid-of-acme"}, ordersTool(ordersDocument), []byte(ordersDocument+" "))
		if err == nil || !strings.Contains(err.Error(), "isn't the one") {
			t.Errorf("it says %v", err)
		}
	})
	t.Run("an image without a digest", func(t *testing.T) {
		s := smallOnes
		s.image = "cr.agentgateway.dev/agentgateway:v1.8.1"
		if _, err := smallGateway(s, "gateway", drivers.Org{Name: "acme", UID: "uid-of-acme"}, ordersTool(ordersDocument), []byte(ordersDocument)); err == nil {
			t.Error("it's taken")
		}
	})
}

// A small gateway's pod runs without root, without a token for Kubernetes and without any Secret. Its NetworkPolicy limits both
// directions.
//
// Rule: docs/CONTROLLER.md#security
func TestTheSmallGatewaysPods(t *testing.T) {
	b, _ := json.Marshal(smallOf(t, ordersTool(ordersDocument), ordersDocument).objects)
	for _, want := range []string{`"automountServiceAccountToken":false`, `"readOnlyRootFilesystem":true`, `"runAsNonRoot":true`, `"drop":["ALL"]`, `"replicas":1`,
		`"policyTypes":["Ingress","Egress"]`, `"kubernetes.io/metadata.name":"acme"`, `@sha256:`} {
		if !bytes.Contains(b, []byte(want)) {
			t.Errorf("the objects lack %s", want)
		}
	}
	for _, not := range []string{`"kind":"Secret"`, "secretRef", "secretName", `"env"`, `"limits":{"cpu"`} {
		if bytes.Contains(b, []byte(not)) {
			t.Errorf("the objects have %s", not)
		}
	}
}

// TestTheRealSmallGateway runs the driver's own file with agentgateway 1.8.1, from the path in LOOPSTRATA_AGENTGATEWAY, and calls it as the first
// gateway does. The API is a stand-in that says what it got.
//
// Runs with: agentgateway (tests/agentgateway/README.md#openapi-tools)
func TestTheRealSmallGateway(t *testing.T) {
	binary := os.Getenv("LOOPSTRATA_AGENTGATEWAY")
	if binary == "" {
		t.Skip("LOOPSTRATA_AGENTGATEWAY isn't set")
	}
	var got []string
	// Its own list, and not `passed`: a header that the driver adds there must be added here too.
	may := []string{"Accept", "Accept-Encoding", "Authorization", "Content-Length", "Content-Type", "Mcp-Method", "Mcp-Name", "Mcp-Protocol-Version", "Mcp-Session-Id", "X-Trace"}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		for h := range r.Header {
			if !slices.Contains(may, h) {
				t.Errorf("the API gets the header %s", h)
			}
		}
		if r.Header.Get("Authorization") != "Bearer user" {
			t.Error("the API doesn't get the user's token")
		}
		if strings.HasSuffix(r.URL.Path, "/slow") {
			time.Sleep(11 * time.Second) // agentgateway's own limit is 10 s
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer api.Close()

	s := smallOf(t, ordersTool(ordersDocument), ordersDocument)
	dir := t.TempDir()
	at, _ := url.Parse(api.URL)
	for name, text := range files(t, s) {
		if name == "config.json" { // only the addresses change: the test has no cluster
			for old, new := range map[string]string{`"host":"orders.acme.svc","path":"/v1","port":9000`: `"host":"127.0.0.1","path":"/v1","port":` + at.Port(), smallFiles: dir} {
				if !strings.Contains(text, old) {
					t.Fatalf("the file has no %s:\n%s", old, text)
				}
				text = strings.ReplaceAll(text, old, new)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	var log bytes.Buffer
	cmd := exec.CommandContext(ctx, binary, "-f", filepath.Join(dir, "config.json"))
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("agentgateway said:\n%.6000s", log.String())
		}
	}()

	hash := func(port int) string {
		a, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + smallPath(s.name))
		if err != nil {
			return ""
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return string(b)
	}
	for end := time.Now().Add(20 * time.Second); hash(hashPort) != s.name; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("it doesn't answer with its name, but with %q", hash(hashPort))
		}
	}
	if hash(callsPort) == s.name {
		t.Error("the port for calls tells the hash too")
	}
	for _, port := range []string{"15000", "15020"} { // administration and statistics
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second); err == nil {
			c.Close()
			t.Errorf("port %s is open", port)
		}
	}

	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"t","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}},`
	send := func(version, session, method, tool, body string) (int, string, http.Header) {
		r, _ := http.NewRequest("POST", "http://127.0.0.1:"+strconv.Itoa(callsPort)+"/mcp", strings.NewReader(body))
		for k, v := range map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": version,
			"Authorization": "Bearer user", "Cookie": "c=1", "X-Secret": "s", "X-Forwarded-For": "192.0.2.1"} {
			r.Header.Set(k, v)
		}
		if session != "" {
			r.Header.Set("Mcp-Session-Id", session)
		}
		if version == "2026-07-28" {
			r.Header.Set("Mcp-Method", method)
			if tool != "" {
				r.Header.Set("Mcp-Name", tool)
			}
		}
		a, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b), a.Header
	}
	_, _, h := send("2025-06-18", "", "", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	session := h.Get("Mcp-Session-Id")
	if session == "" {
		t.Fatal("it opens no session")
	}
	send("2025-06-18", session, "", "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	for _, version := range []string{"2025-06-18", "2026-07-28"} {
		id, extra := session, ""
		if version == "2026-07-28" {
			id, extra = "", meta
		}
		_, listed, _ := send(version, id, "tools/list", "", `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{`+strings.TrimSuffix(extra, ",")+`}}`)
		if !strings.Contains(listed, `"get_order"`) || !strings.Contains(listed, `"refund"`) || strings.Contains(listed, "delete_order") {
			t.Errorf("%s: its tools: %s", version, listed)
		}
		for _, c := range []struct{ name, tool, arguments, api string }{
			{"a call", "get_order", `{"path":{"id":"7"},"query":{"limit":2}}`, "GET /v1/orders/7?limit=2 "},
			{"a call with a documented header", "get_order", `{"path":{"id":"7"},"header":{"X-Trace":"a"}}`, "GET /v1/orders/7 "},
			{"a call with a body", "refund", `{"path":{"id":"7"},"body":{"amount":3}}`, `POST /v1/orders/7/refund {"amount":3}`},
			{"an undocumented parameter", "get_order", `{"path":{"id":"7"},"query":{"limit":2,"admin":1}}`, ""},
			{"only an undocumented parameter", "get_order", `{"path":{"id":"7"},"query":{"admin":1}}`, ""},
			{"a parameter of another operation", "refund", `{"path":{"id":"7"},"query":{"limit":2}}`, ""},
			{"an undocumented header", "get_order", `{"path":{"id":"7"},"header":{"X-Other":"b"}}`, ""},
			{"an undocumented body", "get_order", `{"path":{"id":"7"},"body":{"a":1}}`, ""},
			{"an unknown group", "get_order", `{"path":{"id":"7"},"cookie":{"a":"1"}}`, ""},
			{"a query that's a list", "get_order", `{"path":{"id":"7"},"query":["admin"]}`, ""},
			{"a query twice", "get_order", `{"path":{"id":"7"},"query":{"limit":2},"query":{"admin":1}}`, ""},
			{"a path out of the operation", "get_order", `{"path":{"id":"../admin"}}`, ""},
			{"an operation that nobody approved", "delete_order", `{"path":{"id":"7"}}`, ""},
		} {
			got = nil
			status, answer, _ := send(version, id, "tools/call", c.tool, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{`+extra+`"name":"`+c.tool+`","arguments":`+c.arguments+`}}`)
			if c.api == "" && len(got) > 0 || c.api != "" && !slices.Equal(got, []string{c.api}) {
				t.Errorf("%s, %s: the API got %q. The answer: %d %.300s", version, c.name, got, status, answer)
			}
		}
	}

	status, answer, _ := send("2025-06-18", session, "tools/call", "get_order", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_order","arguments":{"path":{"id":"slow"}}}}`)
	if status != 200 || !strings.Contains(answer, "ok") || strings.Contains(answer, `"error"`) {
		t.Errorf("a call that takes 11 s: %d %.300s", status, answer)
	}
}
