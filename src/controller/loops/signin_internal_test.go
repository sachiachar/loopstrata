package loops

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/identity/keycloak"
	"loopstrata.org/controller/testcluster"
)

// The policy record has the format that `agent-proxy` reads. The tests of both programs use the same file.
//
// Rule: docs/CONTROLLER.md#what-it-stores
func TestTheFormatOfThePolicyRecord(t *testing.T) {
	want, err := os.ReadFile(filepath.Join(testcluster.Root(), "tests", "fixtures", "policy-record.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(policyRecord{Format: 1, OrgUID: "3f9c21ab-0000-4000-8000-000000000001", Hash: "9b1d07",
		Agents: map[string]types.UID{"my-agent": "77aa01c2-0000-4000-8000-000000000002"},
		Tools: map[string]acceptedTool{"orders": {UID: "c1d2e3f4-0000-4000-8000-000000000003", Backend: "openapi", Host: "orders.acme.svc", Server: "http://orders.acme.svc/v1", ActsAs: "user",
			Operations: map[string]acceptedOperation{"get_order": {Effect: "read", BackendName: "get_order", Method: "GET", Path: "/orders/{id}"}}}},
		Spec: map[string]any{"agents": map[string]any{"my-agent": map[string]any{"roles": []string{"support"}, "tools": []string{"orders.get_order"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := json.Indent(&got, b, "", "  "); err != nil {
		t.Fatal(err)
	}
	if got.String()+"\n" != string(want) {
		t.Errorf("the record is\n%s\nand not\n%s", got.String(), want)
	}
}

// agent-proxy reads this record, and it's another program. The file is what both must agree on: change it only with `format`, or with a field
// that the proxy can do without.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
func TestTheFormatOfTheSignInRecord(t *testing.T) {
	want, err := os.ReadFile(filepath.Join(testcluster.Root(), "tests", "fixtures", "signin-record.json"))
	if err != nil {
		t.Fatal(err)
	}
	how, err := keycloak.New().SignIn(drivers.Provider{URL: "https://login.example.net"}, drivers.Org{Name: "acme", UID: "3f9c21ab-0000-4000-8000-000000000001"}, "acme")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(signInRecord{1, "3f9c21ab-0000-4000-8000-000000000001", how})
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := json.Indent(&got, b, "", "  "); err != nil {
		t.Fatal(err)
	}
	if got.String()+"\n" != string(want) {
		t.Errorf("the record is\n%s\nand not\n%s", got.String(), want)
	}
}
