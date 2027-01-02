package drivers

import (
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

// Error is why something can't be done, for a condition and the log. Both show it to people who may not see a secret, or another Org.
type Error struct {
	Reason  string // docs/CONTROLLER.md#the-reasons has them all
	Message string // whose turn it is, and what to do
	Again   bool   // it may go away by itself, so trying again soon helps. If not, a person must act
	// After is when to look again, if the driver knows: it waits for something, and nothing failed. Without it, a loop tries again soon, and
	// then later and later.
	After time.Duration
}

// Error is the reason and the message together.
func (e *Error) Error() string { return e.Reason + ": " + e.Message }

// The three usual errors are below. A driver chooses by what should happen next:
//
//	TryAgain   the controller tries again by itself
//	Refused    a person must change something first
//	NotOurs    something is there that belongs to another. It was left as it is
//
// None of them takes an error: the text of a provider's error can hold anything, also a credential.

// TryAgain is for a provider that's down, slow or busy, and for an answer that was lost.
func TryAgain(format string, args ...any) error {
	return &Error{Reason: "NoAnswer", Message: fmt.Sprintf(format, args...), Again: true}
}

// Refused is for a provider that says no, such as to the credential.
func Refused(format string, args ...any) error {
	return &Error{Reason: "Refused", Message: fmt.Sprintf(format, args...)}
}

// NotOurs is for an object with another owner mark, or none. `what` names the object. The mark that's there isn't shown: it's another Org's.
func NotOurs(what string, owner types.UID) error {
	return &Error{Reason: "NotOurs", Message: fmt.Sprintf("%s has another owner, or none. It was left as it is. Its owner mark must be %s", what, owner)}
}
