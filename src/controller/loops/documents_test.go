package loops_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

const (
	documentLabel     = "loopstrata.org/document"
	presentAnnotation = "loopstrata.org/present"
)

// copiesOf is the copies with a Tool's mark.
func copiesOf(t *testing.T, tool types.UID) []corev1.ConfigMap {
	t.Helper()
	list := &corev1.ConfigMapList{}
	if err := cluster.Admin.List(t.Context(), list, client.InNamespace(testcluster.Namespace), client.HasLabels{documentLabel},
		client.MatchingLabels{engine.OwnerLabel: string(tool)}); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

// theServer is the one server in the documents of these tests.
const theServer = "https://api.example.net/v1"

// putCopy keeps a copy for a Tool as its loop does, and makes it the present one. It stays after a subtest, since the next one can need it. calls has each operationId, with its method and path: `get /orders`.
func putCopy(t *testing.T, tl *v1alpha1.Tool, server, title string, calls map[string]string) *corev1.ConfigMap {
	t.Helper()
	paths := map[string]map[string]any{}
	for id, call := range calls {
		method, path, _ := strings.Cut(call, " ")
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][method] = map[string]any{"operationId": id}
	}
	document, err := json.Marshal(map[string]any{"openapi": "3.0.3", "info": map[string]any{"title": title, "version": "1"}, "paths": paths, "servers": []any{map[string]any{"url": server}}})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(document)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "openapi-" + string(tl.UID) + "-" + hex.EncodeToString(sum[:]), Namespace: testcluster.Namespace,
			Labels: map[string]string{engine.OwnerLabel: string(tl.UID), engine.OrgLabel: tl.Namespace, documentLabel: "openapi-1"}},
		Immutable: new(true),
		Data:      map[string]string{"openapi.json": string(document)},
	}
	highest := 0
	var there *corev1.ConfigMap
	for _, c := range copiesOf(t, tl.UID) {
		n, _ := strconv.Atoi(c.Annotations[presentAnnotation])
		highest = max(highest, n)
		if c.Name == cm.Name {
			there = &c
		}
	}
	mark := map[string]string{presentAnnotation: strconv.Itoa(highest + 1)}
	if there != nil {
		there.Annotations = mark
		err = cluster.Admin.Update(t.Context(), there)
		cm = there
	} else {
		cm.Annotations = mark
		err = cluster.Admin.Create(t.Context(), cm)
	}
	if err != nil {
		t.Fatal(err)
	}
	return cm
}

// onlyCopy is putCopy, and then the Tool has no other copy.
func onlyCopy(t *testing.T, tl *v1alpha1.Tool, server string, calls map[string]string) {
	t.Helper()
	dropsCopies(t, tl, putCopy(t, tl, server, "", calls).Name)
}

// dropsCopies deletes a Tool's copies, but those with these names.
func dropsCopies(t *testing.T, tl *v1alpha1.Tool, but ...string) {
	t.Helper()
	for _, cm := range copiesOf(t, tl.UID) {
		if !slices.Contains(but, cm.Name) {
			if err := client.IgnoreNotFound(cluster.Admin.Delete(t.Context(), &cm)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// oneCopy waits until a Tool has one copy, whose document has this title, and gives it.
func oneCopy(t *testing.T, tool *v1alpha1.Tool, title string) *corev1.ConfigMap {
	t.Helper()
	var cm *corev1.ConfigMap
	testcluster.Eventually(t, func() error {
		all := copiesOf(t, tool.UID)
		if len(all) != 1 || !strings.Contains(all[0].Data["openapi.json"], `"title":"`+title+`"`) {
			return fmt.Errorf("%d copies, and not one with the title %q", len(all), title)
		}
		cm = &all[0]
		return nil
	})
	return cm
}

// stays checks for half a second that a Tool has this one copy, unchanged. The loop deletes after it wrote the status, so one look is too early.
func stays(t *testing.T, tool types.UID, want *corev1.ConfigMap) {
	t.Helper()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if all := copiesOf(t, tool); len(all) != 1 || all[0].UID != want.UID {
			t.Fatalf("%d copies, and not only %s as it was", len(all), want.Name)
		}
	}
}

func noCopy(t *testing.T, tool types.UID) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if all := copiesOf(t, tool); len(all) > 0 {
			return fmt.Errorf("%d copies are left", len(all))
		}
		return nil
	})
}

