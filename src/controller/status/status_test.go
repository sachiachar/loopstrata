package status

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"loopstrata.org/controller/catalogue"
)

var now = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func judge(t *testing.T, r Resource, judged map[string]Judged) map[string]Condition {
	t.Helper()
	found, err := Conditions(r, judged, now)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Condition{}
	var order []string
	for _, c := range found {
		by[c.Type], order = c, append(order, c.Type)
	}
	if want := catalogue.TheModel().Conditions[r.Kind]; !slices.Equal(order, want) {
		t.Errorf("%s: %v, not %v", r.Kind, order, want)
	}
	return by
}

func expect(t *testing.T, c Condition, status, reason, message string) {
	t.Helper()
	if c.Status != status || c.Reason != reason || c.Message != message {
		t.Errorf("%s: %s, %s, %q. Not %s, %s, %q", c.Type, c.Status, c.Reason, c.Message, status, reason, message)
	}
}

func allTrue(kind string) map[string]Judged {
	all := map[string]Judged{}
	for _, t := range catalogue.TheModel().Conditions[kind] {
		all[t] = Judged{True, "Done", ""}
	}
	return all
}

// In each kind, the first condition that isn't True stops those after it, and Ready sums them up. What nobody judged isn't True, and
// neither is Ready.
//
// Rule: docs/CONTROLLER.md#status
func TestEveryKind(t *testing.T) {
	for kind, order := range catalogue.TheModel().Conditions {
		if order[len(order)-1] != Ready {
			t.Errorf("%s: Ready isn't last, so it doesn't sum up the others", kind)
		}
		expect(t, judge(t, Resource{Kind: kind}, allTrue(kind))[Ready], True, "Ready", "")
		// What nobody judged isn't True.
		expect(t, judge(t, Resource{Kind: kind}, nil)[Ready], Unknown, "NotChecked", "The controller hasn't checked it yet.")
		// Nor is Ready, where everything else is: some findings are about Ready only.
		judged := allTrue(kind)
		delete(judged, Ready)
		expect(t, judge(t, Resource{Kind: kind}, judged)[Ready], Unknown, "NotChecked", "The controller hasn't checked it yet.")
		for _, stop := range order[:len(order)-1] {
			for _, status := range []string{False, Unknown} {
				judged := allTrue(kind)
				judged[stop] = Judged{status, "Why", "It's so."}
				by := judge(t, Resource{Kind: kind}, judged)
				expect(t, by[Ready], status, "Why", "It's so.")
				at := slices.Index(order, stop)
				for i, c := range order[:len(order)-1] {
					switch {
					case i < at:
						expect(t, by[c], True, "Done", "")
					case i == at:
						expect(t, by[c], status, "Why", "It's so.")
					default:
						expect(t, by[c], Unknown, "Waiting", "Waits for the step before it.")
					}
				}
			}
		}
	}
}

// If two conditions are False, the first in the kind's order gives Ready its reason. The second waits.
//
// Rule: docs/CONTROLLER.md#status
func TestTheFirstOfTwoStops(t *testing.T) {
	judged := allTrue("Agent")
	judged["Recoverable"], judged["Granted"] = Judged{False, "NoHistory", "b"}, Judged{False, "NoRole", "a"}
	by := judge(t, Resource{Kind: "Agent"}, judged)
	expect(t, by[Ready], False, "NoRole", "a")
	expect(t, by["Recoverable"], Unknown, "Waiting", "Waits for the step before it.")
}

// Ready can have a fault of its own. It never makes up for another condition that isn't True.
//
// Rule: docs/CONTROLLER.md#status
func TestReadyJudged(t *testing.T) {
	judged := allTrue("Org")
	judged[Ready] = Judged{False, "NotFound", "a"}
	expect(t, judge(t, Resource{Kind: "Org"}, judged)[Ready], False, "NotFound", "a")
	judged["TracesReady"] = Judged{Unknown, "Creating", "b"}
	expect(t, judge(t, Resource{Kind: "Org"}, judged)[Ready], Unknown, "Creating", "b")
	judged[Ready] = Judged{True, "Done", ""} // it can't make up for another
	expect(t, judge(t, Resource{Kind: "Org"}, judged)[Ready], Unknown, "Creating", "b")
}

// A message that's too long is cut, and never in the middle of a character. So the status always fits.
//
// Rule: docs/CONTROLLER.md#status
func TestALongMessageIsCut(t *testing.T) {
	for _, message := range []string{strings.Repeat("a", mostMessage), strings.Repeat("a", mostMessage+1), strings.Repeat("é", mostMessage), "a" + strings.Repeat("é", mostMessage)} {
		judged := allTrue("Knowledge")
		judged["DatasetReady"] = Judged{False, "ConfigInvalid", message}
		by := judge(t, Resource{Kind: "Knowledge"}, judged)
		got := by["DatasetReady"].Message
		if len(got) > mostMessage || len(got) < mostMessage-4 || !utf8.ValidString(got) || (got != message) != strings.HasSuffix(got, "…") || by[Ready].Message != got {
			t.Errorf("%d bytes became %d: …%q", len(message), len(got), got[len(got)-8:])
		}
	}
}

// An Agent with a Hold isn't Ready, and the message names each Hold. Its other conditions stay as they are.
//
// Rule: docs/CONTROLLER.md#status
// Rule: docs/CONTROLLER.md#holds
func TestHeld(t *testing.T) {
	by := judge(t, Resource{Kind: "Agent", HeldBy: []string{"a", "b"}}, allTrue("Agent"))
	expect(t, by[Ready], False, "Held", "Stopped by a, b.")
	expect(t, by["Granted"], True, "Done", "")
}

// A verdict for an unknown kind or condition, or without a proper status and reason, is refused.
//
// Rule: docs/CONTROLLER.md#status
func TestRefused(t *testing.T) {
	for _, c := range []struct {
		kind      string
		condition string
		judged    Judged
	}{
		{"Pod", "Ready", Judged{True, "Done", ""}},
		{"Model", "Granted", Judged{True, "Done", ""}},
		{"Model", "Available", Judged{"true", "Done", ""}},
		{"Model", "Available", Judged{}},
		{"Model", "Available", Judged{False, "", "why"}},
	} {
		if got, err := Conditions(Resource{Kind: c.kind}, map[string]Judged{c.condition: c.judged}, now); err == nil {
			t.Errorf("%v: %v, and not refused", c, got)
		}
	}
}

// A condition's time changes only when its status does. So a status that stays the same isn't written again.
//
// Rule: docs/CONTROLLER.md#status
func TestTheTimeChangesWithTheStatusOnly(t *testing.T) {
	r := Resource{Kind: "Model", Generation: 1}
	first, err := Conditions(r, allTrue("Model"), now)
	if err != nil {
		t.Fatal(err)
	}
	if first[0].LastTransitionTime != "2030-01-02T03:04:05Z" || first[0].ObservedGeneration != 1 {
		t.Errorf("%+v", first[0])
	}
	r.Old = first
	if again, _ := Conditions(r, allTrue("Model"), now.Add(time.Hour)); !slices.Equal(again, first) {
		t.Errorf("an unchanged status would be written: %+v", again)
	}
	later, _ := Conditions(r, map[string]Judged{"Available": {False, "Unreachable", "It doesn't answer."}}, now.Add(time.Hour))
	if later[0].LastTransitionTime != "2030-01-02T04:04:05Z" || later[1].LastTransitionTime != "2030-01-02T04:04:05Z" {
		t.Errorf("%+v", later)
	}
}
