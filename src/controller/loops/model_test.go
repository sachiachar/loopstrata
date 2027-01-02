package loops_test

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/loops"
)

func newModel(name, provider string) *v1alpha1.Model {
	return &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ModelSpec{Provider: provider}}
}

// A Model is Available only if its provider is in the Platform and serves models. Otherwise it says why, and it becomes Ready once the
// provider is right.
//
// Rule: docs/CONTROLLER.md#model
func TestAModelNeedsAProviderThatServesIt(t *testing.T) {
	nobody, wrong := newModel("needs-nobody", "nobody"), newModel("needs-wrong", "login")
	put(t, cluster.Git, nobody)
	put(t, cluster.Git, wrong)
	_, set := acmes()
	cluster.Start(t, set, loops.Platform, loops.Model)
	becomes(t, nobody, "Available", "False", "NoPlatform")
	acme(t, nil)
	becomes(t, nobody, "Available", "False", "NotFound")
	becomes(t, wrong, "Available", "False", "WrongPart")
	edit(t, nobody, func(m *v1alpha1.Model) { m.Spec.Provider = "anthropic" })
	becomes(t, nobody, "Ready", "True", "Ready")
}

// A Model is `Unknown` until the Platform's loop has asked its provider, with the settings of now. An answer for the settings before
// doesn't count.
//
// Rule: docs/CONTROLLER.md#status
func TestAModelWaitsForThePlatformsLoop(t *testing.T) {
	p := acme(t, nil)
	m := newModel("waits", "in-house")
	put(t, cluster.Git, m)
	_, set := acmes()
	t.Run("alone", func(t *testing.T) {
		cluster.Start(t, set, loops.Model)
		becomes(t, m, "Available", "Unknown", "NotChecked")
	})
	t.Run("with it", func(t *testing.T) {
		cluster.Start(t, set, loops.Platform, loops.Model)
		becomes(t, m, "Ready", "True", "Ready")
	})
	// The Platform's status is about the spec before.
	t.Run("alone again", func(t *testing.T) {
		cluster.Start(t, set, loops.Model)
		edit(t, p, onProvider("in-house", func(p *v1alpha1.Provider) { p.URL = "https://models.internal.example.net/v2" }))
		becomes(t, m, "Available", "Unknown", "NotChecked")
	})
}

// An Org's own model gateway gets the credential too, so the Secret must name it.
func TestEachOrgsModelGatewayMustBeNamed(t *testing.T) {
	acme(t, func(p *v1alpha1.Platform) {
		hosted(p)
		own := p.Spec.Providers["ai-gateway"]
		own.URL = "https://birch-gateway.example.net"
		own.Credential = &v1alpha1.Secret{Name: "birch-gateway"}
		p.Spec.Providers["birch-gateway"] = own
	})
	putSecret(t, "birch-gateway", "birch-gateway.example.net", "deploy-key")
	m := newModel("own-gateway", "in-house")
	put(t, cluster.Git, m)
	_, set := acmes()
	cluster.Start(t, set, loops.Platform, loops.Model)
	becomes(t, m, "Ready", "True", "Ready")

	birch := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "birch"},
		Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}, Use: &v1alpha1.OrgUse{Models: "birch-gateway"}}}
	put(t, cluster.Git, birch)
	if message := becomes(t, m, "Available", "False", "HostNotAllowed"); strings.Contains(message, "birch") {
		t.Errorf("everyone sees a Model, and it names an Org: %s", message)
	}
	edit(t, birch, func(o *v1alpha1.Org) { o.Spec.Use = nil })
	becomes(t, m, "Ready", "True", "Ready")
	// agentgateway's driver can't sign in with OAuth, which this model service takes.
	edit(t, birch, func(o *v1alpha1.Org) { o.Spec.Use = &v1alpha1.OrgUse{Models: "gateway"} })
	becomes(t, m, "Available", "False", "CannotSignIn")
}
