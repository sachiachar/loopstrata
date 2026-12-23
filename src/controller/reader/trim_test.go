package reader

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// --- the trimmed copy ---

// docAt serves a document at a name of its own, and reads it.
func (w *world) docAt(i int, doc string, operations ...string) Answer {
	w.t.Helper()
	name := fmt.Sprintf("trim-%d.example.net.", i)
	w.serve(name, fmt.Sprintf("93.184.220.%d", i+1), "443", true, text(doc))
	return w.read("https://"+strings.TrimSuffix(name, ".")+"/openapi.json", operations...)
}

// trimWorld is a world where api.example.net and api2.example.net are public.
func trimWorld(t *testing.T) *world {
	w := newWorld(t)
	w.dns.set("api.example.net.", records{addresses: []string{public}})
	w.dns.set("api2.example.net.", records{addresses: []string{"93.184.215.99"}})
	return w
}

const orders = `{
  "openapi": "3.0.3",
  "info": {"title": "Orders", "version": "1.2", "description": "Not copied."},
  "servers": [{"url": "https://api.example.net/v1"}],
  "security": [{"key": []}],
  "paths": {
    "/orders/{id}": {
      "summary": "Not copied.",
      "parameters": [{"$ref": "#/components/parameters/Id"}],
      "get": {"operationId": "get_order", "security": [{"key": []}], "servers": [{"url": "https://api.example.net/v1"}],
              "callbacks": {"done": {"{$request.body#/url}": {"post": {"responses": {"200": {"description": "ok"}}}}}},
              "responses": {"200": {"description": "An order.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Order"}}}}}},
      "delete": {"operationId": "delete_order", "responses": {"204": {"description": "Gone.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Secret"}}}}}}
    },
    "/refunds": {
      "post": {"operationId": "issue_refund", "requestBody": {"$ref": "https://other.example.net/refund.json"}, "responses": {"200": {"description": "ok"}}}
    }
  },
  "components": {
    "parameters": {"Id": {"name": "id", "in": "path", "required": true, "schema": {"type": "string", "maxLength": 9007199254740993}}},
    "schemas": {
      "Order": {"type": "object", "properties": {"lines": {"type": "array", "items": {"$ref": "#/components/schemas/Line"}}, "self": {"$ref": "#/components/schemas/Order"}}},
      "Line": {"type": "object", "properties": {"sku": {"type": "string", "description": "<b>&</b>"}, "amount": {"type": "number", "example": 2}}},
      "Secret": {"type": "string"},
      "Unused": {"type": "string"}
    },
    "securitySchemes": {"key": {"type": "apiKey", "in": "header", "name": "X-Key"}}
  }
}`

