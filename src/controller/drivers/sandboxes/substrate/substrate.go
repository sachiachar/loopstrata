// Package substrate is the driver for Agent Substrate, which runs the sandboxes. docs/DRIVERS.md has the contract, and the skill
// driver-substrate what to watch out for. It's written against 1.1.0 exactly.
//
// It does what an Org needs: its atespace, and the right of that to read the Org's Secrets (secrets.go). And what an Agent needs: templates,
// sandboxes and what these may reach (sandboxes.go).
package substrate

import (
	"context"
	"strings"
	"sync"
	"time"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// longestCall ends one call to ateapi. A step of a loop can need three.
const longestCall = 4 * time.Second

// Driver is the driver. New makes it.
type Driver struct {
	kube client.Client // reads live, and not from a copy in memory
	dial func() (*grpc.ClientConn, error)

	mu     sync.Mutex
	conn   *grpc.ClientConn  // made at the first call, and kept
	starts map[string]*start // by atespace and name. A new controller has none, and begins them again

	share, settle time.Duration // secrets.go says what for
}

var _ drivers.Sandboxes = (*Driver)(nil)

// New is the driver for the Substrate in this cluster, at its usual address. The client must not have a copy in memory.
func New(kube client.Client) *Driver {
	return &Driver{kube: kube, dial: dial, starts: map[string]*start{}, share: time.Minute, settle: 10 * time.Second}
}

// Hosts is none: it sends no credential of a provider. It shows ateapi the controller's own certificate.
func (*Driver) Hosts(drivers.Provider) []string { return nil }

// Check asks for one atespace, which only somebody with a role for all of them may.
func (d *Driver) Check(ctx context.Context, _ drivers.Provider) error {
	return d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) error {
		_, err := api.ListAtespaces(ctx, &ateapi.ListAtespacesRequest{Options: &ateapi.ListOptions{PageSize: 1}})
		return err
	}, "to list atespaces")
}

// KeepSpace gives an Org its atespace. An atespace can't keep a mark, so part of the uid is in its name, and one with that name is the Org's.
func (d *Driver) KeepSpace(ctx context.Context, _ drivers.Provider, o drivers.Org) (string, error) {
	space, there := o.Marked(), false
	err := d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) error {
		_, err := api.GetAtespace(ctx, &ateapi.GetAtespaceRequest{Atespace: &ateapi.ObjectRef{Name: space}})
		if there = status.Code(err) != codes.NotFound; there {
			return err
		}
		return nil
	}, "to read the Org's atespace")
	if err != nil {
		return "", err
	}
	if !there {
		err = d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (bool, error) {
			_, err := api.CreateAtespace(ctx, &ateapi.CreateAtespaceRequest{Atespace: &ateapi.Atespace{Metadata: &ateapi.ResourceMetadata{Name: space}}})
			return done(err, codes.AlreadyExists) // made by a run whose answer was lost
		}, "to make the Org's atespace", space)
		if err != nil {
			return "", err
		}
	}
	return space, nil
}

// change is call for one that changes something. `do` says whether it did: what's there already, or gone already, is no error and no change.
// of is what it changes, for the log.
func (d *Driver) change(ctx context.Context, do func(context.Context, ateapi.ControlClient) (bool, error), what, of string) error {
	did, refused := false, false
	err := d.call(ctx, func(ctx context.Context, api ateapi.ControlClient) (err error) {
		did, err = do(ctx, api)
		refused = status.Code(err) == codes.Aborted // somebody else was faster, so this changed nothing
		return err
	}, what)
	if (did || err != nil) && !refused {
		drivers.Changed(ctx, "substrate", strings.TrimPrefix(what, "to ")+": "+of, err)
	}
	return err
}

// done says whether a call did what was asked. With this code there was nothing to do.
func done(err error, nothing codes.Code) (bool, error) {
	return err == nil, unless(err, nothing)
}

// call makes one call to ateapi. What it answers goes nowhere: a message of its own says what was tried.
func (d *Driver) call(ctx context.Context, do func(context.Context, ateapi.ControlClient) error, what string) error {
	conn, err := d.connection()
	if err != nil {
		return drivers.TryAgain("Substrate's API can't be called: look at the controller's certificate for it")
	}
	limited, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	code := status.Code(do(limited, ateapi.NewControlClient(conn)))
	if code == codes.DeadlineExceeded && ctx.Err() == nil {
		d.drop(conn) // a node that died closes nothing, and Linux would go on with the dead connection for minutes
	}
	switch code {
	case codes.OK:
		return nil
	case codes.Unauthenticated:
		return drivers.Refused("Substrate's API doesn't know the controller, so it refuses %s", what)
	case codes.PermissionDenied:
		return drivers.Refused("Substrate's API refuses %s: the controller must be one of its bootstrap owners", what)
	case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange, codes.Unimplemented, codes.NotFound, codes.AlreadyExists:
		return drivers.Refused("Substrate's API refuses %s, with the code %s: is it version 1.1.0?", what, code)
	default:
		return drivers.TryAgain("Substrate's API gave no answer %s, with the code %s", what, code)
	}
}

func (d *Driver) connection() (*grpc.ClientConn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == nil {
		conn, err := d.dial()
		if err != nil {
			return nil, err
		}
		d.conn = conn
	}
	return d.conn, nil
}

// drop gives a connection up, so that the next call makes another.
func (d *Driver) drop(conn *grpc.ClientConn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn == conn {
		d.conn = nil
		conn.Close()
	}
}