// A Tool has one copy of its document, named by what's in it, that nobody can change. It stays while the document can't be read. Another
// document replaces it. A copy that fails the controller's own check is never kept. No copy stays once the document is refused, or its
// address changes and can't be read.
//
// Rule: docs/CONTROLLER.md#keeping-the-copy
func TestACopyIsKept(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "copies-kept")
	r := startReader(t)
	both := readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}}
	r.says(both)
	r.gives("one", false)
	cluster.Start(t, nil, loops.Tool)
	tool := newTool("copies-kept", "orders", "http://orders.copies-kept.svc:8080/openapi.json")
	put(t, cluster.Git, tool)
	becomes(t, tool, "OperationsFound", "True", "OperationsFound")

	first := oneCopy(t, tool, "one")
	sum := sha256.Sum256([]byte(first.Data["openapi.json"]))
	if want := "openapi-" + string(tool.UID) + "-" + hex.EncodeToString(sum[:]); first.Name != want {
		t.Errorf("it's called %s, and not %s", first.Name, want)
	}
	if first.Immutable == nil || !*first.Immutable || len(first.Data) != 1 || first.Annotations["loopstrata.org/tool"] != "copies-kept/orders" {
		t.Errorf("%+v", first)
	}

	t.Run("the same document again: the same ConfigMap", func(t *testing.T) {
		asked := len(r.questions())
		wakeThroughOrg(t, "copies-kept")
		testcluster.Eventually(t, func() error {
			if len(r.questions()) == asked {
				return fmt.Errorf("it doesn't ask again")
			}
			return nil
		})
		stays(t, tool.UID, first)
	})

	// Each deploy at a gateway changes the Platform's status. That must not open every Tool's document again.
	t.Run("the Platform's status changes: nobody opens the document", func(t *testing.T) {
		asked, p := len(r.questions()), &v1alpha1.Platform{}
		for _, reason := range []string{"Deploying", "GatewaysDeployed", "Deploying"} {
			if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: "default"}, p); err != nil {
				t.Fatal(err)
			}
			p.Status.Conditions = []status.Condition{{Type: "GatewaysDeployed", Status: status.Unknown, Reason: reason, ObservedGeneration: p.Generation,
				LastTransitionTime: time.Now().UTC().Format(time.RFC3339)}}
			writeStatus(t, p)
			time.Sleep(500 * time.Millisecond)
		}
		if n := len(r.questions()); n != asked {
			t.Errorf("it asked %d more times", n-asked)
		}
	})

	t.Run("it can't be read: the copy stays", func(t *testing.T) {
		r.says(readerpkg.Answer{Unread: true})
		wakeThroughOrg(t, "copies-kept")
		becomes(t, tool, "OperationsFound", "False", "NoAnswer")
		stays(t, tool.UID, first)
	})

	t.Run("a copy that fails the controller's check isn't kept", func(t *testing.T) {
		r.says(both)
		r.gives("forged", true)
		wakeThroughOrg(t, "copies-kept")
		testcluster.Eventually(t, func() error {
			if message := becomes(t, tool, "OperationsFound", "False", "NoAnswer"); !strings.Contains(message, "the controller's own check") {
				return fmt.Errorf("it says %q", message)
			}
			return nil
		})
		stays(t, tool.UID, first) // the good one
	})

	t.Run("another document replaces it", func(t *testing.T) {
		r.gives("two", false)
		lookAgainAt(t, tool)
		becomes(t, tool, "OperationsFound", "True", "OperationsFound")
		if second := oneCopy(t, tool, "two"); second.Name == first.Name {
			t.Error("it has the same name")
		}
	})

	t.Run("the largest copy fits", func(t *testing.T) {
		r.gives(strings.Repeat("a", 982_600), false) // with the rest, a little less than 960 KiB
		lookAgainAt(t, tool)
		becomes(t, tool, "OperationsFound", "True", "OperationsFound")
		testcluster.Eventually(t, func() error {
			if all := copiesOf(t, tool.UID); len(all) != 1 || len(all[0].Data["openapi.json"]) < 982_600 {
				return fmt.Errorf("%d copies, and not one large one", len(all))
			}
			return nil
		})
	})

	t.Run("an operation is missing: the copy has the others", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order"}})
		r.gives("three", false)
		lookAgainAt(t, tool)
		becomes(t, tool, "OperationsFound", "False", "NotFound")
		if text := oneCopy(t, tool, "three").Data["openapi.json"]; !strings.Contains(text, "get_order") || strings.Contains(text, "refunds.issue") {
			t.Errorf("it has %s", text)
		}
	})

	t.Run("somebody deletes it: it's made again", func(t *testing.T) {
		if err := cluster.Admin.Delete(t.Context(), oneCopy(t, tool, "three")); err != nil {
			t.Fatal(err)
		}
		wakeThroughOrg(t, "copies-kept")
		oneCopy(t, tool, "three")
	})

	t.Run("one under its name with other data: it's made again", func(t *testing.T) {
		cm := oneCopy(t, tool, "three")
		if err := cluster.Admin.Delete(t.Context(), cm.DeepCopy()); err != nil {
			t.Fatal(err)
		}
		put(t, cluster.Admin, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: cm.Name, Namespace: cm.Namespace, Labels: cm.Labels}, Data: map[string]string{"openapi.json": "{}"}})
		wakeThroughOrg(t, "copies-kept")
		if again := oneCopy(t, tool, "three"); again.Immutable == nil || !*again.Immutable {
			t.Error("it can be changed")
		}
	})

	for _, c := range []struct {
		name, reason string
		answer       readerpkg.Answer
	}{
		{"the document is refused", "UnsafeDocument", readerpkg.Answer{Refused: "document", Why: "path"}},
		{"a server is refused", "HostNotAllowed", readerpkg.Answer{Refused: "server", Why: "private"}},
		{"it has none of the operations", "NotFound", readerpkg.Answer{}},
	} {
		t.Run(c.name+": no copy stays", func(t *testing.T) {
			r.says(both)
			r.gives("before", false)
			lookAgainAt(t, tool)
			oneCopy(t, tool, "before")
			r.says(c.answer)
			lookAgainAt(t, tool)
			becomes(t, tool, "OperationsFound", "False", c.reason)
			noCopy(t, tool.UID)
		})
	}

	t.Run("the address changes and can't be read: no copy stays", func(t *testing.T) {
		r.says(both)
		lookAgainAt(t, tool)
		oneCopy(t, tool, "before")
		r.says(readerpkg.Answer{Unread: true})
		edit(t, tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Backend.OpenAPI.URL = "http://other.copies-kept.svc:8080/openapi.json"
		})
		becomes(t, tool, "OperationsFound", "False", "NoAnswer")
		noCopy(t, tool.UID)
	})

	t.Run("the backend is another kind: no copy stays", func(t *testing.T) {
		r.says(both)
		lookAgainAt(t, tool)
		oneCopy(t, tool, "before")
		edit(t, tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Backend = v1alpha1.ToolBackend{MCP: &v1alpha1.ToolBackendMCP{URL: "https://mcp.example.net/mcp"}}
		})
		becomes(t, tool, "OperationsFound", "True", "OperationsFound")
		noCopy(t, tool.UID)
	})
}

