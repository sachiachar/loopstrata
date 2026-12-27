package loops

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/proxies"
)

func TestTheNumberInATemplatesName(t *testing.T) {
	for name, want := range map[string]int64{"a--v1-abcdef": 1, "a--v12-abcdef-3": 12, "a--v0-abcdef": 0, "a--v-1-abcdef": 0, "a--v1": 0, "a--vx-abcdef": 0, "a-b--v1-abcdef": 0, "b--v1-abcdef": 0, "": 0} {
		if got := numberOf("a", name); got != want {
			t.Errorf("%q has the number %d, and not %d", name, got, want)
		}
	}
}

// Two names of one Service are one host. If they had two credentials, the driver would write both for each name.
func TestAServiceWithTwoNames(t *testing.T) {
	rule := func(host, secret string) *v1alpha1.EgressProfile {
		r := v1alpha1.EgressProfileRule{HTTP: &v1alpha1.Destination{Hosts: []string{host}}}
		if secret != "" {
			r.Credential = &v1alpha1.EgressProfileRuleCredential{Header: "X-Key", Secret: v1alpha1.SecretKey{Name: secret, Key: "k"}}
		}
		return &v1alpha1.EgressProfile{Spec: v1alpha1.EgressProfileSpec{Rules: []v1alpha1.EgressProfileRule{r}}}
	}
	own := []drivers.Reach{{Hosts: []string{"broker.acme.svc.cluster.local"}}}
	if got := merged(own, []*v1alpha1.EgressProfile{rule("a.acme.svc", "one"), rule("a.acme.svc.cluster.local", "two"), rule("broker.acme.svc", "")}, "acme", "x"); len(got) != 0 {
		t.Errorf("it reaches %+v", got)
	}
	want := []drivers.Reach{{Hosts: []string{"a.acme.svc"}, Ports: []int{80}, Plain: true, Add: []drivers.Added{{Header: "X-Key", Secret: &drivers.SecretKey{Namespace: "acme", Name: "one", Key: "k"}}}}}
	for _, order := range [][]*v1alpha1.EgressProfile{{rule("a.acme.svc", "one"), rule("a.acme.svc.cluster.local", "")}, {rule("a.acme.svc.cluster.local", ""), rule("a.acme.svc", "one")}} {
		if got := merged(own, order, "acme", "x"); !reflect.DeepEqual(got, want) {
			t.Errorf("it reaches %+v", got)
		}
	}
}

func TestPlacesForStarts(t *testing.T) {
	was := now
	defer func() { now = was }()
	at := time.Now()
	now = func() time.Time { return at }
	s := starts{under: map[string]time.Time{}, failed: map[string]attempt{}}
	for n := range startsAtOnce {
		if !s.begin(string(rune('a' + n))) {
			t.Fatalf("no place for start %d", n)
		}
	}
	if s.begin("z") || !s.begin("a") {
		t.Error("one more start got a place, or one that has its place didn't")
	}
	s.ended("a", errors.New("no"), false)
	if !s.begin("z") {
		t.Error("the place isn't given back")
	}
	at = at.Add(3 * longestStart)
	if !s.begin("y") {
		t.Error("the place of an Agent that's gone is lost")
	}

	var waited []time.Duration
	for range 9 {
		s.ended("b", errors.New("no"), false)
		waited = append(waited, s.last("b").next.Sub(at))
	}
	if waited[0] != startFirst || waited[1] != 2*startFirst || waited[8] != startLast {
		t.Errorf("it waited %v", waited)
	}
	if s.ended("b", nil, true); s.last("b").why != nil {
		t.Error("a start that worked leaves the old error")
	}
}

// The oldest revision can't leave the history while its sandboxes are there: nobody would know whose they are.
func TestTheOldestRevisionWaitsForItsSandboxes(t *testing.T) {
	revs := &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: new(int64(11))}}
	for n := range int64(mostHistory) {
		revs.History = append(revs.History, v1alpha1.AgentStatusRevisionsHistory{Number: new(10 - n), Since: "x"})
	}
	a := &v1alpha1.Agent{}
	a.Name, a.Status.Revisions = "a", revs
	r := &release{g: &agents{}, k: &engine.Kit{}, a: a, hash: "new", judged: engine.Judged{}, there: map[string]drivers.Sandbox{"a--v1-abcdef": {Name: "a--v1-abcdef", Template: "a--v1-abcdef"}}}
	if r.next(t.Context()); revs.Candidate != nil {
		t.Errorf("there's a candidate: %+v", revs.Candidate)
	}
	delete(r.there, "a--v1-abcdef")
	if r.next(t.Context()); revs.Candidate == nil || *revs.Candidate.Number != 12 {
		t.Errorf("the candidate is %+v", revs.Candidate)
	}
	if r.change(); len(revs.History) != mostHistory || *revs.History[0].Number != 11 || *revs.History[9].Number != 2 {
		t.Errorf("the history is %+v", revs.History)
	}
}

type says []proxies.State

func (s *says) Ask(context.Context) ([]proxies.State, error) { return *s, nil }

// The time for the longest request counts from when all replicas agree. If one goes back, requests can go to the old version again.
func TestTheLongestRequestBeginsAgain(t *testing.T) {
	was := now
	defer func() { now = was }()
	at := time.Now()
	now = func() time.Time { return at }
	to := func(template string) says {
		return says{{Replica: "one", Agents: []proxies.Agent{{UID: "u", Template: template}}}}
	}
	p := to("new")
	a := &v1alpha1.Agent{}
	a.UID = "u"
	r := &release{g: &agents{starts: starts{left: map[types.UID]leaving{}}}, k: &engine.Kit{Settings: engine.Settings{LongestRequest: time.Minute, Proxies: &p}}, a: a}
	used := func(when string, want bool) {
		t.Helper()
		if why := r.stillUsed(t.Context(), "new"); (why != "") != want {
			t.Errorf("%s, it says %q", when, why)
		}
	}
	used("at first", true)
	at = at.Add(50 * time.Second)
	p = to("old")
	used("when one goes back", true)
	at = at.Add(50 * time.Second)
	p = to("new")
	used("when they agree again", true)
	at = at.Add(50 * time.Second)
	used("50 s after that", true)
	at = at.Add(10 * time.Second)
	used("a minute after that", false)
}

// A policy that was accepted for an earlier Agent of this name grants this one nothing.
func TestProfilesOfAnEarlierAgent(t *testing.T) {
	o, a := &v1alpha1.Org{}, &v1alpha1.Agent{}
	o.Spec.DefaultEgress = []string{"usual"}
	a.Name, a.UID = "helper", "new"
	inForce := &policyRecord{Agents: map[string]types.UID{"helper": "new"}, Spec: map[string]any{"agents": map[string]any{"helper": map[string]any{"egress": []any{"more"}}}}}
	if got := profilesFor(o, a, inForce); !slices.Equal(got, []string{"usual", "more"}) {
		t.Errorf("it may have %v", got)
	}
	inForce.Agents["helper"] = "old"
	for _, r := range []*policyRecord{inForce, nil} {
		if got := profilesFor(o, a, r); !slices.Equal(got, []string{"usual"}) {
			t.Errorf("it may have %v", got)
		}
	}
}
