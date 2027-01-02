package loops

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/reader"
	"loopstrata.org/controller/status"
)

// Tool finds the operations that a Tool names in its OpenAPI document or at its MCP server, and says whether the Org's tool gateway has it live.
// docs/CONTROLLER.md#tool.
//
// The first two loops each write their own condition of the status. `OperationsFound` needs the document or the server: an Org's team wrote its
// address, so the reader opens it, and not the controller. The loop sends the reader no credential. It asks every 10 minutes, sooner after a fault, and
// when the spec of the Tool, an Org or the Platform changes. `Published` needs the policy in force and the gateways' records. Those wake no
// loop, so that one looks every 30 s, and every 10 s during a deploy.
// The first also cleans up after a deleted Tool: see toolGone. The third deletes the copies of documents whose Tool is gone all the same, such as
// when a person removed its finalizer. It runs for the Platform, since such a Tool has no loop any more.
//
// Only a Tool with an `openapi` or `mcp` backend can be Published. A Tool that a Knowledge publishes needs no approval, and nobody judges it yet.
var Tool engine.Loop = func(mgr ctrl.Manager, k *engine.Kit) error {
	return errors.Join(
		engine.ForWithCleanUp("tool", tool, toolGone, specOnly, &v1alpha1.Org{})(mgr, k),
		engine.For("tool-published", publishedTool, &v1alpha1.Platform{}, &v1alpha1.Org{}, &v1alpha1.AccessPolicy{})(mgr, k),
		engine.For("tool-gone", goneTools, &v1alpha1.Tool{})(mgr, k))
}

// specOnly is the Platform without its status. That changes with each deploy at a gateway, and each run of the first loop has the reader open the
// document again, for every Tool of every Org.
var specOnly = engine.Status{Object: &v1alpha1.Platform{}, Reads: func(client.Object) any { return nil }}

const (
	// toolLooks is how often the document or the server's list is read again: it can change at any time.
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
	}{{"backend.codeSandbox", b.CodeSandbox != nil}, {"backend.memory", b.Memory != nil}} {
		if later.given {
			judged.False("OperationsFound", "NotInThisVersion", later.field+" comes after version 1")
		}
	}

	after := t.DeepCopyObject().(*v1alpha1.Tool)
	var again error
	var read reader.Read
	if _, wrong := judged["OperationsFound"]; !wrong && addressOf(t) != "" {
		found, got, err := operations(ctx, k, t)
		if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
			return 0, err
		}
		// The copy is kept before the status says what was found, so that each operation there has a copy behind it. An MCP server has none.
		if len(found) > 0 && b.OpenAPI != nil {
			read = got
			if notKept := keepCopy(ctx, k, t, read); notKept != nil {
				if _, known := errors.AsType[*drivers.Error](notKept); !known {
					return 0, notKept
				}
				found, err = nil, notKept
			}
		}
		after.Status.Found = found
		again = judged.Judge("OperationsFound", err)
	}
	switch c := judged["OperationsFound"]; {
	case (c.Reason == "NoAnswer" || c.Reason == "NoPlatform") && t.Status.ObservedGeneration == t.Generation:
		// What was found before stays, and the gateway goes on serving it: see usable. But only for the spec that it was found for. If the spec
		// changed since, such as its address, nobody has read the new one: then nothing stays.
		after.Status.Found = t.Status.Found
	case c.Reason == "NoAnswer" || c.Reason == "NoPlatform":
		after.Status.Found = nil
	case c.Status == status.False && c.Reason != "NotFound":
		after.Status.Found = nil // refused: the Tool is removed from the next deploy
	}
	// The other loop judges Published. What it said stays, but only of this spec with these operations.
	if _, wrong := judged["Published"]; !wrong && addressOf(t) != "" && slices.Equal(after.Status.Found, t.Status.Found) {
		for _, c := range t.Status.Conditions {
			if c.Type == "Published" && c.ObservedGeneration == t.Generation && c.Reason != "Waiting" && c.Reason != "NotChecked" {
				judged["Published"] = status.Judged{Status: c.Status, Reason: c.Reason, Message: c.Message}
			}
		}
	}
	judged.True(status.Ready)
	if err := k.WriteStatus(ctx, t, after, judged); err != nil {
		return 0, errors.Join(err, again)
	}
	// Only now is no copy needed but the one just kept. If the document couldn't be read, the operations found before stay, and so does theirs.
	if len(after.Status.Found) == 0 || b.OpenAPI == nil {
		again = errors.Join(dropCopies(ctx, k, t, after.Status.Found, ""), again)
	} else if read.Hash != "" {
		again = errors.Join(dropCopies(ctx, k, t, after.Status.Found, read.Hash), again)
	}
	return toolLooks, again
}