// Two Tools with the same document have a copy each. When one goes, only its own goes, and what has another mark or none stays.
//
// Rule: docs/CONTROLLER.md#keeping-the-copy
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestTheCopiesOfAToolThatIsGone(t *testing.T) {
	loops.QuickGateways(t, 0)
	acme(t, nil)
	toolOrg(t, "copies-gone")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("shared", false)
	cluster.Start(t, nil, loops.Tool)
	address := "http://orders.copies-gone.svc:8080/openapi.json"
	goes, stays := newTool("copies-gone", "goes", address), newTool("copies-gone", "stays", address)
	put(t, cluster.Git, goes)
	put(t, cluster.Git, stays)
	old, kept := oneCopy(t, goes, "shared"), oneCopy(t, stays, "shared")

	// These look like copies, and aren't surely ours. One has no mark, and one a mark that isn't in its name.
	var others []*corev1.ConfigMap
	for name, labels := range map[string]map[string]string{
		"openapi-no-mark":      {documentLabel: "openapi-1"},
		"openapi-another-mark": {documentLabel: "openapi-1", engine.OwnerLabel: "0000"},
	} {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace, Labels: labels}}
		put(t, cluster.Admin, cm)
		others = append(others, cm)
	}

	first := goes.UID
	if err := cluster.Git.Delete(t.Context(), goes); err != nil {
		t.Fatal(err)
	}
	noCopy(t, first)
	testcluster.Eventually(t, func() error { return isGone(goes) })

	// Made again under its name, it's another Tool.
	again := newTool("copies-gone", "goes", address)
	put(t, cluster.Git, again)
	if cm := oneCopy(t, again, "shared"); again.UID == first || cm.Name == old.Name {
		t.Errorf("it has the first one's copy %s", cm.Name)
	}
	if now := oneCopy(t, stays, "shared"); now.UID != kept.UID {
		t.Error("the other Tool's copy was made again")
	}
	for _, cm := range others {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(cm), cm); err != nil {
			t.Errorf("%s: %v", cm.Name, err)
		}
	}
}

// A ConfigMap under a copy's name without the Tool's mark is neither used nor changed, and the Tool says so.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestACopyWithAnotherMark(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "copies-mark")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	cluster.Start(t, nil, loops.Tool)
	tool := newTool("copies-mark", "orders", "http://orders.copies-mark.svc:8080/openapi.json")
	put(t, cluster.Git, tool)
	cm := oneCopy(t, tool, "")
	if err := cluster.Admin.Delete(t.Context(), cm.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	theirs := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: cm.Name, Namespace: cm.Namespace, Labels: map[string]string{engine.OwnerLabel: "0000", documentLabel: "openapi-1"}}, Data: cm.Data}
	put(t, cluster.Admin, theirs)
	wakeThroughOrg(t, "copies-mark")
	becomes(t, tool, "OperationsFound", "False", "NotOurs")
	foundIs(t, tool)
	time.Sleep(500 * time.Millisecond) // the loop deletes after it wrote the status
	now := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(theirs), now); err != nil || now.ResourceVersion != theirs.ResourceVersion {
		t.Errorf("it was changed: %v", err)
	}
}

