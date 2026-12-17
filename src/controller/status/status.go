// Package status makes a resource's conditions: each kind's in their order, and Ready, which sums them up. docs/CONTROLLER.md#status.
package status

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"loopstrata.org/controller/catalogue"
)

// The status of a condition. False: someone must act, or something is down. Unknown: it's under way.
const (
	True    = "True"
	False   = "False"
	Unknown = "Unknown"
)

// Ready is the last condition of every kind.
const Ready = "Ready"

// Condition is metav1.Condition, as the CRDs have it.
type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"` // for people. Never a secret, or a provider's raw error
	LastTransitionTime string `json:"lastTransitionTime"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
}

// Judged is what a loop found for one condition.
type Judged struct{ Status, Reason, Message string }

// Resource is what the conditions are about.
type Resource struct {
	Kind       string
	Generation int64
	Old        []Condition // what its status has now
	HeldBy     []string    // the Holds that stop it
}

// Conditions is a resource's conditions, in their order.
//
// The first that isn't True stops the rest, which are Unknown with the reason Waiting, whatever was judged: what comes later was judged on
// what isn't there. A loop may leave those out. One that it left out earlier is Unknown too, never True: the status decides what serves.
//
// Ready sums up the others: it's as the first that isn't True. Some findings are about no other condition, such as an Org's use of a provider
// that isn't there. So a loop must judge Ready too, which counts once the others are True. If it doesn't, Ready is Unknown.
func Conditions(r Resource, judged map[string]Judged, now time.Time) ([]Condition, error) {
	order, ok := catalogue.TheModel().Conditions[r.Kind]
	if !ok {
		return nil, fmt.Errorf("status: no kind %q", r.Kind)
	}
	for t, j := range judged {
		if !slices.Contains(order, t) {
			return nil, fmt.Errorf("status: %q isn't a condition of %s", t, r.Kind)
		}
		if j.Status != True && j.Status != False && j.Status != Unknown {
			return nil, fmt.Errorf("status: %s of %s: %q isn't a status", t, r.Kind, j.Status)
		}
		if j.Reason == "" {
			return nil, fmt.Errorf("status: %s of %s needs a reason", t, r.Kind)
		}
	}

	var out []Condition
	notChecked := Judged{Unknown, "NotChecked", "The controller hasn't checked it yet."}
	ready, stopped := notChecked, false
	if j, there := judged[Ready]; there && j.Status == True {
		ready = Judged{True, Ready, ""}
	} else if there {
		ready = j
	}
	for _, t := range order[:len(order)-1] {
		j, there := judged[t]
		if stopped {
			j = Judged{Unknown, "Waiting", "Waits for the step before it."}
		} else if !there {
			j = notChecked
		}
		if !stopped && j.Status != True {
			ready, stopped = j, true
		}
		out = append(out, r.condition(t, j, now))
	}
	if len(r.HeldBy) > 0 {
		ready = Judged{False, "Held", "Stopped by " + strings.Join(r.HeldBy, ", ") + "."}
	}
	return append(out, r.condition(Ready, ready, now)), nil
}

// mostMessage is in bytes. It's what Kubernetes allows metav1.Condition, in characters.
const mostMessage = 32768

// short cuts a message that's too long. One config can have thousands of mistakes, and the API server refuses an object that's too large: the
// old status, perhaps Ready, would stay.
func short(message string) string {
	if len(message) <= mostMessage {
		return message
	}
	return strings.ToValidUTF8(message[:mostMessage-len("…")], "") + "…"
}

// condition keeps the time of the last change of its status, so that an unchanged status is the same as before, and isn't written.
func (r Resource) condition(t string, j Judged, now time.Time) Condition {
	c := Condition{Type: t, Status: j.Status, Reason: j.Reason, Message: short(j.Message), ObservedGeneration: r.Generation,
		LastTransitionTime: now.UTC().Format(time.RFC3339)}
	for _, old := range r.Old {
		if old.Type == t && old.Status == j.Status && old.LastTransitionTime != "" {
			c.LastTransitionTime = old.LastTransitionTime
		}
	}
	return c
}