// operations asks the reader which of the Tool's operations its document or MCP server has. For a document, it also gives the trimmed copy with
// those. Each that's missing is NotFound.
func operations(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool) ([]string, reader.Read, error) {
	names := slices.Sorted(maps.Keys(t.Spec.Operations))
	backend := func(name string) string { return cmp.Or(t.Spec.Operations[name].BackendName, name) }
	var asked []string
	for _, name := range names {
		if !slices.Contains(asked, backend(name)) {
			asked = append(asked, backend(name))
		}
	}
	var read reader.Read
	err := engine.Ask(ctx, askReader, "read what the Tool points to", func(ctx context.Context) error {
		var err error
		if t.Spec.Backend.MCP != nil {
			read.Operations, err = k.Documents.Tools(ctx, addressOf(t), t.Namespace, asked)
		} else {
			read, err = k.Documents.Operations(ctx, addressOf(t), t.Namespace, asked)
		}
		return err
	})
	if err != nil {
		return nil, reader.Read{}, err
	}
	var found, missing []string
	for _, name := range names {
		if slices.Contains(read.Operations, backend(name)) {
			found = append(found, name)
		} else {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		lacks := "the OpenAPI document has no operation for "
		if t.Spec.Backend.MCP != nil {
			lacks = "the MCP server offers no tool for "
		}
		return found, read, &drivers.Error{Reason: "NotFound", Message: lacks + strings.Join(missing, ", ")}
	}
	return found, read, nil
}

// publishedTool judges `Published`, and writes only that. `OperationsFound` is the other loop's, and stays as it is.
func publishedTool(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool) (time.Duration, error) {
	if addressOf(t) == "" {
		return 0, nil
	}
	found := slices.IndexFunc(t.Status.Conditions, func(c status.Condition) bool { return c.Type == "OperationsFound" })
	if t.Status.ObservedGeneration != t.Generation || found < 0 {
		return time.Second, nil // the other loop goes first
	}
	judged, err := k.Check(ctx, t)
	if err != nil {
		return 0, err
	}
	c := t.Status.Conditions[found]
	judged["OperationsFound"] = status.Judged{Status: c.Status, Reason: c.Reason, Message: c.Message}
	if _, wrong := judged["Published"]; !wrong && c.Status == status.True {
		if judged["Published"], err = toolPublished(ctx, k, t); err != nil {
			return 0, err
		}
	}
	judged.True(status.Ready)
	again := idleLooks
	if p := judged["Published"].Status; p != status.True && p != status.False {
		again = deployLooks
	}
	return again, k.WriteStatus(ctx, t, t, judged)
}

// toolPublished says whether the policy in force approved the Tool as it is now, and whether the live configuration has it so.
func toolPublished(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool) (status.Judged, error) {
	none := status.Judged{}
	o, platform := &v1alpha1.Org{}, &v1alpha1.Platform{}
	if err := errors.Join(k.Get(ctx, types.NamespacedName{Name: t.Namespace}, o), k.Get(ctx, types.NamespacedName{Name: "default"}, platform)); err != nil {
		return none, err
	}
	cm, inForce, err := policyOf(ctx, k, o)
	if _, notOurs := errors.AsType[*drivers.Error](err); err != nil && !notOurs {
		return none, err
	}
	if inForce == nil {
		return status.Judged{Status: status.False, Reason: "NotApproved", Message: "the Org has no AccessPolicy in force. The security owner approves a Tool and its host there"}, nil
	}
	apis, err := apisOf(ctx, k, o.Name, []v1alpha1.Tool{*t})
	if err != nil {
		return none, err
	}
	if reason, message := inForce.approves(t, apis[t.UID]); reason != "" {
		return status.Judged{Status: status.False, Reason: reason, Message: message}, nil
	}
	if not := inForce.unaccepted(t, apis[t.UID]); len(not) > 0 {
		return status.Judged{Status: status.False, Reason: "NotApproved", Message: "nobody gets these operations, since the AccessPolicy in force was accepted without them as they are now: " +
			strings.Join(not, ", ") + ". The others stay as they were approved. The security owner approves these by changing the AccessPolicy"}, nil
	}
	at, err := atGateway(ctx, k, platform, o, "tools")
	if err != nil {
		return none, err
	}
	if at == nil {
		return status.Judged{Status: status.False, Reason: "NoProvider", Message: "neither the Platform nor the Org uses a provider for tools"}, nil
	}
	org, v, want := at.org, at.waiting(platform), hashOf(asRendered(t, t.Status.Found, apis[t.UID]))
	switch {
	case at.wrong != nil:
		v = *at.wrong
	case org.Replaced || (org.Deploying != nil && slices.ContainsFunc(org.Deploying.Rules.Tools, func(sent drivers.Tool) bool { return sent.Name == t.Name && hashOf(sent) != want })):
		v = at.stillThere(v) // the Tool can be live as it is now, and a copy can have it as it isn't any more
	case org.Live != nil && slices.ContainsFunc(org.Live.Rules.Tools, func(live drivers.Tool) bool { return hashOf(live) == want }):
		// The record has what the driver was given. What it left out isn't at the gateway.
		v = at.isLive()
		for _, l := range org.Live.Down {
			if l.What == "Tool "+o.Name+"/"+t.Name {
				v = verdict{status.False, l.Reason, "it doesn't go live at the gateway, so nobody can use it"}
			}
		}
		for _, l := range org.Live.Left {
			if l.What == "Org "+o.Name || l.What == "Tool "+o.Name+"/"+t.Name {
				v = verdict{status.False, l.Reason, "the gateway's driver can't enforce it, and left out " + l.What}
				if l.Reason == "CredentialMissing" {
					// One message for all of these. The Tool's owner may not know which Secrets the platform has, or what's in one.
					v.message = "its key can't be used: a Platform admin hasn't made such a Secret for this Org, or the Secret has no such key"
				}
				break
			}
		}
	case org.Refused != nil && org.Refused.Policy == policyRef(cm) && (org.Deploying == nil || !org.Deploying.Full):
		v = org.Refused.verdict()
	}
	v = at.about(v)
	return status.Judged{Status: v.status, Reason: cmp.Or(v.reason, "Published"), Message: v.message}, nil
}
