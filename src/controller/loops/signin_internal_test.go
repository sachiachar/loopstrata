package loops

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/identity/keycloak"
	"loopstrata.org/controller/testcluster"
)

// agent-proxy reads this record, and it's another program. The file is what both must agree on: change it only with `format`, or with a field
// that the proxy can do without.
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
