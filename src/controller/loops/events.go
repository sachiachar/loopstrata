package loops

import (
	"fmt"
	"slices"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
)

// eventsOf is what the controller did with an Agent's releases between two of its statuses. Each status is written once, on the version that was
// read. So each step gives one Event, and a run that finds nothing new, or tries the same again, gives none.
func eventsOf(before, after *v1alpha1.Agent) (out []engine.Event) {
	was, is := or(before.Status.Revisions), or(after.Status.Revisions)
	if c := is.Candidate; c != nil && or(c.Number) != or(or(was.Candidate).Number) {
		out = append(out, engine.Event{Reason: "ReleaseStarted", Message: fmt.Sprintf("version %d starts", or(c.Number))})
	}
	if is.Current == nil {
		return out
	}
	old, now := or(was.Current), *is.Current
	number := or(now.Number)
	switch {
	case number != or(old.Number):
		text := fmt.Sprintf("version %d serves now", number)
		if was.Current != nil {
			text += fmt.Sprintf(", and version %d serves no more", or(old.Number))
		}
		return append(out, engine.Event{Reason: "VersionSwitched", Message: text})
	case now.Template != old.Template:
		return append(out, engine.Event{Reason: "SandboxReplaced", Message: fmt.Sprintf("all sandboxes of version %d were replaced, since the platform's part changed", number)})
	}
	// A sandbox leaves the list once. After that it's made again, or another takes its place. If there are enough without it, `replicas` is less
	// now, and nothing replaces it.
	must := append(slices.Clone(old.Replacing), now.Replacing...)
	for _, name := range old.Sandboxes {
		switch {
		case slices.Contains(now.Sandboxes, name):
		case slices.ContainsFunc(must, func(g v1alpha1.AgentStatusRevisionsCurrentReplacing) bool { return g.Sandbox == name }):
			out = append(out, engine.Event{Reason: "SandboxReplaced", Message: fmt.Sprintf(
				"the sandbox %s is replaced, since it could still have a connection to what was taken away from the agent", name)})
		case len(now.Sandboxes) < replicas(after):
			out = append(out, engine.Event{Warning: true, Reason: "SandboxReplaced", Message: fmt.Sprintf("the sandbox %s stopped, or its agent didn't answer, so it's replaced", name)})
		}
	}
	return out
}