// The copy is there before the status says what was found. Here no copy can be written, so the status says nothing new.
//
// Rule: docs/CONTROLLER.md#keeping-the-copy
func TestTheCopyComesBeforeTheStatus(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "copies-first")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	var refuse atomic.Bool
	refuse.Store(true)
	var tried atomic.Int32
	c := via(func(q *http.Request, next http.RoundTripper) (*http.Response, error) {
		if q.Method == http.MethodPost && strings.HasSuffix(q.URL.Path, "/configmaps") && refuse.Load() {
			tried.Add(1)
			return nil, fmt.Errorf("the API server is away")
		}
		return next.RoundTrip(q)
	})
	c.Start(t, nil, loops.Tool)
	tool := newTool("copies-first", "orders", "http://orders.copies-first.svc:8080/openapi.json")
	put(t, cluster.Git, tool)
	testcluster.Eventually(t, func() error {
		if tried.Load() < 2 {
			return fmt.Errorf("it doesn't try")
		}
		return nil
	})
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(tool), tool); err != nil || len(tool.Status.Found) > 0 {
		t.Errorf("without a copy, it found %v (%v)", tool.Status.Found, err)
	}
	refuse.Store(false)
	becomes(t, tool, "OperationsFound", "True", "OperationsFound")
	if oneCopy(t, tool, ""); !slices.Equal(tool.Status.Found, []string{"get_order", "issue_refund"}) {
		t.Errorf("it found %v", tool.Status.Found)
	}
}

// The controller is killed after each single write, while a first copy is kept and while another replaces it. The next one goes on, and in the
// end the Tool has one copy: that of the last document.
func TestTheToolLoopCanBeKilledAnywhere(t *testing.T) {
	acme(t, nil)
	toolOrg(t, "copies-crash")
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	n, unhurt := 1, false
	for ; n < 20 && !unhurt; n++ {
		t.Run(fmt.Sprintf("after-%d", n), func(t *testing.T) {
			tool := newTool("copies-crash", fmt.Sprintf("orders-%d", n), "http://orders.copies-crash.svc:8080/openapi.json")
			t.Cleanup(func() { // after the Tool is gone, so that the next run doesn't begin with its copies
				if err := cluster.Admin.DeleteAllOf(context.Background(), &corev1.ConfigMap{}, client.InNamespace(testcluster.Namespace), client.MatchingLabels{engine.OwnerLabel: string(tool.UID)}); err != nil {
					t.Error(err)
				}
			})
			put(t, cluster.Git, tool)
			f := newFuse(n)
			done := func(title string) error {
				if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(tool), tool); err != nil {
					return err
				}
				all := copiesOf(t, tool.UID)
				if len(all) != 1 || !strings.Contains(all[0].Data["openapi.json"], `"title":"`+title+`"`) || len(tool.Status.Found) != 2 {
					return fmt.Errorf("%d copies, and found %v", len(all), tool.Status.Found)
				}
				return nil
			}
			t.Run("first", func(t *testing.T) {
				r.gives("one", false)
				via(f.through).Start(t, nil, loops.Tool)
				for _, title := range []string{"one", "two"} {
					if title == "two" {
						r.gives(title, false)
						lookAgainAt(t, tool)
					}
					testcluster.Eventually(t, func() error {
						if f.isBurnt() {
							return nil
						}
						return done(title)
					})
				}
				unhurt = !f.isBurnt()
			})
			r.gives("two", false)
			t.Run("next", func(t *testing.T) {
				cluster.Start(t, nil, loops.Tool)
				testcluster.Eventually(t, func() error { return done("two") })
			})
		})
	}
	if n < 5 { // it writes a copy, a status, the next copy, another status, and deletes the first copy
		t.Errorf("only %d runs", n-1)
	}
}

// liveDocument is the Tool `orders` of an Org in the configuration that the gateway uses, and its document.
func liveDocument(g *gate, org string) (drivers.Tool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	in := g.rendered[g.has["tools"]]
	for _, o := range in.Orgs {
		for _, tl := range o.Tools {
			if o.Org.Name == org && tl.Name == "orders" && tl.API != nil {
				return tl, string(in.Documents[tl.API.Hash])
			}
		}
	}
	return drivers.Tool{}, ""
}

