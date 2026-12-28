package drivers

import (
	"context"
	"errors"

	"github.com/go-logr/logr"
)

// Changed writes the log line for a change at a provider. A driver calls it after each request that changes something there, with that request's
// error, and never for one that found everything as it should be. The logger is the loop's, so the line also has the resource and its generation.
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
