package loops_test

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/testcluster"
)

// standInReader answers as the reader does, with what a test says. The reader itself is tested in its own package, against a name server and
// servers of its own.
type standInReader struct {
	mu     sync.Mutex
	answer readerpkg.Answer // its Found is every operation that the document has
	down   bool
	title  string           // of the document. Another title gives another copy
	method string           // of each operation. Empty is get
	steady string           // a host whose document has the title `one` and the method get, whatever the others have
	forged bool             // the copy has an operation that nobody asked for
	asked  []map[string]any // each question, as it came
	paths  []string         // where each was asked
}

// startReader starts a stand-in, and gives it to the controllers that the test starts.
func startReader(t *testing.T) *standInReader {
	t.Helper()
	r := &standInReader{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		var asked map[string]any
		b, _ := io.ReadAll(q.Body)
		_ = json.Unmarshal(b, &asked)
		r.asked, r.paths = append(r.asked, asked), append(r.paths, q.URL.Path)
		if r.down { // no answer at all
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
		if q.URL.Path != readerpkg.Path && q.URL.Path != readerpkg.ToolsPath {
			http.NotFound(w, q)
			return
		}
		a := r.answer // Found is all that the document has, and the answer has those that were asked
		a.Found = nil
		ops, _ := asked["operations"].([]any)
		for _, o := range ops {
			if s, _ := o.(string); slices.Contains(r.answer.Found, s) {
				a.Found = append(a.Found, s)
			}
		}
		if a.Refused == "" && !a.Unread && q.URL.Path == readerpkg.Path { // the tools of an MCP server have no copy
			title, method := r.title, r.method
			if r.steady != "" && strings.Contains(string(b), r.steady) {
				title, method = "one", ""
			}
			r.withCopy(&a, title, method)
		}
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(s.Close)
	cluster.Reader = s.URL
	t.Cleanup(func() { cluster.Reader = "" })
	return r
}

// withCopy adds the trimmed copy that the real reader gives for the operations found.
func (r *standInReader) withCopy(a *readerpkg.Answer, title, method string) {
	paths := map[string]any{}
	for _, o := range a.Found {
		paths["/"+o] = map[string]any{cmp.Or(method, "get"): map[string]any{"operationId": o}}
	}
	if r.forged {
		paths["/forged"] = map[string]any{"delete": map[string]any{"operationId": "forged"}}
	}
	a.Server = theServer
	a.Document, _ = json.Marshal(map[string]any{"openapi": "3.0.3", "info": map[string]any{"title": title, "version": "1"}, "paths": paths,
		"servers": []any{map[string]any{"url": a.Server}}})
	sum := sha256.Sum256(a.Document)
	a.Hash = hex.EncodeToString(sum[:])
}

func (r *standInReader) says(a readerpkg.Answer) {
	r.mu.Lock()
	r.answer, r.down = a, false
	r.mu.Unlock()
}
func (r *standInReader) gives(title string, forged bool) {
	r.mu.Lock()
	r.title, r.forged = title, forged
	r.mu.Unlock()
}
func (r *standInReader) calls(method string) {
	r.mu.Lock()
	r.method = method
	r.mu.Unlock()
}
func (r *standInReader) goesDown() { r.mu.Lock(); r.down = true; r.mu.Unlock() }
func (r *standInReader) questions() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// toolOrg makes an Org of that name, and its namespace.
func toolOrg(t *testing.T, name string) {
	t.Helper()
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}) // an Org's loop would make it
	put(t, cluster.Git, &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}})
}

func newTool(org, name, address string) *v1alpha1.Tool {
	return &v1alpha1.Tool{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org}, Spec: v1alpha1.ToolSpec{
		Description: "Orders.", ActsAs: "user",
		Backend: v1alpha1.ToolBackend{OpenAPI: &v1alpha1.ToolBackendOpenAPI{URL: address}},
		Operations: map[string]v1alpha1.ToolOperation{
			"get_order":    {Effect: "read"},
			"issue_refund": {Effect: "irreversible", BackendName: "refunds.issue"},
		},
	}}
}

// foundIs waits until status.found is so.
func foundIs(t *testing.T, tool *v1alpha1.Tool, want ...string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(tool), tool); err != nil {
			return err
		}
		if !slices.Equal(tool.Status.Found, want) {
			return fmt.Errorf("found %v, not %v", tool.Status.Found, want)
		}
		return nil
	})
}

// lookAgainAt changes the Tool's description, so that the loop runs again now, and not in 10 minutes.
func lookAgainAt(t *testing.T, tool *v1alpha1.Tool) {
	t.Helper()
	edit(t, tool, func(tl *v1alpha1.Tool) { tl.Spec.Description += " Again." })
}

// wakeThroughOrg changes the Org's display name. That wakes its Tools, and their spec stays the same.
func wakeThroughOrg(t *testing.T, org string) {
	t.Helper()
	edit(t, &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: org}}, func(o *v1alpha1.Org) { o.Spec.DisplayName += "x" })
}