// A gateway's driver gets the checked document, and the calls that were approved. While a gateway may use an earlier copy, it stays, and counts
// for nothing else.
//
// Rule: docs/CONTROLLER.md#keeping-the-copy
func TestADocumentAtTheGateway(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("one", false)
	g := newGate()
	w := policyWorld(t, "ap-docs", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	oneCopy(t, w.tool, "one")
	p := newPolicy(t, w, granting(getOnly))
	isPublished(t, p)
	becomes(t, w.tool, "Published", "True", "Published")

	// uses waits until the gateway has the document with this title, and get_order with this method.
	uses := func(t *testing.T, title, method string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			tl, document := liveDocument(g, "ap-docs")
			if !strings.Contains(document, `"title":"`+title+`"`) || tl.API.Calls["get_order"] != (drivers.Call{Method: method, Path: "/get_order"}) {
				return fmt.Errorf("the gateway has %+v, and the document %q", tl.API, document)
			}
			return nil
		})
	}
	// has waits until the Tool has these copies: the title of each, and whether it's the present one.
	has := func(t *testing.T, want map[string]bool) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			got := map[string]bool{}
			for _, c := range copiesOf(t, w.tool.UID) {
				var d struct{ Info struct{ Title string } }
				if err := json.Unmarshal([]byte(c.Data["openapi.json"]), &d); err != nil {
					return err
				}
				got[d.Info.Title] = c.Annotations[presentAnnotation] != ""
			}
			if !maps.Equal(got, want) {
				return fmt.Errorf("the copies are %v, and not %v", got, want)
			}
			return nil
		})
	}
	lag := func(is bool) { g.set(func(g *gate) { g.lag = is }) }

	uses(t, "one", "GET")
	tl, _ := liveDocument(g, "ap-docs")
	if tl.API.Server != theServer || len(tl.API.Calls) != 2 {
		t.Errorf("the driver got %+v", tl.API)
	}
	live := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "live-ap-docs--gw"}, live); err != nil {
		t.Fatal(err)
	}
	if text := live.Data["record"]; !strings.Contains(text, tl.API.Hash) || strings.Contains(text, "openapi.json\":") || strings.Contains(text, `"title"`) {
		t.Errorf("the record has the document, or not its hash: %s", text)
	}

	t.Run("another document: the old copy stays while the gateway has it", func(t *testing.T) {
		lag(true)
		r.gives("two", false)
		wakeThroughOrg(t, "ap-docs")
		has(t, map[string]bool{"one": false, "two": true})
		looksAgain(t, g, 10)
		uses(t, "one", "GET")
		wakeThroughOrg(t, "ap-docs") // the document is read again, and the old copy still stays
		looksAgain(t, g, 10)
		has(t, map[string]bool{"one": false, "two": true})
		// The document is again as it was before, and then it isn't. The copy that's there already counts again.
		r.gives("one", false)
		wakeThroughOrg(t, "ap-docs")
		has(t, map[string]bool{"one": true, "two": false})
		r.gives("two", false)
		wakeThroughOrg(t, "ap-docs")
		has(t, map[string]bool{"one": false, "two": true})
		lag(false)
		uses(t, "two", "GET")
		becomes(t, w.tool, "Published", "True", "Published")
		wakeThroughOrg(t, "ap-docs")
		has(t, map[string]bool{"two": true})
	})

	t.Run("another call: nobody gets it until it's approved, and then it goes live", func(t *testing.T) {
		lag(true)
		r.gives("three", false)
		r.calls("delete")
		wakeThroughOrg(t, "ap-docs")
		has(t, map[string]bool{"two": false, "three": true})
		becomes(t, w.tool, "Published", "False", "NotApproved")
		// The first copy is still there. The approval is of the present one.
		spec := granting(getOnly)
		spec.Roles["orders.get_order"] = []string{"customer", "clerk"}
		changePolicy(t, p, spec)
		becomes(t, p, "Enforceable", "True", "Enforceable")
		has(t, map[string]bool{"two": false, "three": true})
		lag(false)
		uses(t, "three", "DELETE")
		isPublished(t, p)
		liveIs(t, g, map[string][]string{"ap-docs": {"helper:orders.get_order"}})
	})

	t.Run("somebody deletes the copy: only that Tool goes, until it's read again", func(t *testing.T) {
		asked := len(r.questions())
		dropsCopies(t, w.tool)
		liveIs(t, g, map[string][]string{"ap-docs": {"helper:"}})
		gatewaysAre(t, "True", "GatewaysDeployed")
		if n := len(r.questions()); n != asked { // else the copy could be back before the gateway sees that it's gone
			t.Errorf("the document was read %d more times, and nothing in a spec changed", n-asked)
		}
		wakeThroughOrg(t, "ap-docs")
		uses(t, "three", "DELETE")
		liveIs(t, g, map[string][]string{"ap-docs": {"helper:orders.get_order"}})
	})

	t.Run("the document is refused: its copy counts no more, and goes when no gateway has it", func(t *testing.T) {
		wakeThroughOrg(t, "ap-docs")
		has(t, map[string]bool{"three": true})
		lag(true)
		r.says(readerpkg.Answer{Refused: "document", Why: "path"})
		wakeThroughOrg(t, "ap-docs")
		becomes(t, w.tool, "OperationsFound", "False", "UnsafeDocument")
		has(t, map[string]bool{"three": false})
		lag(false)
		liveIs(t, g, map[string][]string{"ap-docs": {"helper:"}})
		gatewaysAre(t, "True", "GatewaysDeployed")
		wakeThroughOrg(t, "ap-docs")
		noCopy(t, w.tool.UID)
	})

	t.Run("a person lets a deleted Tool go: its copy goes when no gateway has it", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
		wakeThroughOrg(t, "ap-docs")
		uses(t, "three", "DELETE")
		becomes(t, w.tool, "Published", "True", "Published")
		lag(true)
		if err := cluster.Git.Delete(t.Context(), w.tool); err != nil {
			t.Fatal(err)
		}
		becomes(t, w.tool, "OperationsFound", "Unknown", "Deleting")
		has(t, map[string]bool{"three": true})
		if err := letGo(w.tool); err != nil {
			t.Fatal(err)
		}
		has(t, map[string]bool{"three": false})
		lag(false)
		liveIs(t, g, map[string][]string{"ap-docs": {"helper:"}})
		gatewaysAre(t, "True", "GatewaysDeployed")
		put(t, cluster.Git, newTool("ap-docs", "another", "https://another.example.net/openapi.json")) // it wakes the loop
		noCopy(t, w.tool.UID)
	})
}

