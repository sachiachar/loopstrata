package loops_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/testcluster"
)

const documentLabel = "loopstrata.org/document"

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

// putCopy keeps a copy for a Tool as its loop does. It stays after a subtest, since the next one can need it. calls has each operationId, with its method and path: `get /orders`.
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
	if err := client.IgnoreAlreadyExists(cluster.Admin.Create(t.Context(), cm)); err != nil {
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
		becomes(t, tool, "OperationsFound", "False", "NotInThisVersion")
		noCopy(t, tool.UID)
	})
}

// Two Tools with the same document have a copy each. When one goes, only its own goes, and what has another mark or none stays.
func TestTheCopiesOfAToolThatIsGone(t *testing.T) {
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