// The copy has only the operations asked for, their path's parameters, one server and the components that they reference. It's JSON that the
// reader wrote: the same document gives the same bytes, whatever the order of its keys or its format.
func TestTheTrimmedCopy(t *testing.T) {
	w := trimWorld(t)
	a := w.docAt(0, orders, "get_order", "missing")
	if !slices.Equal(a.Found, []string{"get_order"}) || a.Refused != "" || a.Unread {
		t.Fatalf("%+v", a)
	}
	if sum := sha256.Sum256(a.Document); a.Hash != hex.EncodeToString(sum[:]) {
		t.Errorf("the hash %s isn't the copy's", a.Hash)
	}
	if a.Server != "https://api.example.net/v1" {
		t.Errorf("server %q", a.Server)
	}
	want := `{"components":{"parameters":{"Id":{"in":"path","name":"id","required":true,"schema":{"maxLength":9007199254740993,"type":"string"}}},` +
		`"schemas":{"Line":{"properties":{"amount":{"example":2,"type":"number"},"sku":{"description":"<b>&</b>","type":"string"}},"type":"object"},` +
		`"Order":{"properties":{"lines":{"items":{"$ref":"#/components/schemas/Line"},"type":"array"},"self":{"$ref":"#/components/schemas/Order"}},"type":"object"}}},` +
		`"info":{"title":"Orders","version":"1.2"},"openapi":"3.0.3",` +
		`"paths":{"/orders/{id}":{"get":{"operationId":"get_order","responses":{"200":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Order"}}},"description":"An order."}}},` +
		`"parameters":[{"$ref":"#/components/parameters/Id"}]}},"servers":[{"url":"https://api.example.net/v1"}]}`
	if string(a.Document) != want {
		t.Errorf("the copy is\n%s\nnot\n%s", a.Document, want)
	}
	// Each $ref in it is to its own components.
	for _, ref := range regexp.MustCompile(`"\$ref":"([^"]*)"`).FindAllStringSubmatch(string(a.Document), -1) {
		if !strings.HasPrefix(ref[1], "#/components/") {
			t.Errorf("a $ref out of the copy: %s", ref[1])
		}
	}

	// The same document again, in another order and in YAML, gives the same bytes.
	if again := w.docAt(1, orders, "get_order"); !bytes.Equal(again.Document, a.Document) || again.Hash != a.Hash {
		t.Errorf("read again: %s", again.Document)
	}
	yaml := `openapi: 3.0.3
components:
  securitySchemes: {key: {type: apiKey, in: header, name: X-Key}}
  schemas:
    Unused: {type: string}
    Secret: {type: string}
    Line: {type: object, properties: {amount: {type: number, example: 2}, sku: {type: string, description: "<b>&</b>"}}}
    Order: {type: object, properties: {self: {$ref: "#/components/schemas/Order"}, lines: {type: array, items: {$ref: "#/components/schemas/Line"}}}}
  parameters:
    Id: {name: id, in: path, required: true, schema: {type: string, maxLength: 9007199254740993}}
paths:
  /orders/{id}:
    get:
      operationId: get_order
      responses: {"200": {description: An order., content: {application/json: {schema: {$ref: "#/components/schemas/Order"}}}}}
    parameters: [{$ref: "#/components/parameters/Id"}]
servers: [{url: "https://api.example.net/v1"}]
info: {version: "1.2", title: Orders}
`
	if y := w.docAt(2, yaml, "get_order"); !bytes.Equal(y.Document, a.Document) {
		t.Errorf("from YAML:\n%s", y.Document)
	}

	// Without servers, the server is the root of the document's own address, which was checked.
	if b := w.docAt(3, openapi("", "x"), "x"); b.Server != "https://trim-3.example.net/" || !strings.Contains(string(b.Document), `"servers":[{"url":"https://trim-3.example.net/"}]`) {
		t.Errorf("no servers: %+v", b)
	}
	// A server's variables take their defaults.
	if b := w.docAt(4, openapi(`"servers": [{"url": "https://api.example.net/{v}", "variables": {"v": {"default": "v2", "enum": ["v1", "v2"]}}}],`, "x"), "x"); b.Server != "https://api.example.net/v2" {
		t.Errorf("variables: %+v", b)
	}
}

