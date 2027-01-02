package loops_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

// A Platform is Reachable when each provider answers, and its status has a state for each. What nobody judged yet isn't `True`. Each
// provider gets only its own credential, and a model service gets none.
//
// Rule: docs/CONTROLLER.md#status
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestAPlatformIsJudgedAsFarAsThisStepCan(t *testing.T) {
	p := acme(t, nil)
	n, set := acmes()
	cluster.Start(t, set, loops.Platform)

	becomes(t, p, "Reachable", "True", "Reachable")
	for _, c := range []string{"DriversFound", "ConfigValid"} {
		if got := conditionOf(p, c); got.Status != "True" {
			t.Errorf("%+v", got)
		}
	}
	// Nobody knows this yet, so it isn't True, and neither is Ready.
	for _, c := range []string{"GatewaysDeployed", "Ready"} {
		if got := conditionOf(p, c); got.Status != "Unknown" || got.Reason != "NotChecked" {
			t.Errorf("%+v", got)
		}
	}
	if len(p.Status.Providers) != len(p.Spec.Providers) {
		t.Errorf("%d providers have a state, of %d", len(p.Status.Providers), len(p.Spec.Providers))
	}
	for name, s := range p.Status.Providers {
		if s.Ready == nil || !*s.Ready || s.Message != "" {
			t.Errorf("%s: %+v", name, s)
		}
	}
	if f := p.Status.Providers["ai-gateway"].Features; !slices.Contains(f, "budgets") {
		t.Errorf("the gateway's features: %v", f)
	}

	// Each got its own credential, and a service that serves models got none.
	for host, values := range map[string]int{"auth.example.net": 1, "storage.example.net": 1, "api.models.example.net": 0, "models.internal.example.net": 0} {
		if asked, got := n.of(host); asked == 0 || (len(got) > 0) != (values > 0) {
			t.Errorf("%s was asked %d times, and got %q", host, asked, got)
		}
	}
}

// If this program doesn't have a driver, the Platform says which one. No provider then counts as ready.
func TestAProgramWithoutDriversSaysSo(t *testing.T) {
	p := acme(t, nil)
	cluster.Start(t, drivers.Set{}, loops.Platform)
	if m := becomes(t, p, "DriversFound", "False", "DriverNotFound"); !strings.Contains(m, "this program has no driver keycloak") {
		t.Error(m)
	}
	if got := conditionOf(p, "Reachable"); got.Reason != "Waiting" {
		t.Errorf("%+v", got)
	}
	if s := p.Status.Providers["login"]; s.Ready == nil || *s.Ready || s.Features != nil {
		t.Errorf("%+v", s)
	}
}

// A provider's driver must be able to do the part that it's used for. Otherwise it's refused, and the message names the part.
func TestADriverMustDoThePartItIsUsedFor(t *testing.T) {
	p := acme(t, nil)
	n, set := acmes()
	set["keycloak"] = caller{network: n, key: "client-secret"} // it has no KeepOrg
	cluster.Start(t, set, loops.Platform)
	if m := becomes(t, p, "DriversFound", "False", "WrongPart"); !strings.Contains(m, "use.identity") {
		t.Error(m)
	}
}

// Each provider that fails is named with its own reason, and the others stay ready. Only the Model that uses a bad one isn't Available.
// No status has a credential or a product's own words.
//
// Rule: docs/CONTROLLER.md#when-something-is-down
// Rule: SECURITY.md#what-counts
func TestOneBadProviderStopsOnlyWhatUsesIt(t *testing.T) {
	p := acme(t, nil)
	n, set := acmes()
	for host, how := range map[string]string{"models.internal.example.net": "slow", "ragflow.example.net": "refuses", "ai-gateway.example.net": "raw",
		"mcp-gateway.example.net": "crashes", "storage.example.net": "down"} {
		n.set(host, how)
	}
	good, bad := newModel("bad-good", "anthropic"), newModel("bad-bad", "in-house")
	put(t, cluster.Git, good)
	put(t, cluster.Git, bad)
	cluster.Start(t, set, loops.Platform, loops.Model)

	becomes(t, p, "Reachable", "False", "NoAnswer")
	for name, says := range map[string]string{"login": "", "anthropic": "", "in-house": "no answer within 10s", "knowledge-base": "doesn't take the credential",
		"ai-gateway": "doesn't say why", "mcp-gateway": "crashed", "audit-records": "nothing answers"} {
		s := p.Status.Providers[name]
		if s.Ready == nil || *s.Ready != (says == "") || !strings.Contains(s.Message, says) || says != "" && !strings.HasPrefix(s.Message, "provider "+name+": ") {
			t.Errorf("%s: %+v", name, s)
		}
	}
	becomes(t, good, "Ready", "True", "Ready")
	becomes(t, bad, "Available", "False", "NoAnswer")
	if all, err := json.Marshal([]any{p, good, bad}); err != nil || strings.Contains(string(all), password) {
		t.Errorf("a status has a credential, or a product's own words: %s, %v", all, err)
	}
}

