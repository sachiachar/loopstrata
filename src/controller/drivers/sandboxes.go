package drivers

import (
	"context"
	"time"
)

// Sandboxes is the part `sandboxes`: the product that runs agents, each in a closed box of its own.
//
// The words:
//
//	space      an Org's part of the product. No sandbox of one Org is in another's
//	template   what a sandbox is started from: an image, its settings and its size. It never changes
//	sandbox    one running copy of an agent
//	reach      the hosts that a sandbox may connect to. All else is closed
//
// The controller calls it in this order:
//
//	KeepSpace, LetRead          once for an Org
//	KeepTemplate                once for each version of an agent
//	Start                       again and again, until the agent answers
//	Limit, Stop, Remove         when rights change, or a sandbox isn't needed any more
//	Sandboxes, Templates,       to see what's there. The product is asked each time, and nothing is remembered
//	Reaches
//	RemoveSpace                 the Org is gone, and its space with it
type Sandboxes interface {
	Driver

	// KeepSpace gives an Org its space, and returns the space's name. The controller writes that in the Org's `status.scopes.sandboxes`. A space
	// with another mark stays as it is, as in Identity.KeepOrg: NotOurs.
	KeepSpace(ctx context.Context, p Provider, o Org) (space string, err error)

	// LetRead lets the product read the keys for a space's sandboxes, to add them outside the sandbox. It may read the Secrets of one namespace
	// that have the label `loopstrata.org/credential: "true"`, and no others.
	//
	// It's nil only once that's in force. If the product must restart first, it's TryAgain until then. The time of the restart is kept at the
	// product, and not in memory: a new controller mustn't forget it. Without a change, nothing restarts.
	//
	// If another space may read that namespace, it's NotOurs.
	LetRead(ctx context.Context, p Provider, space, namespace string) error

	// RemoveSpace deletes an Org's space, and then what LetRead allowed it. It's nil if there's neither. The caller removes the sandboxes and the
	// templates first: a space that still has one stays, and it's Refused. What LetRead allowed another space stays as it is.
	RemoveSpace(ctx context.Context, p Provider, o Org) error

	// KeepTemplate makes a template. It never changes one: if the space has a different template with that name, it's Refused.
	KeepTemplate(ctx context.Context, p Provider, space string, t Template) error

	// Templates gives the names of the templates in a space.
	Templates(ctx context.Context, p Provider, space string) ([]string, error)

	// RemoveTemplate deletes a template. It's nil if there's none, also if there never was.
	RemoveTemplate(ctx context.Context, p Provider, space, name string) error

	// Sandboxes gives all sandboxes in a space, with their state.
	Sandboxes(ctx context.Context, p Provider, space string) ([]Sandbox, error)

	// Start brings a sandbox up, in this order: make it if there's none, limit what it may reach, and only then start it. So no agent runs
	// without limits, not even for a moment.
	//
	// It doesn't wait, since an agent can take minutes. The caller calls it again, and the start goes on between the calls:
	//
	//	false, nil            it's on its way: call again
	//	true, nil             the agent has answered at its template's Ready
	//	StartFailed           the agent didn't answer in time, or ended
	//	TryAgain              there was no room, or the product didn't answer
	//	Crashed               it has crashed, and isn't started again: Remove it first
	//	Refused               the sandbox is of another template
	//
	// A start that failed gives its error once. The next call begins a new start. Sandboxes can already say Crashed before that error was given.
	// So the caller asks Start for it first, and then calls Remove, which forgets it.
	Start(ctx context.Context, p Provider, space string, s Start) (answers bool, err error)

	// Reaches says what a sandbox may reach now: what it was last limited to, also if it has crashed. The list is empty if the sandbox reaches
	// nothing, or isn't there.
	//
	// The product can have a rule that a Reach can't say, because somebody else wrote it. The driver then gives a made-up host for it. So the
	// rule never looks like one that was asked for, and the caller corrects it.
	Reaches(ctx context.Context, p Provider, space, sandbox string) ([]Reach, error)

	// Limit replaces what a sandbox may reach. New connections follow the new list soon. Open ones stay: only Stop and Remove end those. Without
	// such a sandbox, it's TryAgain.
	Limit(ctx context.Context, p Provider, space, sandbox string, only []Reach) error

	// Stop suspends a sandbox that runs, and ends all its connections. It returns nil only once that's done. Start brings the sandbox back.
	Stop(ctx context.Context, p Provider, space, sandbox string) error

	// Remove deletes a sandbox, also one that's running or starting, and ends all its connections. It's nil when there's none.
	Remove(ctx context.Context, p Provider, space, sandbox string) error
}

// Template is what sandboxes are started from: one version of an agent.
type Template struct {
	Name   string
	Image  string            // with its digest
	Port   int               // where the agent listens
	Ready  string            // the path that answers 200 once it can work
	Env    map[string]string // the driver adds what the product needs, such as where its certificates are
	CPU    int64             // in thousandths of a core
	Memory int64             // in bytes
	Within time.Duration     // how long Ready may take to answer
}

// Start is a sandbox to start.
type Start struct {
	Name, Template string
	Only           []Reach       // all that it may reach
	Within         time.Duration // how long the whole start may take. Longer than the template's, or the product can't say what went wrong
}

// Sandbox is a sandbox as the product knows it.
type Sandbox struct {
	Name, Template string
	State          SandboxState
}

// SandboxState is what a sandbox does.
type SandboxState string

const (
	Stopped  SandboxState = "Stopped"  // also one that was never started
	Starting SandboxState = "Starting" // the agent in it doesn't answer yet
	Running  SandboxState = "Running"  // the agent in it has answered
	Crashed  SandboxState = "Crashed"
	Leaving  SandboxState = "Leaving"
)