// Each refusal has a document that must be refused, and one close to it that mustn't. Each asks for x.
func TestDocumentsThatAreRefused(t *testing.T) {
	w := trimWorld(t)
	doc := func(servers, paths, components string) string {
		return `{"openapi": "3.0.3", ` + servers + ` "paths": {` + paths + `}, "components": {` + components + `}}`
	}
	x := func(op string) string { return `"/x": {"get": {"operationId": "x"` + op + `}}` }
	y := func(op string) string { return `"/y": {"get": {"operationId": "y"` + op + `}}` }
	header := func(name string) string {
		return `, "parameters": [{"name": "` + name + `", "in": "header", "schema": {"type": "string"}}]`
	}
	// chain is the parameters P0 to Pn of the components: each refers to the next, and Pn is `last`.
	chain := func(n int, last string) string {
		var ps []string
		for i := range n {
			ps = append(ps, fmt.Sprintf(`"P%d": {"$ref": "#/components/parameters/P%d"}`, i, i+1))
		}
		return `"parameters": {` + strings.Join(append(ps, fmt.Sprintf(`"P%d": %s`, n, last)), ", ") + `}`
	}
	// discriminator is a body whose schema maps the value c to `to`.
	discriminator := func(to string) string {
		return `, "requestBody": {"content": {"application/json": {"schema": {"oneOf": [{"$ref": "#/components/schemas/C"}], "discriminator": {"propertyName": "kind", "mapping": {"c": ` + to + `}}}}}}`
	}
	for i, c := range []struct {
		doc                    string
		why, operation, header string // empty: it's served
	}{
		// An operation id that two operations have: a gateway couldn't tell which one was approved.
		{doc("", x("")+`, "/x2": {"post": {"operationId": "x"}}`, ""), "duplicate", "x", ""},
		// Operation y isn't asked for.
		{doc("", x("")+`, "/x2": {"get": {"operationId": "y"}, "post": {"operationId": "y"}}`, ""), "", "", ""},

		// More than one server.
		{doc(`"servers": [{"url": "https://api.example.net"}, {"url": "https://api2.example.net"}],`, x(""), ""), "hosts", "", ""},
		{doc(`"servers": [{"url": "https://{h}.example.net", "variables": {"h": {"default": "api", "enum": ["api", "api2"]}}}],`, x(""), ""), "hosts", "", ""},
		{doc(`"servers": [{"url": "https://api.example.net/v1"}, {"url": "https://api.example.net/v2"}],`, x(""), ""), "hosts", "", ""},
		// The path's.
		{doc(`"servers": [{"url": "https://api.example.net/v1"}],`, `"/x": {"servers": [{"url": "https://api.example.net"}, {"url": "https://api2.example.net"}], "get": {"operationId": "x"}}`, ""), "hosts", "", ""},
		// Another port.
		{doc(`"servers": [{"url": "https://api.example.net/v1"}, {"url": "https://api.example.net:8443/v1"}],`, x(""), ""), "hosts", "", ""},
		// The server of operation y doesn't apply.
		{doc(`"servers": [{"url": "https://api.example.net/v1"}],`, x("")+","+y(`, "servers": [{"url": "https://api2.example.net"}]`), ""), "", "", ""},
		// The server of operation x replaces the document's.
		{doc(`"servers": [{"url": "https://api2.example.net"}],`, x(`, "servers": [{"url": "https://api.example.net/v1"}]`), ""), "", "", ""},
		// One host.
		{doc(`"servers": [{"url": "https://api.example.net/{v}", "variables": {"v": {"default": "v1", "enum": ["v1", "v2"]}}}],`, x(""), ""), "", "", ""},

		// A $ref out of the document's components.
		{doc("", x(`, "requestBody": {"$ref": "https://other.example.net/body.json"}`), ""), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"$ref": "bodies.json#/Body"}`), ""), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"$ref": "#/paths/~1y/get/requestBody"}`)+","+y(`, "requestBody": {"content": {}}`), ""), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"$ref": "#/components/requestBodies/Missing"}`), ""), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"$ref": "#/components/requestBodies/Body"}`), `"requestBodies": {"Body": {"content": {"application/json": {"schema": {"$ref": "https://other.example.net/s.json"}}}}}`), "ref", "x", ""},
		{doc("", `"/x": {"parameters": [{"$ref": "file:///etc/passwd"}], "get": {"operationId": "x"}}`, ""), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"$ref": "#/components/requestBodies/Body"}`), `"requestBodies": {"Body": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/S/properties/a"}}}}}, "schemas": {"S": {"properties": {"a": {"type": "string"}}}}`), "", "", ""},
		// Operation y isn't copied.
		{doc("", x("")+","+y(`, "requestBody": {"$ref": "https://other.example.net/body.json"}`), ""), "", "", ""},

		// A path item that's a $ref, even inside the document: an operation could be there, and nothing would check it.
		{doc("", x("")+`, "/y": {"$ref": "#/components/pathItems/Y"}`, `"pathItems": {"Y": {"get": {"operationId": "y"}}}`), "path", "", ""},
		{doc("", x("")+`, "/y": {"$ref": "https://other.example.net/y.json"}`, ""), "path", "", ""},
		{doc("", `"/x": {"parameters": [{"$ref": "#/components/parameters/P"}], "get": {"operationId": "x"}}`, `"parameters": {"P": {"name": "p", "in": "query"}}`), "", "", ""},

		// A header that a model may not set.
		{doc("", x(header("Authorization")), ""), "header", "x", "authorization"},
		{doc("", x(header("cookie")), ""), "header", "x", "cookie"},
		{doc("", x(header("HOST")), ""), "header", "x", "host"},
		{doc("", x(header("Forwarded")), ""), "header", "x", "forwarded"},
		// A name that starts with x-forwarded- is given as x-forwarded-*: a refusal repeats no name of the document's, however long.
		{doc("", x(header("X-Forwarded-For")), ""), "header", "x", "x-forwarded-*"},
		{doc("", x(header("x-forwarded-host")), ""), "header", "x", "x-forwarded-*"},
		{doc("", x(header("X-Forwarded-"+strings.Repeat("a", 5000))), ""), "header", "x", "x-forwarded-*"},
		{doc("", x(header("Transfer-Encoding")), ""), "header", "x", "transfer-encoding"},
		{doc("", x(header("TE")), ""), "header", "x", "te"},
		{doc("", x(header("Connection ")), ""), "header", "x", "connection"},
		{doc("", x(header("Proxy-Authorization")), ""), "header", "x", "proxy-authorization"},
		{doc("", x(header("Upgrade")), ""), "header", "x", "upgrade"},
		{doc("", x(header("Keep-Alive")), ""), "header", "x", "keep-alive"},
		{doc("", x(header("Trailer")), ""), "header", "x", "trailer"},
		{doc("", x(header("Proxy-Authenticate")), ""), "header", "x", "proxy-authenticate"},
		// The path's.
		{doc("", `"/x": {"parameters": [{"name": "Authorization", "in": "Header"}], "get": {"operationId": "x"}}`, ""), "header", "x", "authorization"},
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/A"}]`), `"parameters": {"A": {"$ref": "#/components/parameters/B"}, "B": {"name": "Cookie", "in": "header"}}`), "header", "x", "cookie"},
		{doc("", x(`, "parameters": [{"name": "Authorization", "in": "query"}]`), ""), "", "", ""},
		{doc("", x(header("X-Request-Id")), ""), "", "", ""},
		{doc("", x(header("X-Forwarded")), ""), "", "", ""},
		// Operation y isn't copied.
		{doc("", x("")+","+y(header("Authorization")), ""), "", "", ""},
		// The header beside a $ref: OpenAPI says to ignore it, but a gateway might not.
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/S", "name": "Authorization", "in": "header"}]`), `"parameters": {"S": {"name": "s", "in": "query"}}`), "header", "x", "authorization"},
		// A long chain of references is followed to its end.
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/P0"}]`), chain(40, `{"name": "Authorization", "in": "header"}`)), "header", "x", "authorization"},
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/P0"}]`), chain(40, `{"name": "p", "in": "query"}`)), "", "", ""},
		// Where a parameter goes, a $ref is to a parameter of the components, and to no part of one.
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/Wrap/inner"}]`), `"parameters": {"Wrap": {"inner": {"name": "Authorization", "in": "header"}}}`), "ref", "x", ""},
		{doc("", x(`, "parameters": [{"$ref": "#/components/schemas/H/properties/a"}]`), `"schemas": {"H": {"properties": {"a": {"name": "Authorization", "in": "header"}}}}`), "ref", "x", ""},
		{doc("", x(`, "parameters": [{"$ref": "#/components/schemas/P"}]`), `"schemas": {"P": {"name": "p", "in": "query"}}`), "ref", "x", ""},
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/A"}]`), `"parameters": {"A": {"$ref": "#/components/headers/B"}}, "headers": {"B": {"name": "p", "in": "query"}}`), "ref", "x", ""},
		{doc("", x(`, "parameters": {"$ref": "#/components/parameters/L"}`), `"parameters": {"L": [{"name": "Cookie", "in": "header"}]}`), "ref", "x", ""},
		// A loop of references leads to nothing.
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/A"}]`), `"parameters": {"A": {"$ref": "#/components/parameters/A"}}`), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"$ref": "#/components/requestBodies/A"}`), `"requestBodies": {"A": {"$ref": "#/components/requestBodies/B"}, "B": {"$ref": "#/components/requestBodies/A"}}`), "ref", "x", ""},
		// A schema that refers to itself isn't a loop of references: it leads to a schema.
		{doc("", x(`, "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/T"}}}}`), `"schemas": {"T": {"properties": {"child": {"$ref": "#/components/schemas/T"}}}}`), "", "", ""},
		// Two references whose names are the same when read, and lead to two components. The document has only one.
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/q~1b"}, {"$ref": "#/components/parameters~1q/b"}]`), `"parameters": {"q/b": {"name": "qb", "in": "query"}}`), "ref", "x", ""},
		{doc("", x(`, "parameters": [{"$ref": "#/components/parameters/q~1b"}]`), `"parameters": {"q/b": {"name": "qb", "in": "query"}}`), "", "", ""},
		// The JSON pointer is followed to its end, also into a list.
		{doc("", x(`, "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/S/properties/missing"}}}}`), `"schemas": {"S": {"properties": {"a": {"type": "string"}}}}`), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/S/allOf/0"}}}}`), `"schemas": {"S": {"allOf": [{"type": "string"}]}}`), "", "", ""},
		{doc("", x(`, "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/S/allOf/1"}}}}`), `"schemas": {"S": {"allOf": [{"type": "string"}]}}`), "ref", "x", ""},
		{doc("", x(`, "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/S/allOf/00"}}}}`), `"schemas": {"S": {"allOf": [{"type": "string"}]}}`), "ref", "x", ""},
		// A discriminator's mapping is references too.
		{doc("", x(discriminator(`"https://other.example.net/b.json"`)), `"schemas": {"C": {"type": "object"}}`), "ref", "x", ""},
		{doc("", x(discriminator(`"#/components/schemas/Missing"`)), `"schemas": {"C": {"type": "object"}}`), "ref", "x", ""},
		{doc("", x(discriminator(`"Missing"`)), `"schemas": {"C": {"type": "object"}}`), "ref", "x", ""},
		{doc("", x(discriminator(`"#/components/schemas/C"`)), `"schemas": {"C": {"type": "object"}}`), "", "", ""},
		{doc("", x(discriminator(`"C"`)), `"schemas": {"C": {"type": "object"}}`), "", "", ""},

		// The order of the refusals: the path, then duplicate, hosts, ref, header and size.
		{doc(`"servers": [{"url": "https://api.example.net"}, {"url": "https://api2.example.net"}],`, x(header("Authorization")+`, "requestBody": {"$ref": "https://other.example.net/b.json"}`)+`, "/x2": {"post": {"operationId": "x"}}`, ""), "duplicate", "x", ""},
		{doc(`"servers": [{"url": "https://api.example.net"}, {"url": "https://api2.example.net"}],`, x(header("Authorization")+`, "requestBody": {"$ref": "https://other.example.net/b.json"}`), ""), "hosts", "", ""},
		{doc("", x(header("Authorization")+`, "requestBody": {"$ref": "https://other.example.net/b.json"}`), ""), "ref", "x", ""},
		{doc("", x(header("Authorization")+`, "requestBody": {"$ref": "https://other.example.net/b.json"}`)+`, "/y": {"$ref": "#/components/pathItems/Y"}`, ""), "path", "", ""},
	} {
		a := w.docAt(i, c.doc, "x")
		if c.why == "" {
			if !slices.Equal(a.Found, []string{"x"}) || a.Refused != "" || len(a.Document) == 0 {
				t.Errorf("%d: refused: %+v", i, a)
			}
			continue
		}
		if a.Refused != "document" || a.Why != c.why || a.Operation != c.operation || a.Header != c.header || a.Found != nil || a.Document != nil {
			t.Errorf("%d: %+v, not %s %s %s", i, a, c.why, c.operation, c.header)
		}
		// It says nothing else of the document.
		if b, _ := json.Marshal(a); strings.Contains(string(b), "example.net") || strings.Contains(string(b), "passwd") {
			t.Errorf("%d: it says %s", i, b)
		}
	}
}