// A provider that's down is asked again, less and less often. Nothing is written while nothing changes. When it's back, the Platform and
// its Models become ready by themselves.
//
// Rule: docs/CONTROLLER.md#when-something-is-down
func TestAProviderThatComesBackIsSeenSoon(t *testing.T) {
	p := acme(t, nil)
	n, set := acmes()
	n.set("auth.example.net", "down")
	n.set("ragflow.example.net", "loses one answer")
	m := newModel("comes-back", "in-house")
	put(t, cluster.Git, m)
	cluster.Start(t, set, loops.Platform, loops.Model)
	// Once the lost answer is made good, only the other is wrong.
	testcluster.Eventually(t, func() error {
		if message := becomes(t, p, "Reachable", "False", "NoAnswer"); strings.Contains(message, "knowledge-base") || !strings.Contains(message, "login") {
			return fmt.Errorf("%s", message)
		}
		return nil
	})

	// It's asked again, less and less often, and nothing is written while nothing changes.
	version := p.ResourceVersion
	before, _ := n.of("auth.example.net")
	time.Sleep(6 * time.Second)
	after, _ := n.of("auth.example.net")
	if after == before || after-before > 4 {
		t.Errorf("asked %d times in 6 seconds", after-before)
	}
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || p.ResourceVersion != version {
		t.Errorf("wrote a status that didn't change: %v", err)
	}

	n.set("auth.example.net", "")
	becomes(t, p, "Reachable", "True", "Reachable")
	becomes(t, m, "Ready", "True", "Ready")
}

// Only a person can change a wrong setting. So while one is there, no provider is asked more often than usual, also if another is down.
// The status still says which one is down.
func TestAWrongSettingAndAProviderThatIsDown(t *testing.T) {
	p := acme(t, func(p *v1alpha1.Platform) { onProvider("audit-records", func(p *v1alpha1.Provider) { p.URL = "" })(p) })
	n, set := acmes()
	n.set("ragflow.example.net", "down")
	cluster.Start(t, set, loops.Platform)
	becomes(t, p, "ConfigValid", "False", "UrlMissing")
	time.Sleep(time.Second)
	before, _ := n.of("auth.example.net")
	time.Sleep(5 * time.Second)
	if after, _ := n.of("auth.example.net"); after != before {
		t.Errorf("asked %d times in 5 seconds", after-before)
	}
	if s := p.Status.Providers["knowledge-base"]; s.Ready == nil || *s.Ready {
		t.Errorf("doesn't say that it's down: %+v", s)
	}
}

// Whoever can change an address must not get a credential with it.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
// Rule: SECURITY.md#what-counts
func TestACredentialGoesOnlyWhereItsSecretSays(t *testing.T) {
	p := acme(t, hosted)
	n, set := acmes()
	m := newModel("goes-where", "in-house")
	put(t, cluster.Git, m)
	cluster.Start(t, set, loops.Platform, loops.Model)
	becomes(t, p, "Reachable", "True", "Reachable")
	becomes(t, m, "Ready", "True", "Ready")

	const evil = "evil.example.com"
	for _, c := range []struct {
		what, provider string
		change         func(*v1alpha1.Provider)
		model          bool // it's the Model's provider
	}{
		{"a url", "login", func(p *v1alpha1.Provider) { p.URL = "https://" + evil }, false},
		{"a url with the right host as its user", "login", func(p *v1alpha1.Provider) { p.URL = "https://auth.example.net.evil.example.com/auth.example.net" }, false},
		{"a model service's url", "in-house", func(p *v1alpha1.Provider) { p.URL = "https://" + evil }, true},
		{"a tokenUrl", "in-house", func(p *v1alpha1.Provider) { p.Config["tokenUrl"] = "https://" + evil }, true},
		{"the model gateway's url", "ai-gateway", func(p *v1alpha1.Provider) { p.URL = "https://" + evil }, true},
	} {
		was := p.Spec.Providers[c.provider]
		was = v1alpha1.Provider{Driver: was.Driver, URL: was.URL, Credential: was.Credential, Config: copyOf(was.Config)}
		edit(t, p, onProvider(c.provider, c.change))
		if message := becomes(t, p, "ConfigValid", "False", "HostNotAllowed"); !strings.Contains(message, evil) {
			t.Errorf("%s: the message doesn't name the host: %s", c.what, message)
		}
		if c.model {
			becomes(t, m, "Available", "False", "HostNotAllowed")
		}
		edit(t, p, onProvider(c.provider, func(p *v1alpha1.Provider) { *p = was }))
		becomes(t, p, "Reachable", "True", "Reachable")
		becomes(t, m, "Ready", "True", "Ready")
	}
	for _, host := range []string{evil, "auth.example.net.evil.example.com"} {
		if asked, got := n.of(host); asked != 0 || len(got) != 0 {
			t.Errorf("%s was asked %d times, and got %d credentials", host, asked, len(got))
		}
	}
}

