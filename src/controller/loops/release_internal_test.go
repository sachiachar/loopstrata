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

// The version's number is read only from a name that the controller gives to this Agent's templates. Any other name has none.
func TestTheNumberInATemplatesName(t *testing.T) {
	for name, want := range map[string]int64{"a--v1-abcdef": 1, "a--v12-abcdef-3": 12, "a--v0-abcdef": 0, "a--v-1-abcdef": 0, "a--v1": 0, "a--vx-abcdef": 0, "a-b--v1-abcdef": 0, "b--v1-abcdef": 0, "": 0} {
		if got := numberOf("a", name); got != want {
			t.Errorf("%q has the number %d, and not %d", name, got, want)
		}
	}
}

// Two names of one Service are one host. If they had two credentials, the driver would write both for each name.
//
// Rule: docs/CONTROLLER.md#the-key-of-an-egressprofile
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

// Only a limited number of sandboxes start at once. A start that ended, or that takes too long, gives its place back. After each failure
// the next try waits longer, up to a limit.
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

// The oldest revision can't leave the history while its sandboxes are there: nobody would know whose they are. So the next version
// doesn't start until they're gone.
//
// Rule: docs/CONTROLLER.md#releasing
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

// An old sandbox may go only after all replicas of the proxy agreed for the time of the longest request. If one goes back, that time
// begins again.
//
// Rule: docs/CONTROLLER.md#releasing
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
	r := &release{g: &agents{starts: starts{left: map[string]time.Time{}}}, k: &engine.Kit{Settings: engine.Settings{LongestRequest: time.Minute, Proxies: &p}}, a: a, space: "s"}
	used := func(when string, want bool) {
		t.Helper()
		if free, why := r.unused(t.Context(), "new", []string{"old-one"}); (why != "") != want || slices.Contains(free, "old-one") == want {
			t.Errorf("%s, it says %q, and %v can go", when, why, free)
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

	// The same template, as with fewer replicas. Then the sandbox's name counts.
	p[0].Agents[0].Sandboxes = []proxies.Sandbox{{Name: "new"}, {Name: "old-one"}}
	used("when it gets requests again", true)
	p[0].Agents[0].Sandboxes = p[0].Agents[0].Sandboxes[:1]
	used("when it doesn't any more", true)
	at = at.Add(time.Minute)
	used("a minute later", false)
}

// Three crashes in ten minutes count as crashing, and the next start waits. The same crash counts once, and old ones don't count.
func TestCrashes(t *testing.T) {
	was := now
	defer func() { now = was }()
	at := time.Now()
	now = func() time.Time { return at }
	s := starts{failed: map[string]attempt{}, up: map[string]time.Time{}, crashes: map[string][]time.Time{}, under: map[string]time.Time{}}
	crash := func(want bool) {
		t.Helper()
		s.running("k")
		s.crashed("k", "it")
		s.crashed("k", "it") // the next run sees the same crash
		if got := isCrashing(s.last("k").why); got != want {
			t.Errorf("crashing: %t, and not %t: %+v", got, want, s.crashes)
		}
	}
	s.crashed("k", "it") // a start that failed, or one from before this controller
	crash(false)
	at = at.Add(4 * time.Minute)
	crash(false)
	at = at.Add(7 * time.Minute) // the first one is too old by now
	crash(false)
	at = at.Add(2 * time.Minute)
	crash(true)
	if l := s.last("k"); l.next.Sub(at) != crashWait || l.why.Error() == "" {
		t.Errorf("it waits until %s: %v", l.next.Sub(at), l.why)
	}
	s.ended("k", nil, true)
	at = at.Add(crashWait)
	crash(true) // it worked for a moment, and crashed again
	at = at.Add(crashWindow + time.Second)
	s.ended("k", nil, true)
	crash(false)
}

// A sandbox made again has the name of the one before. So a failure counts only if it began after this one was listed, or has lasted a
// minute since then.
//
// Rule: docs/AGENT-PROXY.md#health-checks-of-agents
func TestAFailureOfTheSandboxBefore(t *testing.T) {
	was := now
	defer func() { now = was }()
	at := time.Now()
	now = func() time.Time { return at }
	s := &newAgents().starts
	s.answered("k")
	at = at.Add(20 * time.Second)
	if s.hangs("k", at.Add(-40*time.Second)) || s.isHung("k") {
		t.Error("a failure from before it was on the list counts")
	}
	if !s.hangs("k", at.Add(-10*time.Second)) || !s.isHung("k") {
		t.Error("its own failure doesn't count")
	}
	s.deleted("k")
	if s.isHung("k") {
		t.Error("the mark stays after it's deleted")
	}
	at = at.Add(time.Minute) // each replica has asked the new one by now, so this one never answered it
	if !s.hangs("k", at.Add(-2*time.Minute)) {
		t.Error("a failure that goes on for a minute after it got on the list doesn't count")
	}
}

// A sandbox's place is the number at the end of its name. The first one has no number.
func TestPlaces(t *testing.T) {
	for name, want := range map[string]int{"a--v1-abcdef": 1, "a--v1-abcdef-2": 2, "a--v1-abcdef-12": 12} {
		if got := place("a--v1-abcdef", name); got != want {
			t.Errorf("%s has the place %d", name, got)
		}
	}
}

// A policy that was accepted for an earlier Agent of this name grants this one nothing.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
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

// A sandbox that's too many begins its wait again if it served in between. And one on the list that runs is known to work, also to a controller
// that didn't start it: a crash of it counts.
func TestASandboxThatServesAgain(t *testing.T) {
	was := now
	defer func() { now = was }()
	at := time.Now()
	now = func() time.Time { return at }
	const first, second = "a--v1-abcdef", "a--v1-abcdef-2"
	p := says{{Replica: "one", Agents: []proxies.Agent{{UID: "u", Template: first}}}}
	a := &v1alpha1.Agent{}
	a.Name, a.UID = "a", "u"
	a.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: new(int64(1)), Template: first, Hash: "h", Sandboxes: []string{first}}}
	r := &release{g: newAgents(), k: &engine.Kit{Settings: engine.Settings{LongestRequest: time.Minute, Proxies: &p}}, a: a, space: "s", there: map[string]drivers.Sandbox{
		first: {Name: first, Template: first, State: drivers.Running}, second: {Name: second, Template: first, State: drivers.Running}}}
	waits := func(want bool) {
		t.Helper()
		if _, is := r.g.starts.left["s/"+second]; is != want {
			t.Errorf("it waits to be deleted: %t, and not %t", is, want)
		}
	}
	a.Spec.Replicas = 1
	r.clean(t.Context())
	waits(true)
	a.Spec.Replicas = 2
	r.clean(t.Context())
	waits(false)
	at = at.Add(2 * time.Minute)
	a.Spec.Replicas = 1
	r.clean(t.Context()) // it would delete it now, with a driver that isn't there
	waits(true)

	list := []string{first}
	if up, why := r.keep(t.Context(), 1, first, "h", 1, &list); !up || why != nil {
		t.Errorf("it doesn't answer: %v", why)
	}
	if _, is := r.g.starts.up["s/"+first]; !is {
		t.Error("nobody noted that it works")
	}
}