// The copy must fit in a ConfigMap. The document may be larger: what isn't copied doesn't count.
func TestATrimmedCopyTooLarge(t *testing.T) {
	w := trimWorld(t)
	withText := func(n int, also string) string {
		return `{"openapi": "3.0.3", "paths": {"/x": {"get": {"operationId": "x", "description": "` + strings.Repeat("a", n) + `"}}` + also + `}}`
	}
	if a := w.docAt(0, withText(mostCopy, ""), "x"); a.Refused != "document" || a.Why != "size" || a.Document != nil {
		t.Errorf("too large: %+v", a)
	}
	if a := w.docAt(1, withText(mostCopy-200, ""), "x"); len(a.Document) == 0 || len(a.Document) > mostCopy {
		t.Errorf("just under: %d bytes, %+v", len(a.Document), a.Refused)
	}
	large := `, "/y": {"get": {"operationId": "y", "description": "` + strings.Repeat("b", 3<<19) + `"}}`
	if a := w.docAt(2, withText(10, large), "x"); len(a.Document) == 0 || len(a.Document) > 1000 {
		t.Errorf("a large document, a small copy: %d bytes, %+v", len(a.Document), a.Refused)
	}

	// The answer with the largest copy reaches the controller, in base64.
	s := httptest.NewServer(w.reader.Handler(discard()))
	defer s.Close()
	got, err := NewClient(s.URL).Operations(t.Context(), "https://trim-1.example.net/openapi.json", "acme", []string{"x"})
	if err != nil || len(got.Document) < mostCopy-1000 || got.Server != "https://trim-1.example.net/" {
		t.Errorf("%d bytes, %v", len(got.Document), err)
	}
}

// Numbers are written again in a short form, from JSON as from YAML. A version that YAML reads as a number stays in the copy, as text.
func TestNumbersInTheCopy(t *testing.T) {
	w := trimWorld(t)
	for i, doc := range []string{
		`{"openapi": "3.0.3", "info": {"title": "T", "version": 2}, "paths": {"/x": {"get": {"operationId": "x", "parameters": [{"name": "n", "in": "query", "schema": {"type": "number", "example": 1.50, "maximum": 1e3}}]}}}}`,
		"openapi: 3.0.3\ninfo: {title: T, version: 2}\npaths:\n  /x:\n    get:\n      operationId: x\n      parameters: [{name: n, in: query, schema: {type: number, example: 1.50, maximum: 1000.0}}]\n",
	} {
		a := w.docAt(i, doc, "x")
		for _, want := range []string{`"info":{"title":"T","version":"2"}`, `"example":1.5`, `"maximum":1000`} {
			if !strings.Contains(string(a.Document), want) {
				t.Errorf("%d: no %s in %s", i, want, a.Document)
			}
		}
	}
}
