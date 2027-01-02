package drivers

import (
	"context"
	"fmt"
	"io"
)

// Traces is the part `traces`: the store for what agents did, step by step.
//
// Agents send their traces with OpenTelemetry, a common standard, so sending needs no driver. The driver only says where an Org's traces go, and
// with which key. The key is added outside the sandbox.
type Traces interface {
	Driver

	// KeepProject gives an Org its place in the trace store, and says how its agents send traces there. A place with another mark, or none, stays
	// as it is: NotOurs.
	//
	// Some products have no API to make a place. A person or a script then makes it, and the driver only checks it.
	//
	// No agent may read traces with the key, since they hold what other people said. So the driver tries to read with it, and says in the
	// Project what it found.
	KeepProject(ctx context.Context, p Provider, o Org) (Project, error)
}

// Project is an Org's place in a trace store.
//
// An agent may get the key only if WriteOnly is true.
type Project struct {
	ID      string        // the place. The controller writes it in the Org's `status.scopes.traces`
	Host    string        // the only host that the headers may go to
	Address string        // where an agent sends its traces, by OTLP over http, without /v1/traces. It's at Host, and holds no secret
	Headers SecretHeaders // what the egress gateway adds to the traces that an agent sends
	// WriteOnly says that an agent can send traces, and can't read any. The driver tried it. If it can't tell, it's false: an agent that can read
	// could see the traces of all the Org's users.
	WriteOnly bool
	// ByAddress says why WriteOnly is true. If it's false, the key itself can't read. If it's true, the key can, but what answers at Address
	// accepts new traces and refuses to show any. Somebody can change that at any time, so the loop asks often.
	ByAddress bool
}

// SecretHeaders is headers with a key in them, by their names. Printed, logged or in JSON, it shows no value.
type SecretHeaders map[string]string

// Format is what fmt calls, for every verb. So no log line or error can have a key by mistake.
func (SecretHeaders) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "(secret headers)") }

// MarshalJSON is the same for JSON.
func (SecretHeaders) MarshalJSON() ([]byte, error) { return []byte(`"(secret headers)"`), nil }
