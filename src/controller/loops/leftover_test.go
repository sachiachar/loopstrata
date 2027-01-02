package loops_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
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
	"loopstrata.org/controller/testcluster"
)

// --- what these tests use ---

// putBox puts a sandbox with its template in the Org's space, as a controller made them.
func putBox(p products, o *v1alpha1.Org, template string) {
	p.ate.set(func() {
		at := marked(o) + "/" + template
		p.ate.templates[at] = drivers.Template{Name: template}
		p.ate.boxes[at] = &box{Sandbox: drivers.Sandbox{Name: template, Template: template, State: drivers.Running}}
	})
}

// boxesOf is the sandboxes of an Org, and templatesOf its templates.
func boxesOf(p products, o *v1alpha1.Org) []string {
	p.ate.mu.Lock()
	defer p.ate.mu.Unlock()
	return within(maps.Keys(p.ate.boxes), marked(o))
}

func templatesOf(p products, o *v1alpha1.Org) []string {
	p.ate.mu.Lock()
	defer p.ate.mu.Unlock()
	return within(maps.Keys(p.ate.templates), marked(o))
}

func within(all func(func(string) bool), space string) (out []string) {
	for at := range all {
		if len(at) > len(space) && at[:len(space)+1] == space+"/" {
			out = append(out, at[len(space)+1:])
		}
	}
	slices.Sort(out)
	return out
}

// putClient gives an Agent a client, and its Secret at the broker with the mark `of`.
func putClient(t *testing.T, p products, o *v1alpha1.Org, agent string, is account, of types.UID) *corev1.Secret {
	t.Helper()
	p.login.set(func() {
		if p.login.accounts == nil {
			p.login.accounts = map[string]account{}
		}
		p.login.accounts[o.Name+"/"+agent] = is
	})
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: o.Name + "--" + agent, Namespace: "loopstrata-broker", Labels: map[string]string{engine.OwnerLabel: string(of)}}, StringData: map[string]string{"id": "x"}}
	put(t, cluster.Controller, s) // the admission policies let nobody else make one with a mark
	return s
}

// numbered is an Agent whose status has versions with these numbers. The first one serves.
func numbered(name string, numbers ...int64) *v1alpha1.Agent {
	a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if len(numbers) > 0 {
		a.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: new(numbers[0])}}
		for _, n := range numbers[1:] {
			a.Status.Revisions.History = append(a.Status.Revisions.History, v1alpha1.AgentStatusRevisionsHistory{Number: new(n)})
		}
	}
	return a
}

// --- the tests ---

// A template counts as left only if its Agent is gone, or if an earlier Agent of that name had it. If the status could be old or lost,
// it isn't touched. Neither is a name that the controller doesn't write.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestWhatIsLeft(t *testing.T) {
	leaving := numbered("helper", 5)
	leaving.DeletionTimestamp = new(metav1.Now())
	candidate := numbered("helper")
	candidate.Status.Revisions = &v1alpha1.AgentStatusRevisions{Candidate: &v1alpha1.AgentStatusRevisionsCandidate{Number: new(int64(4))}}
	for name, c := range map[string]struct {
		template string
		agents   []*v1alpha1.Agent
		left     bool
	}{
		"its Agent is gone":                         {"helper--v1-abcdef", nil, true},
		"only an Agent with a longer name is there": {"helper--v1-abcdef", []*v1alpha1.Agent{numbered("helper-two", 1)}, true},
		"an earlier Agent's":                        {"helper--v3-abcdef", []*v1alpha1.Agent{numbered("helper", 5, 4)}, true},
		"an earlier Agent's, and no version serves": {"helper--v3-abcdef", []*v1alpha1.Agent{candidate}, true},
		"the one that serves":                       {"helper--v5-abcdef", []*v1alpha1.Agent{numbered("helper", 5, 4)}, false},
		"one in the history":                        {"helper--v4-abcdef", []*v1alpha1.Agent{numbered("helper", 5, 4)}, false},
		"above all: the status is an old one":       {"helper--v7-abcdef", []*v1alpha1.Agent{numbered("helper", 5, 4)}, false},
		"between two":                               {"helper--v4-abcdef", []*v1alpha1.Agent{numbered("helper", 5, 3)}, false},
		"the status is lost":                        {"helper--v1-abcdef", []*v1alpha1.Agent{numbered("helper")}, false},
		"its Agent cleans up by itself":             {"helper--v1-abcdef", []*v1alpha1.Agent{leaving}, false},
		"another kind of name":                      {"code--c-abcdef", nil, false},
		"no number":                                 {"helper--vx-abcdef", nil, false},
		"a number that we don't write so":           {"helper--v01-abcdef", nil, false},
		"no hash":                                   {"helper--v1", nil, false},
		"nothing":                                   {"", nil, false},
	} {
		if got := loops.IsLeft(c.template, c.agents...); got != c.left {
			t.Errorf("%s: %v", name, got)
		}
	}
	if loops.LeftLooks() <= engine.MostRequest {
		t.Errorf("two searches are %v apart, and a request may take %v", loops.LeftLooks(), engine.MostRequest)
	}
}