// One Org's Tool doesn't go live. Then the other Org's changes and removals still do. Nobody reaches the Tool, also not as it was before, and
// neither it nor its policy is Published.
//
// Rule: docs/CONTROLLER.md#a-tool-that-doesnt-go-live
func TestAToolThatDoesNotGoLive(t *testing.T) {
	loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Hour, time.Hour) // nothing is sent again meanwhile: TestAToolThatIsDownIsDeployedAgain
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("one", false)
	g := newGate()
	bad, good := policyWorld(t, "ap-down", nil), policyWorld(t, "ap-up", nil)
	// The other Org's Tool has a document of its own, which stays as it is.
	r.steady = "steady.example.net"
	edit(t, good.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://steady.example.net/openapi.json" })
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	oneCopy(t, bad.tool, "one")
	oneCopy(t, good.tool, "one")
	badPolicy, goodPolicy := newPolicy(t, bad, granting(getOnly)), newPolicy(t, good, granting(getOnly))
	isPublished(t, badPolicy)
	isPublished(t, goodPolicy)
	becomes(t, bad.tool, "Published", "True", "Published")

	const what, get, all = "Tool ap-down/orders", "helper:orders.get_order", "helper:orders.get_order,orders.issue_refund"
	fails := func(is bool) {
		g.set(func(g *gate) {
			if delete(g.fails, what); is {
				g.fails[what] = "UnsafeDocument"
			}
		})
	}
	// isDown waits until the Tool, its policy and its record say that it isn't live.
	isDown := func(t *testing.T) {
		t.Helper()
		if m := becomes(t, bad.tool, "Published", "False", "UnsafeDocument"); !strings.Contains(m, "doesn't go live") {
			t.Error(m)
		}
		if m := becomes(t, badPolicy, "Published", "False", "UnsafeDocument"); !strings.Contains(m, what+" (UnsafeDocument)") {
			t.Error(m)
		}
		gatewaysSay(t, "True", "GatewaysDeployed", "1 of the Orgs' Tools and Models don't go live")
		record, _ := recordOf(t, "live-ap-down--gw")
		text := fmt.Sprint(record)
		if down := fmt.Sprint(field(record, "parts", "tools", "live", "down")); down != "[map[reason:UnsafeDocument what:"+what+"]]" {
			t.Errorf("the record says %s", down)
		}
		if strings.Contains(text, "own words") || strings.Contains(text, "openapi:3") || strings.Contains(text, "title") {
			t.Errorf("the record has the driver's words or the document: %s", text)
		}
	}
	holdsNothingBack := func(t *testing.T) {
		t.Helper()
		changePolicy(t, goodPolicy, granting(both))
		liveIs(t, g, map[string][]string{"ap-down": {"helper:"}, "ap-up": {all}})
		isPublished(t, goodPolicy)
		changePolicy(t, goodPolicy, granting(getOnly))
		liveIs(t, g, map[string][]string{"ap-down": {"helper:"}, "ap-up": {get}})
		isPublished(t, goodPolicy)
	}

	t.Run("while its earlier document answers, the deploy isn't live", func(t *testing.T) {
		before, _ := g.served("ap-down")
		g.set(func(g *gate) { g.fails[what], g.clings = "UnsafeDocument", true })
		r.gives("two", false) // with the same calls. For another call, a deploy without the Tool would have to be live first
		wakeThroughOrg(t, "ap-down")
		testcluster.Eventually(t, func() error {
			if _, document := liveDocument(g, "ap-down"); !strings.Contains(document, `"title":"two"`) {
				return fmt.Errorf("the configuration has the document %q", document)
			}
			return nil
		})
		looksAgain(t, g, 10)
		if tl, is := g.served("ap-down"); !is || tl.API.Hash != before.API.Hash {
			t.Fatalf("the test is wrong: %+v answers", tl.API)
		}
		gatewaysAre(t, "Unknown", "Deploying")
		becomes(t, bad.tool, "Published", "Unknown", "Deploying")
		record, _ := recordOf(t, "live--gw")
		if field(record, "parts", "tools", "deploying") == nil {
			t.Errorf("the deploy is taken as live: %v", record)
		}
	})

	t.Run("once nobody reaches it, the rest is live", func(t *testing.T) {
		g.set(func(g *gate) { g.clings = false })
		liveIs(t, g, map[string][]string{"ap-down": {"helper:"}, "ap-up": {get}})
		isDown(t)
		if tl, is := g.served("ap-down"); is {
			t.Errorf("%+v still answers", tl.API)
		}
		wakeThroughOrg(t, "ap-down")
		oneCopy(t, bad.tool, "two") // no gateway has the earlier document any more
		holdsNothingBack(t)
		isDown(t)
	})

	t.Run("it goes live later, without another deploy", func(t *testing.T) {
		n := g.deployed("tools")
		fails(false)
		becomes(t, bad.tool, "Published", "True", "Published")
		isPublished(t, badPolicy)
		liveIs(t, g, map[string][]string{"ap-down": {get}, "ap-up": {get}})
		record, _ := recordOf(t, "live-ap-down--gw")
		if down := field(record, "parts", "tools", "live", "down"); down != nil {
			t.Errorf("the record still says %v", down)
		}
		if now := g.deployed("tools"); now != n {
			t.Errorf("%d deploys more", now-n)
		}
	})

	t.Run("it stops while nothing is deployed", func(t *testing.T) {
		fails(true)
		isDown(t)
		holdsNothingBack(t)
		fails(false)
		isPublished(t, badPolicy)
	})

	t.Run("something that isn't in the deploy can't be named", func(t *testing.T) {
		for _, name := range []string{"Tool ap-down/gone", "Org ap-down", "Agent ap-down/helper"} {
			g.set(func(g *gate) { g.names = []drivers.Left{{What: name, Reason: "NotLive"}} })
			gatewaysSay(t, "Unknown", "NoAnswer", name) // what's live already isn't seen as live
			changePolicy(t, goodPolicy, granting(both))
			gatewaysSay(t, "Unknown", "Deploying", name)
			looksAgain(t, g, 5)
			record, _ := recordOf(t, "live--gw")
			if field(record, "parts", "tools", "deploying") == nil {
				t.Errorf("%s: the deploy is taken as live: %v", name, record)
			}
			g.set(func(g *gate) { g.names = nil })
			isPublished(t, goodPolicy)
			changePolicy(t, goodPolicy, granting(getOnly))
			isPublished(t, goodPolicy)
			gatewaysAre(t, "True", "GatewaysDeployed")
		}
	})
}