// The credential itself refuses too, when a driver sends it somewhere that it didn't tell of.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
// Rule: SECURITY.md#what-counts
func TestADriverCantSendACredentialElsewhere(t *testing.T) {
	p := acme(t, nil)
	n, set := acmes()
	set["ragflow"] = caller{network: n, key: "api-key", elsewhere: "https://evil.example.com"}
	cluster.Start(t, set, loops.Platform)
	becomes(t, p, "Reachable", "False", "HostNotAllowed")
	if asked, got := n.of("evil.example.com"); asked != 0 || len(got) != 0 {
		t.Errorf("asked %d times, and got %d credentials", asked, len(got))
	}
}

// The Secret of a provider is read again at each look. So a missing key or a missing host is noticed, and a Secret that's put right
// works again.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestASecretIsReadEachTime(t *testing.T) {
	p := acme(t, nil)
	_, set := acmes()
	cluster.Start(t, set, loops.Platform)
	becomes(t, p, "Reachable", "True", "Reachable")

	// Secrets aren't watched. A change of the Platform makes the loop look now, and not in a minute.
	again := func(currency string) { edit(t, p, func(p *v1alpha1.Platform) { p.Spec.Currency = currency }) }
	putSecret(t, "login", "auth.example.net", "client-id")
	again("EUR")
	if m := becomes(t, p, "ConfigValid", "False", "CredentialMissing"); !strings.Contains(m, "client-secret") {
		t.Error(m)
	}
	putSecret(t, "login", "", "client-id", "client-secret")
	again("CHF")
	becomes(t, p, "ConfigValid", "False", "HostNotAllowed")
	putSecret(t, "login", "auth.example.net", "client-id", "client-secret")
	again("USD")
	becomes(t, p, "Reachable", "True", "Reachable")
}

// Some parts come after version 1. A Platform that uses one is refused with `NotInThisVersion`, and the message names the part.
//
// Rule: docs/CONTROLLER.md#what-version-1-covers
func TestAPlatformHasOnlyThePartsOfVersion1(t *testing.T) {
	p := acme(t, nil)
	_, set := acmes()
	cluster.Start(t, set, loops.Platform)
	becomes(t, p, "Reachable", "True", "Reachable")
	for part, use := range map[string]func(*v1alpha1.PlatformUse, string){
		"code":    func(u *v1alpha1.PlatformUse, n string) { u.Code = n },
		"history": func(u *v1alpha1.PlatformUse, n string) { u.History = n },
		"memory":  func(u *v1alpha1.PlatformUse, n string) { u.Memory = n },
		"state":   func(u *v1alpha1.PlatformUse, n string) { u.State = n },
	} {
		// For most of these, the provider's driver is the wrong one too. The reason is still the one that people look for before an upgrade.
		edit(t, p, func(p *v1alpha1.Platform) { use(&p.Spec.Use, "audit-records") })
		if m := becomes(t, p, "DriversFound", "False", "NotInThisVersion"); !strings.Contains(m, "use."+part) {
			t.Error(m)
		}
		edit(t, p, func(p *v1alpha1.Platform) { use(&p.Spec.Use, "") })
		becomes(t, p, "Reachable", "True", "Reachable")
	}
}

// What the shared checks find is in the status too, and isn't said twice.
func TestWhatTheChecksFindIsSaidOnce(t *testing.T) {
	p := acme(t, func(p *v1alpha1.Platform) {
		onProvider("login", func(p *v1alpha1.Provider) { p.Config = map[string]any{"pasword": password} })(p)
		onProvider("audit-records", func(p *v1alpha1.Provider) { p.URL = "" })(p)
	})
	n, set := acmes()
	cluster.Start(t, set, loops.Platform)
	m := becomes(t, p, "ConfigValid", "False", "UrlMissing")
	if strings.Count(m, "pasword") != 1 || strings.Contains(m, password) || !strings.Contains(m, "needs a url") {
		t.Error(m)
	}
	if s := p.Status.Providers["audit-records"]; s.Ready == nil || *s.Ready || !strings.Contains(s.Message, "needs a url") {
		t.Errorf("%+v", s)
	}
	if asked, _ := n.of("auth.example.net"); asked != 0 {
		t.Error("it was asked with wrong settings")
	}
}

func copyOf(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}