// What Agents that are gone left goes. What's another's, or of an Agent that's there, stays.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestWhatAgentsLeftGoes(t *testing.T) {
	loops.QuickLeft(t)
	orgPlatform(t, nil)
	p := newProducts()
	p.ate.share = 300 * time.Millisecond
	o, other := newOrg(t, "left-org", "customer"), newOrg(t, "left-other", "customer")
	t.Run("before", func(t *testing.T) { // their namespaces and their places come first
		cluster.Start(t, p.drivers(nil), loops.Org)
		orgReady(t, o)
		orgReady(t, other)
	})
	here := newAgent(t, o.Name, "here", nil)
	here.Status.Revisions = numbered("here", 5).Status.Revisions
	writeStatus(t, here)
	newAgent(t, o.Name, "lost", nil)
	for _, b := range []string{"gone--v1-abcdef", "here--v4-abcdef", "here--v5-abcdef", "lost--v1-abcdef", "code--c-abcdef"} {
		putBox(p, o, b)
	}
	putBox(p, other, "gone--v1-abcdef")
	newAgent(t, other.Name, "gone", nil)
	putClient(t, p, o, "gone", account{mark: o.UID, agent: "earlier"}, "earlier")
	putClient(t, p, o, "lost", account{mark: o.UID, agent: "an-earlier-lost"}, "an-earlier-lost")
	kept := []*corev1.Secret{
		putClient(t, p, o, "here", account{mark: o.UID, agent: here.UID}, here.UID),
		putClient(t, p, o, "foreign", account{mark: "another", agent: "x"}, "x"),
		putClient(t, p, o, "secret", account{mark: o.UID, agent: "y"}, "another"), // the client goes, and the Secret isn't its own
	}
	cluster.Start(t, p.drivers(nil), loops.Org)
	orgReady(t, o)
	orgReady(t, other)
	testcluster.Eventually(t, func() error {
		want := []string{"code--c-abcdef", "here--v5-abcdef", "lost--v1-abcdef"}
		if b, tt := boxesOf(p, o), templatesOf(p, o); !slices.Equal(b, want) || !slices.Equal(tt, want) {
			return fmt.Errorf("there are the sandboxes %v and the templates %v", b, tt)
		}
		for name, stays := range map[string]bool{"gone": false, "lost": false, "secret": false, "here": true, "foreign": true} {
			if _, there := p.login.accountOf(o.Name, name); there != stays {
				return fmt.Errorf("the client of %s is there: %v", name, there)
			}
		}
		for _, name := range []string{"gone", "lost"} {
			if err := isGone(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: o.Name + "--" + name, Namespace: "loopstrata-broker"}}); err != nil {
				return err
			}
		}
		return nil
	})
	time.Sleep(4 * loops.LeftLooks()) // what must stay, stays
	if got := boxesOf(p, o); len(got) != 3 {
		t.Errorf("only the sandboxes %v are left", got)
	}
	if got := boxesOf(p, other); !slices.Equal(got, []string{"gone--v1-abcdef"}) {
		t.Errorf("the other Org has %v", got)
	}
	for _, s := range kept {
		now := &corev1.Secret{}
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(s), now); err != nil || now.ResourceVersion != s.ResourceVersion {
			t.Errorf("the Secret %s was changed or deleted: %v", s.Name, err)
		}
	}
}

// One search removes no sandbox: a last request can still be under way there. A client that nobody has goes at once.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestASandboxGoesOnlyAtTheSecondSearch(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	p.ate.share = 300 * time.Millisecond
	o := newOrg(t, "left-once", "customer")
	putBox(p, o, "gone--v1-abcdef")
	putClient(t, p, o, "gone", account{mark: o.UID, agent: "earlier"}, "earlier")
	cluster.Start(t, p.drivers(nil), loops.Org)
	orgReady(t, o)
	testcluster.Eventually(t, func() error {
		if _, there := p.login.accountOf(o.Name, "gone"); there {
			return errors.New("the client is still there")
		}
		return nil
	})
	for range 3 { // a change of the Org isn't a new search
		lookAgain(t, o)
		orgReady(t, o)
	}
	if got := boxesOf(p, o); len(got) != 1 {
		t.Error("the sandbox is gone")
	}
}