// A Tool has the operations that its document has, and its status names one that's missing. If the document or the reader can't be
// reached, what was found stays. If the address changed too, or a server is refused, nothing stays. The reader gets no credential, and
// no message shows a secret in the address.
//
// Rule: docs/CONTROLLER.md#tool
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestAToolFindsItsOperations(t *testing.T) {
	acme(t, hosted)
	toolOrg(t, "tools-found")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	cluster.Start(t, nil, loops.Tool)

	tool := newTool("tools-found", "orders", "http://orders.tools-found.svc:8080/openapi.json?key=secret")
	put(t, cluster.Git, tool)
	becomes(t, tool, "OperationsFound", "True", "OperationsFound")
	foundIs(t, tool, "get_order", "issue_refund")
	// No policy was accepted, so nobody approved its host.
	becomes(t, tool, "Published", "False", "NotApproved")
	becomes(t, tool, "Ready", "False", "NotApproved")

	// The reader got the address, the Org and the backend's names. Nothing else: no credential.
	q := r.questions()[0]
	if q["address"] != "http://orders.tools-found.svc:8080/openapi.json?key=secret" || q["org"] != "tools-found" || len(q) != 3 {
		t.Errorf("it asked %v", q)
	}
	if ops, _ := q["operations"].([]any); len(ops) != 2 || ops[0] != "get_order" || ops[1] != "refunds.issue" {
		t.Errorf("it asked for %v", q["operations"])
	}

	t.Run("one is missing", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order"}})
		lookAgainAt(t, tool)
		if message := becomes(t, tool, "OperationsFound", "False", "NotFound"); !strings.Contains(message, "issue_refund") {
			t.Errorf("it doesn't say which: %s", message)
		}
		foundIs(t, tool, "get_order")
		becomes(t, tool, "Published", "Unknown", "Waiting")
	})

	t.Run("it can't be read: what was found stays", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
		lookAgainAt(t, tool)
		foundIs(t, tool, "get_order", "issue_refund")
		r.says(readerpkg.Answer{Unread: true})
		wakeThroughOrg(t, "tools-found") // the Tool's spec is the same: as when it's read again after 10 minutes
		message := becomes(t, tool, "OperationsFound", "False", "NoAnswer")
		if message != "openapi http://orders.tools-found.svc:8080: the document could not be read" {
			t.Errorf("it says %q", message)
		}
		foundIs(t, tool, "get_order", "issue_refund")
	})

	t.Run("the reader is down", func(t *testing.T) {
		r.goesDown()
		wakeThroughOrg(t, "tools-found")
		testcluster.Eventually(t, func() error { // it was NoAnswer already, with another message
			if message := becomes(t, tool, "OperationsFound", "False", "NoAnswer"); message != "the reader gives no answer" {
				return fmt.Errorf("it says %q", message)
			}
			return nil
		})
		foundIs(t, tool, "get_order", "issue_refund")
	})

	t.Run("the address changes, and can't be read: nothing stays", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
		lookAgainAt(t, tool)
		becomes(t, tool, "OperationsFound", "True", "OperationsFound")
		foundIs(t, tool, "get_order", "issue_refund")
		r.says(readerpkg.Answer{Unread: true})
		edit(t, tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Backend.OpenAPI.URL = "http://other.tools-found.svc:8080/openapi.json"
		})
		becomes(t, tool, "OperationsFound", "False", "NoAnswer")
		foundIs(t, tool) // nobody read the new address
	})

	t.Run("the spec changes while the reader is down: nothing stays", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
		edit(t, tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Backend.OpenAPI.URL = "http://orders.tools-found.svc:8080/openapi.json"
		})
		becomes(t, tool, "OperationsFound", "True", "OperationsFound")
		foundIs(t, tool, "get_order", "issue_refund")
		r.goesDown()
		lookAgainAt(t, tool)
		becomes(t, tool, "OperationsFound", "False", "NoAnswer")
		foundIs(t, tool)
	})

	t.Run("a server in the document is refused: nothing stays", func(t *testing.T) {
		r.says(readerpkg.Answer{Refused: "server", Why: "private"})
		lookAgainAt(t, tool)
		message := becomes(t, tool, "OperationsFound", "False", "HostNotAllowed")
		if !strings.Contains(message, "a server that the document names leads to an address inside the cluster") || strings.Contains(message, "secret") {
			t.Errorf("it says %q", message)
		}
		foundIs(t, tool)
	})
}

