package drivers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testlog"
)

// has wants one line more than before, with all these words, or none if there are no words.
func has(t *testing.T, what string, lines []string, words ...string) {
	t.Helper()
	if len(words) == 0 {
		if len(lines) != 0 {
			t.Errorf("%s: it logs %v", what, lines)
		}
		return
	}
	if len(lines) != 1 {
		t.Errorf("%s: it has %d lines, and not one: %v", what, len(lines), lines)
		return
	}
	for _, w := range words {
		if !strings.Contains(lines[0], w) {
			t.Errorf("%s: no %s in %s", what, w, lines[0])
		}
	}
}

// A driver's call is only in the debug log, with its answer, its time and the reason if it failed. The usual log has nothing of it.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestACallIsOnlyInTheDebugLog(t *testing.T) {
	call := func(ctx context.Context) {
		drivers.Called(ctx, "keycloak", "GET realms/acme", time.Now().Add(-time.Second), 503, drivers.TryAgain("it's busy"))
	}
	ctx, lines := testlog.Into(t.Context())
	call(ctx)
	has(t, "usual", lines())
	ctx, lines = testlog.Debug(t.Context())
	call(ctx)
	has(t, "debug", lines(), `"driver":"keycloak"`, `"call":"GET realms/acme"`, `"answer":503`, `"took":"1`, `"reason":"NoAnswer"`, `"message":"it's busy"`, `"again":true`)
	call(t.Context()) // without a logger it does nothing
}

// Somebody who looks for a fault sees each step that failed without --debug. One that went well, or only waits, would fill the log.
func TestAStepThatFailedIsInTheUsualLog(t *testing.T) {
	for what, c := range map[string]struct {
		err          error
		usual, debug []string
	}{
		"well":         {nil, nil, []string{"a driver did its step"}},
		"waits":        {&drivers.Error{Reason: "NotYet", Message: "pods start", Again: true, After: time.Second}, nil, []string{"isn't ready yet", "pods start"}},
		"refused":      {drivers.Refused("no role"), []string{"a driver's step failed", `"step":"try it"`, `"reason":"Refused"`, "no role", `"again":false`}, nil},
		"not our text": {errors.New("hunter2"), []string{"a driver's step failed", `"reason":"Unknown"`}, nil},
	} {
		ctx, lines := testlog.Into(t.Context())
		drivers.Ended(ctx, "try it", time.Now(), c.err)
		has(t, what, lines(), c.usual...)
		ctx, lines = testlog.Debug(t.Context())
		drivers.Ended(ctx, "try it", time.Now(), c.err)
		has(t, what+", debug", lines(), append(c.usual, c.debug...)...)
		if strings.Contains(strings.Join(lines(), ""), "hunter2") {
			t.Errorf("%s: it shows another's error: %v", what, lines())
		}
	}
}