// Only less than at the last look counts as taken away. After that, the quiet time runs in full, also in a new controller. Another look
// doesn't begin it again, and another loss does.
//
// Rule: docs/CONTROLLER.md#the-old-policy-lasts-a-little-longer
func TestTheLastLook(t *testing.T) {
	was := now
	defer func() { now = was }()
	at := time.Now()
	now = func() time.Time { return at }
	s := &newAgents().starts
	two, one := []drivers.Reach{{Hosts: []string{"a", "b"}}}, []drivers.Reach{{Hosts: []string{"a"}}}
	if s.changed("u", two) || s.changed("u", two) || !s.changed("u", one) || s.changed("u", one) || s.changed("u", two) || s.changed("v", one) {
		t.Error("only less than at the last look is a loss")
	}
	if s.quiet("u") {
		t.Error("it's quiet, and nothing was taken away")
	}
	s.quieten("u", true) // a new controller finds a name in the status
	at = at.Add(quietFor - time.Second)
	if s.quieten("u", true); !s.quiet("u") {
		t.Error("it isn't quiet long enough")
	}
	at = at.Add(time.Second)
	if s.quiet("u") {
		t.Error("the time began again with each look")
	}
	if s.quieten("u", false); !s.quiet("u") {
		t.Error("a second loss doesn't begin it again")
	}
}

// The sandboxes that run come first, and then free names. One that must go isn't chosen, unless all are asked for.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestTargets(t *testing.T) {
	const x = "a--v1-abcdef"
	c := &v1alpha1.AgentStatusRevisionsCurrent{Template: x}
	a := &v1alpha1.Agent{}
	a.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: c}
	r := &release{a: a, there: map[string]drivers.Sandbox{}}
	for _, n := range []string{x, x + "-3", x + "-10"} {
		r.there[n] = drivers.Sandbox{Name: n, Template: x, State: drivers.Running}
	}
	c.Replacing = []v1alpha1.AgentStatusRevisionsCurrentReplacing{{Sandbox: x}, {Sandbox: x + "-2"}} // the second one is deleted already
	for _, one := range []struct {
		list  []string
		count int
		all   bool
		want  []string
	}{
		{[]string{x, x + "-10"}, 1, false, []string{x + "-10"}},
		{[]string{x, x + "-10"}, 3, false, []string{x + "-10", x + "-3", x + "-4"}},
		{[]string{x, x + "-10"}, 2, true, []string{x, x + "-10"}},
		{nil, 2, false, []string{x + "-3", x + "-10"}},
	} {
		if got := r.targets(x, one.list, one.count, one.all); !slices.Equal(got, one.want) {
			t.Errorf("of %v, %d: %v, and not %v", one.list, one.count, got, one.want)
		}
	}
}

// The rights of a sandbox are all that it may reach, except for the broker and the trace store. A profile that looks like one of these
// still counts.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestRights(t *testing.T) {
	secret := func(name, key string) []drivers.Added {
		return []drivers.Added{{Header: "Authorization", Secret: &drivers.SecretKey{Namespace: "acme", Name: name, Key: key}}}
	}
	broker := drivers.Reach{Hosts: []string{"broker"}, Add: []drivers.Added{{Header: "Authorization", Proof: proofFor}}}
	store := drivers.Reach{Hosts: []string{"traces"}, Add: secret(tracesSecret, keyFor("Authorization", "traces"))}
	others := []drivers.Reach{{Hosts: []string{"plain"}}, {Hosts: []string{"key"}, Add: secret("mine", "k")}, {Hosts: []string{"like"}, Add: secret(tracesSecret, "k")}}
	if got := rights(append([]drivers.Reach{broker, store}, others...)); !reflect.DeepEqual(got, others) {
		t.Errorf("the rights are %+v", got)
	}
}
