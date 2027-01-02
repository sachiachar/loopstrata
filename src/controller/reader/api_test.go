package reader

import (
	"context"
	"strings"
	"testing"

	"loopstrata.org/controller/drivers"
)

// A document's copy says for each operation which method and path it calls, and at which server. The policy approves these.
//
// Rule: docs/CONTROLLER.md#tool
// Rule: docs/CONTROLLER.md#the-trimmed-copy
func TestWhatACopySaysOfItsCalls(t *testing.T) {
	w := trimWorld(t)
	a := w.docAt(1, strings.ReplaceAll(orders, `"requestBody": {"$ref": "https://other.example.net/refund.json"}, `, ""), "get_order", "delete_order", "issue_refund")
	api, err := APIOf(context.Background(), a.Document)
	if err != nil || api.Server != "https://api.example.net/v1" {
		t.Fatalf("%v, %+v, of %+v", err, api, a)
	}
	want := map[string]drivers.Call{"get_order": {Method: "GET", Path: "/orders/{id}"}, "delete_order": {Method: "DELETE", Path: "/orders/{id}"}, "issue_refund": {Method: "POST", Path: "/refunds"}}
	if len(api.Calls) != len(want) {
		t.Errorf("it has %+v", api.Calls)
	}
	for id, c := range want {
		if api.Calls[id] != c {
			t.Errorf("%s is %+v, and not %+v", id, api.Calls[id], c)
		}
	}
}

// Only a copy has one server, and one operation for each operationId. In anything else, nobody could tell where a call goes.
//
// Rule: docs/CONTROLLER.md#the-trimmed-copy
func TestWhatIsNoCopyHasNoCalls(t *testing.T) {
	const get = `"/a": {"get": {"operationId": "x"}}`
	for name, document := range map[string]string{
		"not JSON":            `openapi: 3.0.3`,
		"no server":           `{"openapi": "3.0.3", "paths": {` + get + `}}`,
		"an empty server":     `{"openapi": "3.0.3", "servers": [{}], "paths": {` + get + `}}`,
		"two servers":         `{"openapi": "3.0.3", "servers": [{"url": "https://a.example.net"}, {"url": "https://b.example.net"}], "paths": {` + get + `}}`,
		"another key":         `{"openapi": "3.0.3", "Servers": [{"url": "https://a.example.net"}], "paths": {` + get + `}}`,
		"one id twice":        `{"openapi": "3.0.3", "servers": [{"url": "https://a.example.net"}], "paths": {` + get + `, "/b": {"delete": {"operationId": "x"}}}}`,
		"an operation, no id": `{"openapi": "3.0.3", "servers": [{"url": "https://a.example.net"}], "paths": {"/a": {"get": {}}}}`,
	} {
		if api, err := APIOf(context.Background(), []byte(document)); err == nil || api.Server != "" || len(api.Calls) > 0 {
			t.Errorf("%s: %+v, %v", name, api, err)
		}
	}
}