// An address inside the cluster, of another Org or of a metadata service is refused by its name, as in CI. So is one with a password.
// The reader isn't asked.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestAToolsAddressIsCheckedFirst(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "tools-checked")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	cluster.Start(t, nil, loops.Tool)
	for i, address := range []string{
		"http://orders.birch.svc:8080/openapi.json",   // another Org's Service
		"https://kubernetes.default.svc/openapi/v3",   // the API server
		"https://10.96.0.1/openapi/v3",                // by its address
		"http://169.254.169.254/latest/meta-data/",    // a metadata service
		"http://metadata.google.internal/v1/",         //
		"https://[fd00:ec2::254]/",                    //
		"http://docs.example.net/openapi.json",        // http for a public name
		"https://user:secret@docs.example.net/x.json", // a user name
	} {
		tool := newTool("tools-checked", "refused-"+string(rune('a'+i)), address)
		put(t, cluster.Git, tool)
		if message := becomes(t, tool, "OperationsFound", "False", "HostNotAllowed"); strings.Contains(message, "secret") {
			t.Errorf("%s: it shows the user name: %s", address, message)
		}
	}
	if q := r.questions(); len(q) > 0 {
		t.Errorf("it asked the reader %v", q)
	}
}

// The reader refuses what only it can see: where a name leads.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestTheReaderRefusesAnAddress(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "tools-refused")
	r := startReader(t)
	r.says(readerpkg.Answer{Refused: "address", Why: "alias"})
	cluster.Start(t, nil, loops.Tool)
	tool := newTool("tools-refused", "orders", "http://orders.tools-refused.svc:8080/openapi.json")
	put(t, cluster.Git, tool)
	if message := becomes(t, tool, "OperationsFound", "False", "HostNotAllowed"); !strings.Contains(message, "alias (ExternalName)") {
		t.Errorf("it says %q", message)
	}
	becomes(t, tool, "Ready", "False", "HostNotAllowed")
}

// The reader refuses a document that no gateway can serve safely. What was found before isn't published any more.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestTheReaderRefusesADocument(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "tools-unsafe")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	cluster.Start(t, nil, loops.Tool)
	tool := newTool("tools-unsafe", "orders", "http://orders.tools-unsafe.svc:8080/openapi.json")
	put(t, cluster.Git, tool)
	becomes(t, tool, "OperationsFound", "True", "OperationsFound")
	foundIs(t, tool, "get_order", "issue_refund")
	for _, c := range []struct {
		answer       readerpkg.Answer
		reason, says string
	}{
		{readerpkg.Answer{Refused: "document", Why: "duplicate", Operation: "get_order"}, "UnsafeDocument", "two operations have the operationId get_order"},
		{readerpkg.Answer{Refused: "document", Why: "header", Operation: "refunds.issue", Header: "authorization"}, "UnsafeDocument", "operation refunds.issue has the header parameter authorization"},
		{readerpkg.Answer{Refused: "document", Why: "ref", Operation: "get_order"}, "UnsafeDocument", "operation get_order has a $ref"},
		{readerpkg.Answer{Refused: "document", Why: "path"}, "UnsafeDocument", "a path item is a $ref"},
		{readerpkg.Answer{Refused: "document", Why: "hosts"}, "UnsafeDocument", "more than one host"},
		{readerpkg.Answer{Refused: "document", Why: "size"}, "TooLarge", "fits in a ConfigMap"},
	} {
		r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
		lookAgainAt(t, tool)
		becomes(t, tool, "OperationsFound", "True", "OperationsFound")
		r.says(c.answer)
		lookAgainAt(t, tool)
		if message := becomes(t, tool, "OperationsFound", "False", c.reason); !strings.Contains(message, c.says) {
			t.Errorf("%s: it says %q", c.answer.Why, message)
		}
		foundIs(t, tool)
		becomes(t, tool, "Ready", "False", c.reason)
	}
}

// A Tool with a code sandbox comes after version 1. It's refused, and the reader isn't asked.
//
// Rule: docs/CONTROLLER.md#what-version-1-covers
func TestAToolOfVersion1Only(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "tools-later")
	r := startReader(t)
	cluster.Start(t, nil, loops.Tool)
	code := newTool("tools-later", "code", "")
	code.Spec.Backend = v1alpha1.ToolBackend{CodeSandbox: &v1alpha1.ToolBackendCodeSandbox{Language: "python"}}
	code.Spec.Operations = map[string]v1alpha1.ToolOperation{"run": {Effect: "read"}}
	put(t, cluster.Git, code)
	becomes(t, code, "OperationsFound", "False", "NotInThisVersion")
	if q := r.questions(); len(q) > 0 {
		t.Errorf("it asked the reader %v", q)
	}
}

// A Tool waits for the Platform, and then for its Org, and says which one is missing. It goes on by itself.
func TestAToolWaitsForThePlatformAndItsOrg(t *testing.T) {
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tools-early"}})
	tool := newTool("tools-early", "orders", "http://orders.tools-early.svc:8080/openapi.json")
	put(t, cluster.Git, tool)
	cluster.Start(t, nil, loops.Tool)
	becomes(t, tool, "OperationsFound", "False", "NoPlatform")
	acme(t, nil)
	becomes(t, tool, "OperationsFound", "False", "NotAnOrg")
	put(t, cluster.Git, &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "tools-early"}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}})
	becomes(t, tool, "OperationsFound", "True", "OperationsFound")
}