// A product that doesn't let go of something changes nothing for the Org. Once it does, that goes.
func TestWhatIsLeftWhileAProductIsDown(t *testing.T) {
	loops.QuickLeft(t)
	orgPlatform(t, nil)
	p := newProducts()
	p.ate.share = 300 * time.Millisecond
	o := newOrg(t, "left-down", "customer")
	cluster.Start(t, p.drivers(nil), loops.Org)
	orgReady(t, o)
	p.ate.set(func() { p.ate.failAt = p.ate.writes + 1 }) // the next write is the removal, and it fails
	putBox(p, o, "gone--v1-abcdef")
	testcluster.Eventually(t, func() error {
		p.ate.mu.Lock()
		defer p.ate.mu.Unlock()
		if !p.ate.down {
			return errors.New("nobody tried to remove it")
		}
		return nil
	})
	if len(boxesOf(p, o)) != 1 {
		t.Error("the sandbox is gone")
	}
	p.ate.set(func() { p.ate.down = false })
	testcluster.Eventually(t, func() error {
		if n := p.ate.inSpace(marked(o)); n > 0 {
			return fmt.Errorf("%d things are left", n)
		}
		return nil
	})
	orgReady(t, o)
}

// A person removes an Agent's finalizer, and makes it again. The new one waits for nobody: what the first one left goes by itself.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestAnAgentMadeAgainWithoutCleanUp(t *testing.T) {
	loops.QuickLeft(t)
	loops.QuickGateways(t, 0)
	loops.QuickAgents(t)
	gatewayPlatform(t)
	p, g := newProducts(), newGate()
	p.ate.share = 300 * time.Millisecond
	emptied(t)
	cluster.Start(t, orgPair(p, g, nil), orgLoops...)
	f := newFirm(t, "left-again", p, g)
	was := f.agent.UID
	p.login.set(func() { p.login.down = true }) // so its clean-up can't end before the finalizer goes
	remove(t, f.agent)
	f.says(t, "IdentityReady", "False", "DeletionBlocked", "")
	if err := letGo(f.agent); err != nil {
		t.Fatal(err)
	}
	goes(t, f.agent)
	p.login.set(func() { p.login.down = false })
	f.agent = newAgent(t, f.org.Name, "helper", nil)
	changePolicy(t, f.policy, granting(both))
	f.says(t, "Ready", "True", "Ready", "")
	if is, _ := p.login.accountOf(f.org.Name, "helper"); is.agent != f.agent.UID || is.agent == was {
		t.Errorf("its client is for %s", is.agent)
	}
}

// The controller is killed after each write of a removal. The next one ends it.
func TestARemovalOfWhatIsLeftCanBeKilledAnywhere(t *testing.T) {
	loops.QuickLeft(t)
	orgPlatform(t, nil)
	run := func(writes int) (killed bool) {
		t.Run(fmt.Sprintf("after-%d", writes), func(t *testing.T) {
			p := newProducts()
			p.ate.share = 300 * time.Millisecond
			o := newOrg(t, fmt.Sprintf("left-killed-%d", writes), "customer")
			t.Run("before", func(t *testing.T) {
				cluster.Start(t, p.drivers(nil), loops.Org)
				orgReady(t, o)
			})
			putBox(p, o, "gone--v1-abcdef")
			s := putClient(t, p, o, "gone", account{mark: o.UID, agent: "earlier"}, "earlier")
			end := func() error {
				_, there := p.login.accountOf(o.Name, "gone")
				if n := p.ate.inSpace(marked(o)); n > 0 || there {
					return fmt.Errorf("%d things are left in its space, and the client: %v", n, there)
				}
				return isGone(s)
			}
			f := newFuse(writes)
			t.Run("first", func(t *testing.T) {
				via(f.through).Start(t, p.drivers(f), loops.Org)
				testcluster.Eventually(t, func() error {
					if killed = f.isBurnt(); killed {
						return nil
					}
					return end()
				})
			})
			if killed {
				t.Run("next", func(t *testing.T) {
					cluster.Start(t, p.drivers(nil), loops.Org)
					testcluster.Eventually(t, end)
				})
			}
		})
		return killed
	}
	n := 1
	for ; n < 20 && run(n); n++ {
	}
	if n-1 < 4 { // the Secret, the client, the sandbox, the template
		t.Errorf("killed after each of %d writes, and there are 4", n-1)
	}
}
