package loops_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testcluster"
)

// A start, a switch and a replaced sandbox each give one Event on the Agent, however often the loop runs. The controller writes them
// with its own rights, as the Org's loop binds them.
//
// Rule: docs/CONTROLLER.md#events
func TestAnAgentsEvents(t *testing.T) {
	w := started(t, "rel-events", nil)
	put(t, cluster.Admin, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "loopstrata", Namespace: "rel-events"}, RoleRef: testcluster.OrgRole,
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "controller", Namespace: testcluster.Namespace}}})
	has := func(want ...string) {
		t.Helper()
		all := func() []string {
			l := &corev1.EventList{}
			if err := cluster.Admin.List(t.Context(), l, client.InNamespace("rel-events")); err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, e := range l.Items {
				if on := e.InvolvedObject; on.Kind != "Agent" || on.Name != "helper" || on.UID != w.agent.UID || on.APIVersion != "loopstrata.org/v1alpha1" || e.LastTimestamp.IsZero() {
					t.Errorf("an Event is on %+v, at %s", on, e.LastTimestamp)
				}
				out = append(out, e.Type+" "+e.Reason+": "+e.Message)
			}
			slices.Sort(out)
			return out
		}
		slices.Sort(want)
		testcluster.Eventually(t, func() error {
			if got := all(); !slices.Equal(got, want) {
				return fmt.Errorf("the Events are\n%s\nand not\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			return nil
		})
		time.Sleep(time.Second) // many more runs, and no new Event
		if got := all(); !slices.Equal(got, want) {
			t.Errorf("later, the Events are\n%s", strings.Join(got, "\n"))
		}
	}
	w.ate.set(func() {
		w.ate.starts = func(string, string) error { return &drivers.Error{Reason: "StartFailed", Message: "it doesn't start"} }
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "RevisionReady", "False", "StartFailed", "")
	first := "Normal ReleaseStarted: version 1 starts"
	has(first) // it tries again and again
	w.ate.set(func() { w.ate.starts = nil })
	v1 := w.serves(t, 1, 1)
	serves := "Normal VersionSwitched: version 1 serves now"
	has(first, serves)

	w.ate.set(func() { w.ate.boxes["rel-events-space/"+v1].State = drivers.Crashed })
	crashed := "Warning SandboxReplaced: the sandbox " + v1 + " stopped, or its agent didn't answer, so it's replaced"
	has(first, serves, crashed)
	w.serves(t, 1, 1)

	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	w.serves(t, 2, 1)
	has(first, serves, crashed, "Normal ReleaseStarted: version 2 starts", "Normal VersionSwitched: version 2 serves now, and version 1 serves no more")
}
