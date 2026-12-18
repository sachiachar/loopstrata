package loops

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// Tool finds the operations that a Tool names in its OpenAPI document. docs/CONTROLLER.md#tool.
//
// An Org's team wrote the document's address, so the reader opens it, and not the controller. The loop sends the reader no credential.
//
// `Published` needs the live configuration of the Org's tool gateway, and no loop deploys one yet. So a Tool is never Published. One with an
// `openapi` backend is NotApproved: the security owner approves its host in the accepted AccessPolicy, and no loop accepts one yet. A Tool that a
// Knowledge publishes needs no approval, and nobody judges it yet.
var Tool = engine.For(tool, &v1alpha1.Platform{}, &v1alpha1.Org{})

const (
	// toolLooks is how often the document is read again: it can change at any time.
	toolLooks = 10 * time.Minute
	// askReader is longer than the reader takes, which is 10 s at most.
	askReader = 20 * time.Second
)

func tool(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool) (time.Duration, error) {
	judged, err := k.Check(ctx, t)
	if err != nil {
		return 0, err
	}
	b := t.Spec.Backend
	for _, later := range []struct {
		field string
		given bool
	}{{"backend.mcp", b.MCP != nil}, {"backend.codeSandbox", b.CodeSandbox != nil}, {"backend.memory", b.Memory != nil}} {
		if later.given {
			judged.False("OperationsFound", "NotInThisVersion", later.field+" comes after version 1")
		}
	}

	after := t.DeepCopyObject().(*v1alpha1.Tool)
	var again error
	if _, wrong := judged["OperationsFound"]; !wrong && b.OpenAPI != nil {
		found, err := operations(ctx, k, t)
		if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
			return 0, err
		}
		after.Status.Found = found
		again = judged.Judge("OperationsFound", err)
	}
	switch c := judged["OperationsFound"]; {
	case (c.Reason == "NoAnswer" || c.Reason == "NoPlatform") && t.Status.ObservedGeneration == t.Generation:
		// What was found before stays published, but only for the spec that it was found for. If the spec changed since, such as its address,
		// nobody has read the new one: then nothing stays.
		after.Status.Found = t.Status.Found
	case c.Reason == "NoAnswer" || c.Reason == "NoPlatform":
		after.Status.Found = nil
	case c.Status == status.False && c.Reason != "NotFound":
		after.Status.Found = nil // refused: the Tool is removed from the next deploy
	}
	if b.OpenAPI != nil {
		// Only the controller knows this, and nothing can approve a host yet.
		judged.False("Published", "NotApproved", "the security owner approves a Tool's host in the Org's AccessPolicy, and the controller doesn't accept AccessPolicies yet")
	}
	judged.True(status.Ready)
	return toolLooks, errors.Join(k.WriteStatus(ctx, t, after, judged), again)
}

// operations asks the reader which of the Tool's operations its document has. Each that it lacks is NotFound.
func operations(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool) ([]string, error) {
	names := slices.Sorted(maps.Keys(t.Spec.Operations))
	backend := func(name string) string { return cmp.Or(t.Spec.Operations[name].BackendName, name) }
	var asked []string
	for _, name := range names {
		if !slices.Contains(asked, backend(name)) {
			asked = append(asked, backend(name))
		}
	}
	var got []string
	err := engine.Ask(ctx, askReader, func(ctx context.Context) error {
		var err error
		got, err = k.Documents.Operations(ctx, t.Spec.Backend.OpenAPI.URL, t.Namespace, asked)
		return err
	})
	if err != nil {
		return nil, err
	}
	var found, missing []string
	for _, name := range names {
		if slices.Contains(got, backend(name)) {
			found = append(found, name)
		} else {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return found, &drivers.Error{Reason: "NotFound", Message: "the OpenAPI document has no operation for " + strings.Join(missing, ", ")}
	}
	return found, nil
}
