package loops_test

import (
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

func newProfile(name string, hosts ...string) *v1alpha1.EgressProfile {
	return &v1alpha1.EgressProfile{ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1alpha1.EgressProfileSpec{Rules: []v1alpha1.EgressProfileRule{{HTTPS: &v1alpha1.Destination{Hosts: hosts}}}}}
}

// A profile may name public hosts only. The API server refuses IP addresses, names inside the cluster and metadata services. A profile
// may name a Service only if it says that it's internal.
//
// Rule: docs/CONTROLLER.md#egressprofile
func TestAProfileNamesHostsOutsideTheCluster(t *testing.T) {
	acme(t, nil)
	cluster.Start(t, nil, loops.EgressProfile)

	good := newProfile("hosts-good", "api.example.net", "*.example.net")
	put(t, cluster.Git, good)
	becomes(t, good, "Ready", "True", "Ready")
	for i, host := range []string{"10.0.0.1", "169.254.169.254", "0x7f.1", "kubernetes.default.svc.", "api.ate-system.svc.cluster.local", "localhost", "orders",
		"metadata.google.internal", "*.10"} {
		// The loop relies on the schema for this.
		if err := cluster.Git.Create(t.Context(), newProfile(fmt.Sprint("hosts-bad-", i), "api.example.net", host)); !apierrors.IsInvalid(err) {
			t.Errorf("%s: the API server doesn't refuse it: %v", host, err)
		}
	}

	// Which Services it may name depends on the Org of each Agent, and the Agent says so.
	internal := newProfile("hosts-internal", "orders.acme.svc")
	internal.Spec.Internal = new(true)
	put(t, cluster.Git, internal)
	becomes(t, internal, "Ready", "True", "Ready")
}

// Without a Platform a profile isn't Valid, and says so. It becomes Ready by itself when the Platform is there.
func TestAProfileWaitsForThePlatform(t *testing.T) {
	e := newProfile("early", "api.example.net")
	put(t, cluster.Git, e)
	cluster.Start(t, nil, loops.EgressProfile)
	becomes(t, e, "Valid", "False", "NoPlatform")
	acme(t, nil)
	becomes(t, e, "Ready", "True", "Ready")
}

// A profile's status has the number of Agents that use it, also those that get it from their Org's default. The number follows each
// change.
//
// Rule: docs/CONTROLLER.md#egressprofile
func TestAProfileCountsTheAgentsThatUseIt(t *testing.T) {
	acme(t, nil)
	e := newProfile("counted", "api.example.net")
	put(t, cluster.Git, e)
	cluster.Start(t, nil, loops.EgressProfile)
	used := func(want int64) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(e), e); err != nil {
				return err
			}
			if e.Status.UsedBy == nil || *e.Status.UsedBy != want {
				return fmt.Errorf("used by %v, not %d", e.Status.UsedBy, want)
			}
			return nil
		})
	}
	used(0)

	const org = "counts-egress"
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: org}}) // an Org's loop would make it
	o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: org}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}}
	put(t, cluster.Git, o)
	agent := func(name string, egress ...string) *v1alpha1.Agent {
		return &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org},
			Spec: v1alpha1.AgentSpec{Image: "registry.example.net/agent@sha256:" + strings.Repeat("a", 64), Egress: egress}}
	}
	one := agent("counted-one", "counted")
	put(t, cluster.Git, one)
	put(t, cluster.Git, agent("counted-none"))
	put(t, cluster.Git, agent("counted-other", "another"))
	used(1)
	edit(t, o, func(o *v1alpha1.Org) { o.Spec.DefaultEgress = []string{"counted"} }) // for Agents that name none
	used(2)
	edit(t, one, func(a *v1alpha1.Agent) { a.Spec.Egress = []string{"another"} })
	used(1)
}
