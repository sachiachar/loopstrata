package view

import (
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"

	"loopstrata.org/broker/proof"
	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/follow"
	"loopstrata.org/controller/routes"
)

// The tests of cmd/identity-broker/ try the view with an API server. These are for what they can't wait for.
func made(t *testing.T) (*View, *[]string) {
	t.Helper()
	var stopped []string
	v, err := New(&rest.Config{Host: "https://api.example.net"}, routes.Namespace, func(org, agent string) { stopped = append(stopped, org+"/"+agent) }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	v.SetBegan(time.Now(), time.Now().Round(0))
	return v, &stopped
}

func TestAnOldViewSaysNothing(t *testing.T) {
	v, _ := made(t)
	ran := false
	if err := v.Look(func(Now) { ran = true }); err != nil || !ran {
		t.Error(err)
	}
	ran = false
	then := time.Now().Add(-31 * time.Second)
	v.SetBegan(then, then.Round(0))
	if err := v.Look(func(Now) { ran = true }); err != follow.ErrOld || ran {
		t.Errorf("%v, and it ran: %t", err, ran)
	}
}

func TestAHoldThatNobodyCanReadStopsTheOrg(t *testing.T) {
	v, stopped := made(t)
	h := readHold(&unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "h", "namespace": "acme"}, "spec": "stop"}})
	v.holds.Put(follow.KeyOf(h), 1, h)
	one := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: "h", Namespace: "globex"}, Spec: v1alpha1.HoldSpec{Agent: "helper"}}
	v.holds.Put(follow.KeyOf(one), 1, one)
	v.Look(func(n Now) {
		if !n.Held("acme", "any", true) || n.Held("globex", "other", false) || !n.Held("globex", "helper", false) || n.Held("globex", "helper", true) {
			t.Error("a Hold stops too much, or too little")
		}
	})
	if !slices.Equal(*stopped, []string{"acme/", "globex/helper"}) {
		t.Errorf("it told of %v", *stopped)
	}
}

func TestASandboxOfNobody(t *testing.T) {
	v, _ := made(t)
	v.Look(func(n Now) {
		if n.Find(proof.Sandbox{Space: "acme", Name: "helper--v1"}) != nil || n.Orgs() != 0 {
			t.Error("an empty view finds an agent")
		}
	})
}

// With two Orgs of one space, neither is right, whichever the view sees first.
func TestTwoOrgsOfOneSpace(t *testing.T) {
	v, _ := made(t)
	put := func(name, org, space string) {
		text := `{"format":1,"org":"` + org + `","orgUid":"u","space":"` + space + `","issuer":"i","user":"u","agents":{"helper":{"uid":"a","audience":"b"}}}`
		u := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": name, "namespace": routes.Namespace}, "data": map[string]any{routes.Key: text}}}
		v.routes.Put(follow.KeyOf(u), 1, v.readRoutes(u))
	}
	finds := func(space string) (found bool) {
		v.Look(func(n Now) { found = n.Find(proof.Sandbox{Space: space, Name: "helper--v1"}) != nil })
		return found
	}
	put("routes-a", "a", "one")
	put("routes-b", "c", "two") // a record of another name than its Org's
	if !finds("one") || finds("two") {
		t.Error("a good record isn't used, or one with another's name is")
	}
	put("routes-d", "d", "one")
	for range 20 {
		if finds("one") {
			t.Fatal("one of two Orgs gets the sandbox")
		}
	}
}

// The program has nothing of the controller's but what both must agree about, and what reads the cluster. docs/CONTROLLER.md#where-the-code-goes
func TestNothingElseOfTheControllersIsInTheProgram(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./...")
	cmd.Dir = ".."
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	may := []string{"api/v1alpha1", "catalogue", "drivers", "follow", "routes", "status"}
	for name := range strings.Lines(string(b)) {
		name = strings.TrimSpace(name)
		if rest, ours := strings.CutPrefix(name, "loopstrata.org/controller/"); ours && !slices.Contains(may, rest) || strings.HasPrefix(name, "sigs.k8s.io/controller-runtime") || strings.HasPrefix(name, "loopstrata.org/proxy") {
			t.Errorf("the program has %s", name)
		}
	}
}
