package view

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/follow"
	"loopstrata.org/controller/status"
)

const controllers = "loopstrata-system" // the controller's namespace

// made is a view that nobody updates, with these objects.
func made(t *testing.T, objects ...metav1.Object) *View {
	t.Helper()
	v, err := New(&rest.Config{Host: "https://api.example.net"}, controllers, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objects {
		switch o := o.(type) {
		case *v1alpha1.Org:
			v.orgs.Put(follow.KeyOf(o), 1, o)
		case *v1alpha1.Agent:
			v.agents.Put(follow.KeyOf(o), 1, o)
		case *v1alpha1.Hold:
			v.holds.Put(follow.KeyOf(o), 1, o)
		case *corev1.ConfigMap:
			v.records.Put(follow.KeyOf(o), 1, readRecord(o))
		}
	}
	v.SetBegan(time.Now(), time.Now().Round(0))
	return v
}

// look is a Look that must be possible.
func look(t *testing.T, v *View, f func(Now)) {
	t.Helper()
	if err := v.Look(func(n Now) error { f(n); return nil }); err != nil {
		t.Fatal(err)
	}
}

func anOrg(name string, auditReady string) *v1alpha1.Org {
	o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name + "-uid")}}
	o.Status.Conditions = []status.Condition{{Type: "NamespaceReady", Status: "True"}, {Type: "AuditReady", Status: auditReady}}
	return o
}

func audited(o *v1alpha1.Org) *v1alpha1.Org {
	o.Spec.Audit = &v1alpha1.OrgAudit{Record: "calls", Retain: "720h", Readers: []string{"auditor"}}
	return o
}

// waiting is an Org where the condition that's named isn't True. The controller makes each one after it Unknown, whatever it is.
func waiting(at string) *v1alpha1.Org {
	o, is := anOrg("acme", "Unknown"), "True"
	o.Status.Conditions = nil
	for _, c := range []string{"NamespaceReady", "IdentityReady", "SandboxesReady", "TracesReady", "AuditReady", "Ready"} {
		if c == at {
			is = "False"
		}
		o.Status.Conditions = append(o.Status.Conditions, status.Condition{Type: c, Status: is})
		if c == at {
			is = "Unknown"
		}
	}
	return o
}

func anAgent(org, name string) *v1alpha1.Agent {
	return &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: org, Name: name}}
}

func aHold(org, name string, spec v1alpha1.HoldSpec) *v1alpha1.Hold {
	return &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: org, Name: name}, Spec: spec}
}

func leaving[T metav1.Object](o T) T {
	now := metav1.Now()
	o.SetDeletionTimestamp(&now)
	return o
}