// While a Tool isn't live, the same configuration is sent again, later and later. Nobody else notices: no record changes, and what's Published stays so.
//
// Rule: docs/CONTROLLER.md#a-tool-that-doesnt-go-live
func TestAToolThatIsDownIsDeployedAgain(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Minute, 4*time.Minute)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("one", false)
	g := newGate()
	bad, good := policyWorld(t, "ap-mended", nil), policyWorld(t, "ap-calm", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	oneCopy(t, bad.tool, "one")
	oneCopy(t, good.tool, "one")
	badPolicy, goodPolicy := newPolicy(t, bad, granting(getOnly)), newPolicy(t, good, granting(getOnly))
	isPublished(t, badPolicy)
	isPublished(t, goodPolicy)
	gatewaysAre(t, "True", "GatewaysDeployed")

	n := g.deployed("tools")
	// is waits until this many were sent again, and sees that no more follow.
	is := func(t *testing.T, more int) {
		t.Helper()
		deploysAre(t, g, n+more)
		looksAgain(t, g, 5)
		deploysAre(t, g, n+more)
	}
	fails := func(names ...string) {
		g.set(func(g *gate) {
			g.fails = map[string]string{}
			for _, name := range names {
				g.fails["Tool "+name+"/orders"] = "NotLive"
			}
		})
	}
	before, _ := recordOf(t, "live--gw")
	fails("ap-mended")
	becomes(t, badPolicy, "Published", "False", "NotLive")
	is(t, 0)
	for i, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 4 * time.Minute} {
		forward(wait - 10*time.Second)
		is(t, i)
		forward(11 * time.Second)
		is(t, i+1)
	}
	if after, _ := recordOf(t, "live--gw"); fmt.Sprint(before) != fmt.Sprint(after) {
		t.Errorf("the gateway's record changed: %v and %v", before, after)
	}
	gatewaysSay(t, "True", "GatewaysDeployed", "1 of the Orgs' Tools and Models don't go live")
	isPublished(t, goodPolicy)

	// Another Tool fails too. It doesn't wait as long as the first does by now.
	fails("ap-mended", "ap-calm")
	becomes(t, goodPolicy, "Published", "False", "NotLive")
	is(t, 4) // the loop has the time of the next try only after the record that Published comes from
	forward(61 * time.Second)
	is(t, 5)

	// The gateway doesn't take it. What's live stays as it is, and the next try comes.
	g.set(func(g *gate) { g.refuseAll = true })
	forward(121 * time.Second)
	eventually(t, func() bool { return len(g.refusedIn("tools")) == 1 }, "it isn't sent again")
	looksAgain(t, g, 5)
	gatewaysSay(t, "True", "GatewaysDeployed", "2 of the Orgs' Tools and Models don't go live")
	g.set(func(g *gate) { g.refuseAll = false })
	forward(4*time.Minute + time.Second)
	is(t, 6)

	fails()
	isPublished(t, badPolicy)
	isPublished(t, goodPolicy)
	forward(time.Hour)
	is(t, 6)

	// It fails again: the waits start again.
	fails("ap-mended")
	becomes(t, badPolicy, "Published", "False", "NotLive")
	is(t, 6)
	forward(61 * time.Second)
	is(t, 7)
}

