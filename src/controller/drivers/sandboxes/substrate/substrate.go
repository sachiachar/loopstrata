// Package substrate is the driver for Agent Substrate, which runs the sandboxes. docs/DRIVERS.md has the contract, and the skill
// driver-substrate what to watch out for. It's written against 1.1.0 exactly.
//
// # The words
//
//	in Loopstrata        in Substrate
//	an Org's space       an atespace. It can't keep a mark, so a part of the Org's uid is in its name
//	a template           an ActorTemplate
//	a sandbox            an actor
//	what it may reach    the actor's egress policy
//
// # Where to look
//
//	substrate.go   the atespace, and how the driver calls Substrate's API, `ateapi`
//	sandboxes.go   templates, sandboxes, and what these may reach
//	secrets.go     which Secrets an atespace may read
//	dial.go        the connection to ateapi, with certificates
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
	"loopstrata.org/controller/drivers/kubelog"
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
	return &Driver{kube: kubelog.Calls("substrate", kube), dial: dial, starts: map[string]*start{}, share: time.Minute, settle: 10 * time.Second}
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

// KeepSpace gives an Org its atespace: it looks, and makes one if there's none. Part of the Org's uid is in the name, so one with that name is the
// Org's.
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

// RemoveSpace deletes the Org's atespace, and then its entry in the credential provider's list. Substrate deletes only an empty one.
func (d *Driver) RemoveSpace(ctx context.Context, _ drivers.Provider, o drivers.Org) error {
	space, full := o.Marked(), false
	err := d.change(ctx, func(ctx context.Context, api ateapi.ControlClient) (bool, error) {
		_, err := api.DeleteAtespace(ctx, &ateapi.DeleteAtespaceRequest{Atespace: &ateapi.ObjectRef{Name: space}})
		full = status.Code(err) == codes.FailedPrecondition
		return done(err, codes.NotFound)
	}, "to delete the Org's atespace", space)
	if full {
		return drivers.Refused("Substrate doesn't delete the atespace %s, since something is still in it: look for actors, templates, tags and volumes there", space)
	}
	if err != nil {
		return err
	}
	return d.forget(ctx, space)
}

// change is call, for one that changes something: it also writes the log line.
//
//	do     makes the call, and says whether it changed anything. What's there already, or gone already, is no error and no change
//	what   what's tried, such as `to delete a sandbox`
//	of     which one, for the log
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

// call makes one call to ateapi, and turns a failure into an error of ours. Substrate's own words go nowhere: the message says what was tried.
func (d *Driver) call(ctx context.Context, do func(context.Context, ateapi.ControlClient) error, what string) (err error) {
	began, answer := time.Now(), codes.Unavailable
	defer func() { drivers.Called(ctx, "substrate", strings.TrimPrefix(what, "to "), began, answer.String(), err) }()
	conn, err := d.connection()
	if err != nil {
		return drivers.TryAgain("Substrate's API can't be called: look at the controller's certificate for it")
	}
	limited, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	code := status.Code(do(limited, ateapi.NewControlClient(noted{conn, &answer})))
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

// noted is a connection that notes the code of each answer, for the log. `do` can turn a code such as NotFound into no error, and the log has the
// real one.
type noted struct {
	grpc.ClientConnInterface
	code *codes.Code
}

// Invoke makes the call, and notes its code.
func (n noted) Invoke(ctx context.Context, method string, send, into any, o ...grpc.CallOption) error {
	err := n.ClientConnInterface.Invoke(ctx, method, send, into, o...)
	*n.code = status.Code(err)
	return err
}

// connection is the one connection that all calls share. The first call makes it.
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