func TestWhatStopsAnAgent(t *testing.T) {
	yes, no := true, false
	acme, helper := anOrg("acme", "True"), anAgent("acme", "helper")
	for what, c := range map[string]struct {
		objects []metav1.Object
		answer  string // empty if nothing stops it
		hold    string
	}{
		"nothing":                           {[]metav1.Object{acme, helper}, "", ""},
		"a Hold on it":                      {[]metav1.Object{acme, helper, aHold("acme", "h", v1alpha1.HoldSpec{Agent: "helper"})}, Held, "h"},
		"a Hold on its Org":                 {[]metav1.Object{acme, helper, aHold("acme", "h", v1alpha1.HoldSpec{Org: &yes})}, Held, "h"},
		"two Holds":                         {[]metav1.Object{acme, helper, aHold("acme", "b", v1alpha1.HoldSpec{Agent: "helper"}), aHold("acme", "a", v1alpha1.HoldSpec{Org: &yes})}, Held, "a"},
		"a Hold that's past its end":        {[]metav1.Object{acme, helper, aHold("acme", "h", v1alpha1.HoldSpec{Agent: "helper", Until: "2020-01-01T00:00:00Z"})}, Held, "h"},
		"a Hold that's being deleted":       {[]metav1.Object{acme, helper, leaving(aHold("acme", "h", v1alpha1.HoldSpec{Agent: "helper"}))}, Held, "h"},
		"a Hold on an Agent that's leaving": {[]metav1.Object{acme, leaving(anAgent("acme", "helper")), aHold("acme", "h", v1alpha1.HoldSpec{Agent: "helper"})}, Held, "h"},
		"another Agent's Hold":              {[]metav1.Object{acme, helper, aHold("acme", "h", v1alpha1.HoldSpec{Agent: "other"})}, "", ""},
		"another Org's Hold":                {[]metav1.Object{acme, helper, aHold("birch", "h", v1alpha1.HoldSpec{Org: &yes}), aHold("birch", "i", v1alpha1.HoldSpec{Agent: "helper"})}, "", ""},
		"a Loop's Hold":                     {[]metav1.Object{acme, helper, aHold("acme", "h", v1alpha1.HoldSpec{Loop: "helper", Org: &no})}, "", ""},
		"a deletion":                        {[]metav1.Object{acme, leaving(anAgent("acme", "helper"))}, NotReady, ""},
		"its Org's deletion":                {[]metav1.Object{leaving(anOrg("acme", "True")), helper}, NotReady, ""},
		"no Agent":                          {[]metav1.Object{acme, anAgent("birch", "helper")}, NotReady, ""},
		"no Org":                            {[]metav1.Object{helper}, NotReady, ""},
		"an audit that's ready":             {[]metav1.Object{audited(anOrg("acme", "True")), helper}, "", ""},
		"an audit that isn't ready":         {[]metav1.Object{audited(anOrg("acme", "False")), helper}, NotReady, ""},
		"an audit that nobody judged":       {[]metav1.Object{audited(anOrg("acme", "Unknown")), helper}, NotReady, ""},
		"an audit, and no status":           {[]metav1.Object{audited(&v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}), helper}, NotReady, ""},
		"an audit behind a trace store":     {[]metav1.Object{audited(waiting("TracesReady")), helper}, NotReady, ""},
		"a trace store that's down":         {[]metav1.Object{waiting("TracesReady"), helper}, "", ""},
		"an identity provider that's down":  {[]metav1.Object{waiting("IdentityReady"), helper}, "", ""},
		"a trace store, and a Hold":         {[]metav1.Object{waiting("TracesReady"), helper, aHold("acme", "h", v1alpha1.HoldSpec{Agent: "helper"})}, Held, "h"},
	} {
		look(t, made(t, c.objects...), func(n Now) {
			r := n.Stopped("acme", "helper")
			if r == nil {
				r = &Refusal{}
			}
			if r.Answer != c.answer || (r.Hold != nil) != (c.hold != "") || r.Hold != nil && r.Hold.Name != c.hold {
				t.Errorf("%s: %+v", what, r)
			}
		})
	}
}

// Somebody wanted to stop something, and the proxy doesn't know what. So the Hold stops the whole Org, and no other.
func TestAHoldThatCannotBeReadStopsItsOrg(t *testing.T) {
	h := readHold(&unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "h", "namespace": "acme", "uid": "u"}, "spec": map[string]any{"agent": map[string]any{"name": "new-in-v2"}}}})
	look(t, made(t, anOrg("acme", "True"), anAgent("acme", "helper"), anOrg("birch", "True"), anAgent("birch", "helper"), h), func(n Now) {
		if r := n.Stopped("acme", "helper"); r == nil || r.Answer != Held || r.Hold.UID != "u" || r.Hold.Spec.Reason == "" {
			t.Errorf("the Org isn't held: %+v", r)
		}
		if r := n.Stopped("birch", "helper"); r != nil {
			t.Errorf("another Org is stopped: %+v", r)
		}
	})
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "tests", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const root = "../../.."

