package loops

import (
	"strings"
	"testing"

	"loopstrata.org/controller/api/v1alpha1"
)

// Each change of an Agent's versions gives one Event at most, and a retry gives none. A sandbox that stopped by itself gives a warning.
//
// Rule: docs/CONTROLLER.md#events
func TestTheEventsOfARelease(t *testing.T) {
	type (
		current   = v1alpha1.AgentStatusRevisionsCurrent
		candidate = v1alpha1.AgentStatusRevisionsCandidate
		replacing = v1alpha1.AgentStatusRevisionsCurrentReplacing
	)
	serves := func(n int64, template string, boxes ...string) *current {
		return &current{Number: &n, Template: template, Sandboxes: boxes}
	}
	next := func(n int64, gate string, boxes ...string) *candidate {
		return &candidate{Number: &n, Gate: gate, Sandboxes: boxes}
	}
	leaves := func(c *current, name string) *current {
		c.Replacing = []replacing{{Sandbox: name}}
		return c
	}
	type revs = v1alpha1.AgentStatusRevisions
	for name, c := range map[string]struct {
		was, is  *revs
		replicas int64
		want     string // each with its reason and words
	}{
		"nothing yet":                    {nil, nil, 1, ""},
		"the first release":              {nil, &revs{Candidate: next(1, "Pending")}, 1, "ReleaseStarted: version 1 starts"},
		"a retry":                        {&revs{Candidate: next(1, "Pending")}, &revs{Candidate: next(1, "Pending")}, 1, ""},
		"it goes on":                     {&revs{Candidate: next(1, "Pending")}, &revs{Candidate: next(1, "Passed", "a")}, 1, ""},
		"it serves":                      {&revs{Candidate: next(1, "Passed", "a")}, &revs{Current: serves(1, "t1", "a")}, 1, "VersionSwitched: version 1 serves now"},
		"the next one":                   {&revs{Current: serves(1, "t1", "a")}, &revs{Current: serves(1, "t1", "a"), Candidate: next(2, "Pending")}, 1, "ReleaseStarted: version 2 starts"},
		"it's given up":                  {&revs{Current: serves(1, "t1", "a"), Candidate: next(2, "Pending")}, &revs{Current: serves(1, "t1", "a")}, 1, ""},
		"a switch":                       {&revs{Current: serves(1, "t1", "a"), Candidate: next(2, "Passed", "b")}, &revs{Current: serves(2, "t2", "b")}, 1, "VersionSwitched: version 2 serves now, and version 1 serves no more"},
		"a roll":                         {&revs{Current: serves(1, "t1", "a", "b")}, &revs{Current: serves(1, "t2", "c", "d")}, 2, "SandboxReplaced: all sandboxes of version 1 were replaced, since the platform's part changed"},
		"a crash":                        {&revs{Current: serves(1, "t1", "a", "b")}, &revs{Current: serves(1, "t1", "b")}, 2, "Warning SandboxReplaced: the sandbox a stopped, or its agent didn't answer, so it's replaced"},
		"it's still away":                {&revs{Current: serves(1, "t1", "b")}, &revs{Current: serves(1, "t1", "b")}, 2, ""},
		"it's back":                      {&revs{Current: serves(1, "t1", "b")}, &revs{Current: serves(1, "t1", "a", "b")}, 2, ""},
		"fewer replicas":                 {&revs{Current: serves(1, "t1", "a", "b")}, &revs{Current: serves(1, "t1", "a")}, 1, ""},
		"it must go":                     {&revs{Current: serves(1, "t1", "a")}, &revs{Current: leaves(serves(1, "t1", "a"), "a")}, 1, ""},
		"it went":                        {&revs{Current: leaves(serves(1, "t1", "a"), "a")}, &revs{Current: leaves(serves(1, "t1", "b"), "a")}, 1, "SandboxReplaced: the sandbox a is replaced, since it could still have a connection"},
		"it went, and the list is empty": {&revs{Current: leaves(serves(1, "t1", "a"), "a")}, &revs{Current: serves(1, "t1", "b")}, 1, "SandboxReplaced: the sandbox a is replaced, since it could still have a connection"},
	} {
		before, after := &v1alpha1.Agent{}, &v1alpha1.Agent{}
		before.Status.Revisions, after.Status.Revisions, after.Spec.Replicas = c.was, c.is, c.replicas
		var got []string
		for _, e := range eventsOf(before, after) {
			text := e.Reason + ": " + e.Message
			if e.Warning {
				text = "Warning " + text
			}
			got = append(got, text)
		}
		if all := strings.Join(got, "; "); (all == "") != (c.want == "") || !strings.HasPrefix(all, c.want) || len(got) > 1 {
			t.Errorf("%s: the Events are %q, and not %q", name, all, c.want)
		}
	}
}
