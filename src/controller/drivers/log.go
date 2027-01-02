package drivers

import (
	"context"
	"errors"
	"time"

	"github.com/go-logr/logr"
)

// What a driver logs. There are two lines, and a driver needs no other:
//
//	Changed    something changed at a product. Always logged: it's the record of what the controller did
//	Called     one call to a product ended, well or not. Only logged with --debug: it's for finding a fault
//
// A driver that uses the Kubernetes API gets Called for free: kubelog.Calls wraps its client.
//
// A driver needs no line for a step that failed. Every loop calls a driver through engine.Ask, which logs that.
//
// The logger comes with ctx, from the loop. So each line also has the loop (`controller`), the resource (`namespace` and `name`), its
// `generation`, and the `reconcileID`. All lines of one run have the same reconcileID: search for it to follow a run from start to end.
//
// Never log a secret, a token, the value of a setting, an address with a path that somebody else wrote, or the text of a product's answer.

// Changed writes the log line for a change at a provider. A driver calls it after each request that changes something there, with that request's
// error, and never for one that found everything as it should be.
//
// what is what was done, in the driver's own words, such as `make realm acme`. It has no secret, no provider's answer, and no address with a path.
//
// A request that was refused changed nothing, so it gets no line. One without an answer gets one that says so: it could have been done, and the
// next try would then find nothing to do.
func Changed(ctx context.Context, driver, what string, err error) {
	log := logr.FromContextOrDiscard(ctx)
	if err == nil {
		log.Info("changed a provider", "driver", driver, "change", what)
	} else if e, ours := errors.AsType[*Error](err); ours && e.Again {
		log.Info("perhaps changed a provider: it gave no clear answer", "driver", driver, "change", what)
	}
}

// debugLevel is the level of the lines that only --debug shows. Don't use a higher number: the program shows none, since the Kubernetes client
// writes whole objects there, Secrets too.
const debugLevel = 1

// Called writes the debug line for one call to a product. A driver calls it in the one function that makes its calls, once for each.
//
//	what     the call in the driver's own words, such as `GET realms/acme`. The same rules hold as for Changed
//	began    when the call began. The line says how long it took
//	answer   the product's status or code, such as 404 or NotFound, and never its text. 0 or empty if it gave none
//	err      what the driver makes of it, or nil. A call that failed can be quite normal: a driver looks before it makes something
func Called(ctx context.Context, driver, what string, began time.Time, answer any, err error) {
	if log := logr.FromContextOrDiscard(ctx).V(debugLevel); log.Enabled() {
		log.Info("called a provider", append([]any{"driver", driver, "call", what, "answer", answer, "took", time.Since(began).String()}, why(err)...)...)
	}
}

// Ended writes the line for a whole step at a driver, which can be many calls. Only engine.Ask uses it.
//
// A failure is always logged. What only waits for something, and will look again at a time it knows, is no failure.
func Ended(ctx context.Context, step string, began time.Time, err error) {
	log, message := logr.FromContextOrDiscard(ctx), "a driver did its step"
	e, ours := errors.AsType[*Error](err)
	switch {
	case err == nil:
		log = log.V(debugLevel)
	case ours && e.After > 0:
		log, message = log.V(debugLevel), "a driver's step isn't ready yet"
	default:
		message = "a driver's step failed"
	}
	log.Info(message, append([]any{"step", step, "took", time.Since(began).String()}, why(err)...)...)
}

// why is an error for a log line. Only the text of our own errors is there: any other could have what a product said.
func why(err error) []any {
	if err == nil {
		return nil
	}
	if e, ours := errors.AsType[*Error](err); ours {
		return []any{"reason", e.Reason, "message", e.Message, "again", e.Again}
	}
	return []any{"reason", "Unknown", "message", "an error that isn't the driver's own, so its text isn't here"}
}
