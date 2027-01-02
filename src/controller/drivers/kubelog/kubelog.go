// Package kubelog writes a debug line for each call that a driver makes to the Kubernetes API.
//
// It's apart from package drivers, since the identity broker uses that one, and must not have the controller's Kubernetes client in it.
package kubelog

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// Calls gives the same client, which also writes a debug line for each call: what was asked, for which object, and how it ended. A driver
// that uses the Kubernetes API wraps its client once, where it's made. No line has what's in an object.
func Calls(driver string, kube client.Client) client.Client { return logged{kube, driver} }

// logged is the client that Calls gives. What isn't here, such as Status, goes to the client itself, without a line.
type logged struct {
	client.Client
	driver string
}

func (l logged) Get(ctx context.Context, key client.ObjectKey, into client.Object, o ...client.GetOption) error {
	began := time.Now()
	err := l.Client.Get(ctx, key, into, o...)
	l.line(ctx, "get", into, key, began, err)
	return err
}

func (l logged) List(ctx context.Context, into client.ObjectList, o ...client.ListOption) error {
	began := time.Now()
	err := l.Client.List(ctx, into, o...)
	l.line(ctx, "list", into, client.ObjectKey{Namespace: (&client.ListOptions{}).ApplyOptions(o).Namespace}, began, err)
	return err
}

func (l logged) Create(ctx context.Context, object client.Object, o ...client.CreateOption) error {
	began := time.Now()
	err := l.Client.Create(ctx, object, o...)
	l.line(ctx, "create", object, client.ObjectKeyFromObject(object), began, err)
	return err
}

func (l logged) Update(ctx context.Context, object client.Object, o ...client.UpdateOption) error {
	began := time.Now()
	err := l.Client.Update(ctx, object, o...)
	l.line(ctx, "update", object, client.ObjectKeyFromObject(object), began, err)
	return err
}

func (l logged) Patch(ctx context.Context, object client.Object, patch client.Patch, o ...client.PatchOption) error {
	began := time.Now()
	err := l.Client.Patch(ctx, object, patch, o...)
	l.line(ctx, "patch", object, client.ObjectKeyFromObject(object), began, err)
	return err
}

func (l logged) Delete(ctx context.Context, object client.Object, o ...client.DeleteOption) error {
	began := time.Now()
	err := l.Client.Delete(ctx, object, o...)
	l.line(ctx, "delete", object, client.ObjectKeyFromObject(object), began, err)
	return err
}

// line writes the line. The API server's error gives only its reason, such as NotFound: its text can have an object's content.
func (l logged) line(ctx context.Context, verb string, object runtime.Object, key client.ObjectKey, began time.Time, err error) {
	kind := "object"
	if k, err := l.GroupVersionKindFor(object); err == nil {
		kind = k.Kind
	}
	answer := "OK"
	if err != nil {
		if answer = string(apierrors.ReasonForError(err)); answer == "" {
			answer = "no clear answer"
		}
	}
	where := key.Name
	if key.Namespace != "" {
		where = key.Namespace + "/" + key.Name
	}
	drivers.Called(ctx, l.driver, verb+" "+kind+" "+where, began, answer, nil)
}