// The controller writes these records, and its tests compare what it writes with the same files.
func TestTheRecordsAreRead(t *testing.T) {
	const uid = "3f9c21ab-0000-4000-8000-000000000001"
	signIn, policy := fixture(t, "signin-record.json"), fixture(t, "policy-record.json")
	acme := anOrg("acme", "True")
	acme.UID = uid
	for what, c := range map[string]struct {
		change func(string) string // of both records
		good   bool
	}{
		"as they are":           {func(s string) string { return s }, true},
		"with one more field":   {func(s string) string { return strings.Replace(s, "{", `{"later": 1,`, 1) }, true},
		"another Org's uid":     {func(s string) string { return strings.Replace(s, uid, "3f9c21ab-0000-4000-8000-000000000002", 1) }, false},
		"without a uid":         {func(s string) string { return strings.Replace(s, uid, "", 1) }, false},
		"a format of later":     {func(s string) string { return strings.Replace(s, `"format": 1`, `"format": 2`, 1) }, false},
		"without a format":      {func(s string) string { return strings.Replace(s, `"format": 1,`, "", 1) }, false},
		"cut off":               {func(s string) string { return s[:len(s)/2] }, false},
		"a field of a new type": {func(s string) string { return strings.Replace(s, `"orgUid": "`+uid+`"`, `"orgUid": ["`+uid+`"]`, 1) }, false},
		"empty":                 {func(string) string { return "" }, false},
	} {
		cm := func(name, text string) *corev1.ConfigMap {
			return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: name}, Data: map[string]string{"record": c.change(text)}}
		}
		look(t, made(t, acme, cm("signin-acme", signIn), cm("policy-acme", policy)), func(n Now) {
			s, p := n.SignIn("acme"), n.Policy("acme")
			if (s != nil) != c.good || (p != nil) != c.good {
				t.Fatalf("%s: %+v, %+v", what, s, p)
			}
			if !c.good {
				return
			}
			if s.Issuer != "https://login.example.net/realms/acme" || s.Keys == "" || !slices.Equal(s.Algorithms, []string{"RS256"}) || s.Org.From != "claims.iss" ||
				s.Org.Is != s.Issuer || s.User != "claims.sub" || s.Roles != "claims.realm_access.roles" || s.Person == "" {
				t.Errorf("%s: how to check a token is %+v", what, s)
			}
			if p.Hash == "" || p.Agents["my-agent"] != "77aa01c2-0000-4000-8000-000000000002" || !slices.Equal(p.Spec.Agents["my-agent"].Roles, []string{"support"}) {
				t.Errorf("%s: the policy is %+v", what, p)
			}
		})
	}
	// A record for an Org that isn't there gives nothing, also if neither has a uid.
	gone := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: "signin-acme"}, Data: map[string]string{"record": `{"format": 1}`}}
	look(t, made(t, gone), func(n Now) {
		if n.SignIn("acme") != nil || n.Policy("acme") != nil {
			t.Error("an Org that isn't there has a record")
		}
	})
}

func TestWhoMayUseAnAgent(t *testing.T) {
	const at = "helper-uid"
	policy := func(org, spec string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: "policy-" + org},
			Data: map[string]string{"record": `{"format": 1, "orgUid": "` + org + `-uid", "agents": {"helper": "` + at + `"}, "spec": ` + spec + `}`}}
	}
	named := policy("acme", `{"agents": {"helper": {"roles": ["support", "lead"]}}}`)
	open := policy("acme", `{"agents": {"helper": {}}}`)
	nobodys := policy("acme", `{"agents": {"helper": {}}}`)
	nobodys.Data["record"] = strings.Replace(nobodys.Data["record"], `"helper": "`+at+`"`, "", 1)
	acme := anOrg("acme", "True")
	acme.Spec.Roles = []string{"support", "customer"}
	helper, again := anAgent("acme", "helper"), anAgent("acme", "helper")
	helper.UID, again.UID = at, "another-uid"
	for what, c := range map[string]struct {
		objects []metav1.Object
		roles   []string
		answer  string
	}{
		"a role that's named":                  {[]metav1.Object{acme, helper, named}, []string{"other", "lead"}, ""},
		"a role that isn't named":              {[]metav1.Object{acme, helper, named}, []string{"customer"}, RoleMissing},
		"no role":                              {[]metav1.Object{acme, helper, named}, nil, RoleMissing},
		"a role in other letters":              {[]metav1.Object{acme, helper, named}, []string{"Support"}, RoleMissing},
		"no roles named, and one of the Org's": {[]metav1.Object{acme, helper, open}, []string{"customer"}, ""},
		"no roles named, and another":          {[]metav1.Object{acme, helper, open}, []string{"offline_access"}, RoleMissing},
		"no roles named, and none":             {[]metav1.Object{acme, helper, open}, nil, RoleMissing},
		"an empty list of roles":               {[]metav1.Object{acme, helper, policy("acme", `{"agents": {"helper": {"roles": []}}}`)}, []string{"support"}, RoleMissing},
		"no policy":                            {[]metav1.Object{acme, helper}, []string{"support"}, NotReady},
		"another Org's policy":                 {[]metav1.Object{acme, helper, anOrg("birch", "True"), policy("birch", `{"agents": {"helper": {}}}`)}, []string{"support"}, NotReady},
		"no entry for the agent":               {[]metav1.Object{acme, helper, policy("acme", `{"agents": {"other": {}}}`)}, []string{"support"}, NotGranted},
		"an Agent that was made again":         {[]metav1.Object{acme, again, open}, []string{"support"}, NotGranted},
		"no uid on either side":                {[]metav1.Object{acme, anAgent("acme", "helper"), nobodys}, []string{"support"}, NotGranted},
		"no Agent":                             {[]metav1.Object{acme, open}, []string{"support"}, NotGranted},
	} {
		look(t, made(t, c.objects...), func(n Now) {
			r := n.Denied("acme", "helper", c.roles)
			if r == nil {
				r = &Refusal{}
			}
			if r.Answer != c.answer {
				t.Errorf("%s: %q, and not %q", what, r.Answer, c.answer)
			}
		})
	}
}