// The issuer of one Org gives no keys, so the gateway refuses each of its tokens. The Org's policy isn't Published, and says why. The other Org's changes
// and removals still go live. Once the keys are there, the policy is Published without another deploy.
//
// Rule: docs/CONTROLLER.md#a-tool-that-doesnt-go-live
func TestAModelOfAnOrgWithoutKeysDoesNotGoLive(t *testing.T) {
	loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Hour, time.Hour)
	m := modelPlatform(t)
	g := newGate()
	g.keyless = "ap-nokeys"
	bad, good := policyWorld(t, "ap-nokeys", nil), policyWorld(t, "ap-keys", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	uses := func(agents ...string) v1alpha1.AccessPolicySpec {
		s := v1alpha1.AccessPolicySpec{Agents: map[string]v1alpha1.AgentGrant{}}
		for _, a := range agents {
			s.Agents[a] = v1alpha1.AgentGrant{Models: []string{m.Name}}
		}
		return s
	}
	badPolicy, goodPolicy := newPolicy(t, bad, uses("helper")), newPolicy(t, good, uses("helper"))
	const what = "Model ap-nokeys/gw-model"
	isDown := func() {
		t.Helper()
		if m := becomes(t, badPolicy, "Published", "False", "KeysMissing"); !strings.Contains(m, what+" (KeysMissing)") {
			t.Error(m)
		}
		gatewaysSay(t, "True", "GatewaysDeployed", "1 of the Orgs' Tools and Models don't go live")
		record, _ := recordOf(t, "live-ap-nokeys--gw")
		if down := fmt.Sprint(field(record, "parts", "models", "live", "down")); down != "[map[reason:KeysMissing what:"+what+"]]" {
			t.Errorf("the record says %s", down)
		}
	}
	isDown()
	isPublished(t, goodPolicy)
	for _, agents := range [][]string{{"helper", "rogue"}, {"rogue"}} { // a right more, and one that's taken away
		changePolicy(t, goodPolicy, uses(agents...))
		isPublished(t, goodPolicy)
		r, _ := g.rulesOf("models", good.org.Name)
		var have []string
		for _, a := range r.Agents {
			if len(a.Models) > 0 {
				have = append(have, a.Name)
			}
		}
		if slices.Sort(have); !slices.Equal(have, agents) {
			t.Errorf("the other Org's agents with the Model are %v, and not %v", have, agents)
		}
	}
	isDown()
	n := g.deployed("models")
	g.set(func(g *gate) { g.keyless = "" })
	isPublished(t, badPolicy)
	if now := g.deployed("models"); now != n {
		t.Errorf("%d deploys more", now-n)
	}
	record, _ := recordOf(t, "live-ap-nokeys--gw")
	if down := field(record, "parts", "models", "live", "down"); down != nil {
		t.Errorf("the record still says %v", down)
	}
}