func TestTheRecordsOfAllOrgs(t *testing.T) {
	record := func(org, uid string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: "signin-" + org}, Data: map[string]string{"record": `{"format": 1, "orgUid": "` + uid + `", "issuer": "` + org + `"}`}}
	}
	v := made(t, anOrg("acme", "True"), record("acme", "acme-uid"), anOrg("birch", "True"), record("birch", "an-earlier-uid"), anOrg("cedar", "True"), record("gone", "gone-uid"))
	if s, err := v.SignIns(); err != nil || len(s) != 1 || s[0].Issuer != "acme" {
		t.Errorf("the records are %+v, %v", s, err)
	}
	v.SetBegan(time.Time{}, time.Time{})
	if s, err := v.SignIns(); err != ErrOld || s != nil {
		t.Errorf("an old view has %+v, %v", s, err)
	}
}

func TestAnOldViewShowsNothing(t *testing.T) {
	v := made(t, anOrg("acme", "True"))
	asked := func() (err error, ran bool) {
		err = v.Look(func(Now) error { ran = true; return nil })
		return err, ran
	}
	if err, ran := asked(); err != nil || !ran || v.Old() {
		t.Fatalf("a new view answers %v", err)
	}
	wrong := errors.New("what f says")
	if err := v.Look(func(Now) error { return wrong }); err != wrong {
		t.Errorf("the answer is %v", err)
	}
	now := time.Now()
	long, short := now.Add(-31*time.Second), now.Add(-29*time.Second)
	for what, c := range map[string]struct {
		began, onWall time.Time
		old           bool
	}{
		"no round yet":                       {time.Time{}, time.Time{}, true},
		"31 seconds":                         {long, long.Round(0), true},
		"Go's clock stood still":             {short, long.Round(0), true},
		"the clock on the wall was set back": {long, short.Round(0), true},
		"29 seconds":                         {short, short.Round(0), false},
	} {
		v.SetBegan(c.began, c.onWall)
		if err, ran := asked(); (err == ErrOld) != c.old || ran == c.old || v.Old() != c.old {
			t.Errorf("%s: %v, and the function ran: %t", what, err, ran)
		}
	}
}

// Requests look at the same time. A change waits for them, so that nothing changes between a look and what's written after it.
func TestAChangeWaitsForALook(t *testing.T) {
	v := made(t, anOrg("acme", "True"), anAgent("acme", "helper"))
	in, out, applied := make(chan struct{}, 2), make(chan struct{}), make(chan struct{})
	ended := make(chan *Refusal, 2)
	for range 2 {
		go v.Look(func(n Now) error {
			in <- struct{}{}
			<-out
			ended <- n.Stopped("acme", "helper")
			return nil
		})
	}
	<-in
	<-in // both are in at once
	go func() {
		h := aHold("acme", "h", v1alpha1.HoldSpec{Agent: "helper"})
		v.holds.Put(follow.KeyOf(h), 2, h)
		close(applied)
	}()
	select {
	case <-applied:
		t.Fatal("the Hold was applied during a look")
	case <-time.After(100 * time.Millisecond):
	}
	close(out)
	for range 2 {
		if r := <-ended; r != nil {
			t.Errorf("the view changed during a look: %+v", r)
		}
	}
	<-applied
	look(t, v, func(n Now) {
		if n.Stopped("acme", "helper") == nil {
			t.Error("the Hold isn't applied after the look")
		}
	})
}

// The program has only the generated types from the controller, what these need, and the view that the broker uses too. docs/AGENT-PROXY.md#where-the-code-goes
func TestNothingElseOfTheControllersIsInTheProgram(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./...")
	cmd.Dir = ".."
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	may := []string{"loopstrata.org/controller/api/v1alpha1", "loopstrata.org/controller/follow", "loopstrata.org/controller/status", "loopstrata.org/controller/catalogue"}
	for name := range strings.Lines(string(b)) {
		if name = strings.TrimSpace(name); strings.HasPrefix(name, "loopstrata.org/controller") && !slices.Contains(may, name) || strings.HasPrefix(name, "sigs.k8s.io/controller-runtime") {
			t.Errorf("the program has %s", name)
		}
	}
}
