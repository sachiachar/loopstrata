package loops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// AccessPolicy accepts a version of an Org's policy if the gateways can enforce all of it, and keeps it in policy-<org>. That's the policy in
// force: everything else reads the record, and never the AccessPolicy. docs/CONTROLLER.md#accesspolicy.
//
// The record has the uid of each Agent and Tool that the version names, the host and actsAs of each Tool, and the effect and the backend's name
// of each of its operations. It changes only when the spec of the policy changes. So an object that's made again, or made later, gets no right
// until the security owner changes the policy. Nor does an operation that's added later, or that changes its effect or its name at the backend.
// Nor does a Tool whose actsAs changes: it decides whose data a call reaches.
//
// The gateways' records and the statuses of Tools and Agents wake no loop. So it looks again every 30 s, and every 10 s until the version is
// Published.
var AccessPolicy = engine.For(accessPolicy, &v1alpha1.Platform{}, &v1alpha1.Org{}, &v1alpha1.Agent{}, &v1alpha1.Tool{}, &v1alpha1.Model{}, &v1alpha1.EgressProfile{})

const (
	// mostPolicy is the size of a policy's spec, in bytes of JSON: docs/CONTROLLER.md#what-it-stores.
	mostPolicy = 400 << 10
	// mostRecord is what an Org's record at a gateway may need. A ConfigMap holds 1 MiB, and the rest is for what the estimate leaves out.
	mostRecord = 1<<20 - 64<<10
	// mostListed is the longest list in a status: the schema's maxItems.
	mostListed = 256
)

func accessPolicy(ctx context.Context, k *engine.Kit, p *v1alpha1.AccessPolicy) (time.Duration, error) {
	// The Org is read before the World, and compared with the API server's before a write. If it's the same there, the World had it too.
	o, platform := &v1alpha1.Org{}, &v1alpha1.Platform{}
	noOrg := k.Get(ctx, types.NamespacedName{Name: p.Namespace}, o)
	if err := errors.Join(client.IgnoreNotFound(noOrg), client.IgnoreNotFound(k.Get(ctx, types.NamespacedName{Name: "default"}, platform))); err != nil {
		return 0, err
	}
	world, err := k.World(ctx)
	if err != nil {
		return 0, err
	}
	judged, others, err := engine.CheckIn(world, p)
	if err != nil {
		return 0, err
	}
	after := p.DeepCopyObject().(*v1alpha1.AccessPolicy)
	after.Status = v1alpha1.AccessPolicyStatus{StatusHead: after.Status.StatusHead}
	if noOrg != nil {
		judged.False("Enforceable", "NotAnOrg", "namespace "+p.Namespace+" is not an Org")
		return idleLooks, k.WriteStatus(ctx, p, after, judged)
	}

	// What the present spec asks: whether it can be enforced, and which names lead nowhere.
	spec, size, err := specOf(p)
	if err != nil {
		return 0, err
	}
	if size > mostPolicy {
		judged.False("Enforceable", "TooLarge", fmt.Sprintf("the policy has %d KiB, and may have %d KiB", (size+1023)>>10, mostPolicy>>10))
	}
	after.Status.Unenforceable = unenforceable(platform, o, spec)
	for _, f := range others {
		if f.Reason != "Withheld" { // that has a field of its own, for the version in force
			after.Status.Unknown = append(after.Status.Unknown, f.Message)
		}
	}
	after.Status.Unknown = listed(after.Status.Unknown)

	// The version in force.
	cm, inForce, err := policyOf(ctx, k, o)
	if e, notOurs := errors.AsType[*drivers.Error](err); notOurs {
		judged.False("Enforceable", e.Reason, e.Message)
		return idleLooks, k.WriteStatus(ctx, p, after, judged)
	} else if err != nil {
		return 0, err
	}
	labels := map[string]string{engine.OwnerLabel: string(o.UID)}
	if inForce == nil {
		held, err := heldPolicy(ctx, k, o, spec)
		if err != nil {
			return 0, err
		}
		if held != nil {
			if same, err := isCurrent(ctx, k, o, p); err != nil || !same {
				return time.Second, err
			}
			if cm, err = keep(ctx, k, cm, policyName(o.Name), labels, held); err != nil {
				return 0, err
			}
			inForce = decodePolicy(cm.Data[recordKey])
		}
	}
	published := publishedIn(world, o.Name)
	if _, wrong := judged["Enforceable"]; !wrong && (inForce == nil || hashOf(inForce.Spec) != hashOf(spec)) {
		// A stale copy in memory must write nothing: an Org that's gone, or a policy that's changed since.
		if same, err := isCurrent(ctx, k, o, p); err != nil || !same {
			return time.Second, err
		}
		record, tools, err := accepted(ctx, k, o, p, spec)
		if err != nil {
			return 0, err
		}
		if needs := recordSize(o, record, tools, published); needs > mostRecord {
			judged.False("Enforceable", "TooLarge", fmt.Sprintf("the policy and its rules, with each set written out for each agent, need up to %d KiB in a gateway's record, and may need %d KiB",
				(needs+1023)>>10, mostRecord>>10))
		} else if cm, err = keep(ctx, k, cm, policyName(o.Name), labels, record); err != nil {
			return 0, err
		} else {
			inForce = record
		}
	}

	var notes []string
	if inForce != nil {
		if notes, err = describe(ctx, k, o, inForce, world, published, &after.Status); err != nil {
			return 0, err
		}
	}
	if _, wrong := judged["Enforceable"]; wrong {
		switch {
		case inForce == nil:
			judged.False("Enforceable", "", "no version is in force, so nothing is granted")
		case hashOf(inForce.Spec) == hashOf(spec):
			judged.False("Enforceable", "", "this version was accepted before, and stays in force: its hash is "+inForce.Hash)
		default:
			judged.False("Enforceable", "", "the version that was accepted before stays in force: its hash is "+inForce.Hash)
		}
		for _, note := range notes {
			judged.False("Enforceable", "", "of the version in force: "+note)
		}
		return deployLooks, k.WriteStatus(ctx, p, after, judged)
	}
	judged["Enforceable"] = status.Judged{Status: status.True, Reason: "Enforceable", Message: strings.Join(notes, "; ")}

	if judged["Published"], err = policyPublished(ctx, k, platform, o, policyRef(cm)); err != nil {
		return 0, err
	}
	judged.True(status.Ready)
	again := deployLooks
	if judged["Published"].Status == status.True {
		again = idleLooks
	}
	return again, k.WriteStatus(ctx, p, after, judged)
}

// --- the record ---

// policyRecord is policy-<org>, as docs/AGENT-PROXY.md#who-may-use-an-agent has it.
type policyRecord struct {
	Format int       `json:"format"`
	OrgUID types.UID `json:"orgUid"`
	// Hash is of the rest: the spec, the agents and the tools. The gateways' records name a policy by another hash: see policyRef.
	Hash   string                  `json:"hash"`
	Agents map[string]types.UID    `json:"agents"`
	Tools  map[string]acceptedTool `json:"tools"`
	Spec   map[string]any          `json:"spec"`
}

// acceptedTool is a Tool as the security owner approved it: its backend's host, whose identity the backend sees, and each operation that it
// had. The host is empty for a backend without an address, such as a Knowledge's. Without actsAs or operations, none is granted.
type acceptedTool struct {
	UID        types.UID                    `json:"uid"`
	Host       string                       `json:"host"`
	ActsAs     string                       `json:"actsAs"`
	Operations map[string]acceptedOperation `json:"operations"`
}

// actsAsOf is whose identity a Tool's backend sees. The API server writes the default, user, and the checks read it so too.
func actsAsOf(t *v1alpha1.Tool) string { return cmp.Or(t.Spec.ActsAs, "user") }

// addressOf is the address of a Tool's backend. It's empty for a backend without one, such as a Knowledge's.
func addressOf(t *v1alpha1.Tool) string {
	if b := t.Spec.Backend; b.OpenAPI != nil {
		return b.OpenAPI.URL
	} else if b.MCP != nil {
		return b.MCP.URL
	}
	return ""
}

// movedFrom says whether a Tool's backend has another host than the one that was accepted, or now has an address where it had none, or none
// where it had one.
func movedFrom(t *v1alpha1.Tool, host string) bool {
	return !strings.EqualFold(hostOf(addressOf(t)), host)
}

// acceptedOperation is what an operation did when the security owner approved it: its effect, and its name at the backend. Its owner writes
// both. With either changed, the same grant would do something else.
type acceptedOperation struct {
	Effect      string `json:"effect"`
	BackendName string `json:"backendName"`
}

func operationOf(name string, about v1alpha1.ToolOperation) acceptedOperation {
	return acceptedOperation{Effect: about.Effect, BackendName: cmp.Or(about.BackendName, name)}
}

func policyName(org string) string { return "policy-" + org }

// policyRef is how the gateways' records name the record in a ConfigMap: the hash of all of it.
func policyRef(cm *corev1.ConfigMap) string { return hashOf(json.RawMessage(cm.Data[recordKey])) }

// policyOf reads policy-<org>. The ConfigMap is nil if there's none, and the record is nil if it can't be read. One with another Org's uid or
// mark, or none, is NotOurs: the caller neither uses nor changes it.
func policyOf(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (*corev1.ConfigMap, *policyRecord, error) {
	cm := &corev1.ConfigMap{}
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: k.Namespace, Name: policyName(o.Name)}, cm); apierrors.IsNotFound(err) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	what := "ConfigMap " + cm.Name
	if err := engine.Ours(cm, o.UID, what); err != nil {
		return nil, nil, err
	}
	r := decodePolicy(cm.Data[recordKey])
	if r != nil && r.OrgUID != o.UID {
		return nil, nil, drivers.NotOurs(what, o.UID)
	}
	return cm, r, nil
}

// decodePolicy is nil for what isn't JSON, and for another format. Numbers stay as they're written, so that a spec that's read back is the
// same as the one that was accepted.
func decodePolicy(raw string) *policyRecord {
	r := &policyRecord{}
	if !json.Valid([]byte(raw)) || exactly([]byte(raw), r) != nil || r.Format != 1 {
		return nil
	}
	return r
}

func exactly(b []byte, into any) error {
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	return d.Decode(into)
}

// specOf is the policy's spec as decoded JSON, and its size.
func specOf(p *v1alpha1.AccessPolicy) (spec map[string]any, size int, err error) {
	b, err := json.Marshal(p.Spec)
	if err != nil {
		return nil, 0, err
	}
	err = exactly(b, &spec)
	return spec, len(b), err
}

// isCurrent says whether the API server has the Org and the policy as the loop read them. If not, their own change wakes the loop.
func isCurrent(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, p *v1alpha1.AccessPolicy) (bool, error) {
	same := func(live, read client.Object) bool {
		return live.GetUID() == read.GetUID() && live.GetGeneration() == read.GetGeneration() && live.GetDeletionTimestamp().IsZero()
	}
	org, policies := &v1alpha1.Org{}, &v1alpha1.AccessPolicyList{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(o), org); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if err := k.Live.List(ctx, policies, client.InNamespace(p.Namespace)); err != nil {
		return false, err
	}
	return same(org, o) && slices.ContainsFunc(policies.Items, func(live v1alpha1.AccessPolicy) bool { return live.Name == p.Name && same(&live, p) }), nil
}

// accepted is the record of a version that's accepted now, and its Tools. A name that leads nowhere isn't in it, and isn't added later. The
// API server is asked, and not the copy in memory, so that a uid is never one of an object that's gone.
func accepted(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, p *v1alpha1.AccessPolicy, spec map[string]any) (*policyRecord, []v1alpha1.Tool, error) {
	agents, tools := &v1alpha1.AgentList{}, &v1alpha1.ToolList{}
	if err := errors.Join(k.Live.List(ctx, agents, client.InNamespace(o.Name)), k.Live.List(ctx, tools, client.InNamespace(o.Name))); err != nil {
		return nil, nil, err
	}
	r := &policyRecord{Format: 1, OrgUID: o.UID, Agents: map[string]types.UID{}, Tools: map[string]acceptedTool{}, Spec: spec}
	for _, a := range agents.Items {
		if _, named := p.Spec.Agents[a.Name]; named {
			r.Agents[a.Name] = a.UID
		}
	}
	named, approved := toolsNamed(p.Spec), []v1alpha1.Tool(nil)
	for _, t := range tools.Items {
		if !named[t.Name] {
			continue
		}
		operations := map[string]acceptedOperation{}
		for op, about := range t.Spec.Operations {
			operations[op] = operationOf(op, about)
		}
		r.Tools[t.Name] = acceptedTool{UID: t.UID, Host: hostOf(addressOf(&t)), ActsAs: actsAsOf(&t), Operations: operations}
		approved = append(approved, t)
	}
	r.Hash = hashOf(map[string]any{"spec": r.Spec, "agents": r.Agents, "tools": r.Tools})
	return r, approved, nil
}

// toolsNamed is each Tool that a policy names anywhere. An operation is `<tool>.<operation>`, and neither has a dot.
func toolsNamed(s v1alpha1.AccessPolicySpec) map[string]bool {
	named := map[string]bool{}
	for op := range operationsNamed(s) {
		tool, _, _ := strings.Cut(op, ".")
		named[tool] = true
	}
	return named
}

func operationsNamed(s v1alpha1.AccessPolicySpec) map[string]bool {
	named := map[string]bool{}
	add := func(operations ...string) {
		for _, op := range operations {
			named[op] = true
		}
	}
	for _, g := range s.Agents {
		add(g.Tools...)
	}
	for _, g := range s.Sets {
		add(g.Tools...)
	}
	for _, g := range s.Services {
		add(g.Tools...)
	}
	for op := range s.Roles {
		add(op)
	}
	for op := range s.Approvals {
		add(op)
	}
	return named
}

// recordSize is how much an Org's record at a gateway may need for a version: live-<org>--<provider> holds a policy twice, and the rules of each
// part twice. A set of few bytes can be written out for each of many agents. A record that doesn't fit would stop that gateway for every Org.
func recordSize(o *v1alpha1.Org, r *policyRecord, tools []v1alpha1.Tool, published map[string]string) int {
	forModels, forTools, effects := drivers.Rules{}, drivers.Rules{}, r.effects(tools, published)
	for name, uid := range r.Agents {
		rights := r.rightsOf(name, effects)
		id := string(o.UID) + string(uid) // the client's id isn't known yet
		forModels.Agents = append(forModels.Agents, drivers.Rights{Name: name, UID: uid, Client: id, Models: rights.Models})
		forTools.Agents = append(forTools.Agents, drivers.Rights{Name: name, UID: uid, Client: id, Operations: rights.Tools})
	}
	for _, t := range tools {
		if t.Spec.Backend.OpenAPI != nil {
			forTools.Tools = append(forTools.Tools, asRendered(&t, slices.Collect(maps.Keys(t.Spec.Operations))))
		}
	}
	size := 0
	for _, part := range []any{r, r.Spec["roles"], forModels, forTools} {
		b, _ := json.Marshal(part)
		size += 2 * len(b)
	}
	return size + 2*(leftRoom(forModels)+leftRoom(forTools))
}

// heldPolicy is for an Org whose policy-<org> is lost: the record that a gateway's record of the Org holds. It's nil if none does. One with the
// present spec comes first, so that its uids stay. The same spec can have been accepted twice, with other uids, hosts, actsAs or operations.
// Nobody knows which acceptance was the last, so if the records with the present spec differ, it's nil. Without one, it's the one that went
// live last. If the newest at two gateways differ, nobody knows which that is, and the older one could give back a right that the other took
// away. Then it's nil too.
func heldPolicy(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, spec map[string]any) (json.RawMessage, error) {
	list := &corev1.ConfigMapList{}
	if err := k.Live.List(ctx, list, client.InNamespace(k.Namespace), client.MatchingLabels{engine.OwnerLabel: string(o.UID)}); err != nil {
		return nil, err
	}
	present, newest := map[string]json.RawMessage{}, map[string]json.RawMessage{} // by their text
	for _, cm := range list.Items {
		r := orgRecordIn(&cm, o, cm.Labels[gatewayLabel])
		if r == nil {
			continue
		}
		for ref, raw := range r.Policies {
			p := decodePolicy(string(raw))
			if p == nil || p.OrgUID != o.UID {
				continue
			}
			if hashOf(p.Spec) == hashOf(spec) {
				present[string(raw)] = raw
			}
			if ref == r.Newest {
				newest[string(raw)] = raw
			}
		}
	}
	only := func(held map[string]json.RawMessage) json.RawMessage {
		for _, raw := range held {
			if len(held) == 1 {
				return raw
			}
		}
		return nil
	}
	if len(present) > 0 {
		return only(present), nil
	}
	return only(newest), nil
}

// approves says whether the policy in force approved a Tool as it is now. If not, it gives the reason of the Tool's Published. The message names
// each cause: another host, and another actsAs.
func (r *policyRecord) approves(t *v1alpha1.Tool) (reason, message string) {
	const so = "The security owner approves it by changing the AccessPolicy"
	want, named := r.Tools[t.Name]
	switch {
	case !named:
		return "NotApproved", "the AccessPolicy in force doesn't have this Tool: it doesn't name it, or the Tool wasn't there when it was accepted. " + so
	case want.UID != t.UID:
		return "NewOwner", "the AccessPolicy in force approved an earlier Tool of this name. The security owner approves this one by changing the AccessPolicy"
	}
	var why []string
	if movedFrom(t, want.Host) {
		why = append(why, fmt.Sprintf("the AccessPolicy in force approved the host %q, and the Tool has another", want.Host))
	}
	if want.ActsAs == "" {
		why = append(why, "the AccessPolicy in force was accepted without whose identity the Tool's backend sees")
	} else if want.ActsAs != actsAsOf(t) {
		why = append(why, fmt.Sprintf("the AccessPolicy in force approved the Tool with actsAs %s, and it has actsAs %s", want.ActsAs, actsAsOf(t)))
	}
	if len(why) == 0 {
		return "", ""
	}
	return "NotApproved", strings.Join(why, ". ") + ". Nobody gets its operations. " + so
}

// unaccepted is the operations of a Tool that nobody gets, each with why: the version in force was accepted without it, or with another effect or
// name at the backend. Its owner could otherwise widen a grant: a set grants `read`, and not `irreversible`, and a `read` operation could call
// another one of the backend.
func (r *policyRecord) unaccepted(t *v1alpha1.Tool) []string {
	var out []string
	for _, op := range slices.Sorted(maps.Keys(t.Spec.Operations)) {
		was, now := r.Tools[t.Name].Operations[op], operationOf(op, t.Spec.Operations[op])
		if was.Effect == "" {
			out = append(out, op+" (it wasn't there)")
			continue
		}
		var why []string
		if was.Effect != now.Effect {
			why = append(why, "its effect was "+was.Effect+", and is "+now.Effect)
		}
		if was.BackendName != now.BackendName {
			why = append(why, "its name at the backend was "+was.BackendName+", and is "+now.BackendName)
		}
		if len(why) > 0 {
			out = append(out, op+" ("+strings.Join(why, "; ")+")")
		}
	}
	return out
}

// effects is each operation that counts for the version in force, with its effect. Its Tool is the one that was approved, and the operation has
// the effect and the backend's name that were accepted. Those in `published`, of a Knowledge and a Memory, are fixed, so the record needs none.
func (r *policyRecord) effects(tools []v1alpha1.Tool, published map[string]string) map[string]string {
	out := map[string]string{}
	for _, t := range tools {
		if wrong, _ := r.approves(&t); wrong != "" {
			continue
		}
		for op, about := range t.Spec.Operations {
			if was := r.Tools[t.Name].Operations[op]; was.Effect != "" && was == operationOf(op, about) {
				out[t.Name+"."+op] = was.Effect
			}
		}
	}
	maps.Copy(out, published)
	return out
}

// rightsOf is an agent's rights in the version in force. An operation that isn't in effects is granted to nobody, also if it's listed under the
// agent.
func (r *policyRecord) rightsOf(agent string, effects map[string]string) checks.Rights {
	rights := checks.RightsOf(r.Spec, agent, func(op string) string { return effects[op] })
	rights.Tools = slices.DeleteFunc(rights.Tools, func(op string) bool { return effects[op] == "" })
	return rights
}

// --- the status ---

// unenforceable is each setting that a gateway of the Org can't enforce, with its driver.
func unenforceable(platform *v1alpha1.Platform, o *v1alpha1.Org, spec map[string]any) []string {
	var out []string
	cat := catalogue.Drivers()
	for _, feature := range checks.Needs(spec, limitsOf(o)) {
		f := cat.Features[feature]
		for _, part := range f.Parts {
			driver := platform.Spec.Providers[gatewayFor(platform, o, part)].Driver
			if d, known := cat.Drivers[driver]; known && slices.Contains(d.Parts, part) && !slices.Contains(d.Features, feature) {
				out = append(out, f.Asks+": "+driver)
			}
		}
	}
	return listed(out)
}

// listed is a list for a status: in order, each once, and no longer than the schema allows. A status that the API server refuses would leave
// the old one there.
func listed(s []string) []string {
	s = slices.Compact(slices.Sorted(slices.Values(s)))
	if len(s) > mostListed {
		s = append(s[:mostListed-1:mostListed-1], fmt.Sprintf("and %d more", len(s)-mostListed+1))
	}
	return s
}

// publishedIn is the operations that the Org's Knowledges and Memories publish, with their effects. No Org's team can change these.
func publishedIn(world []checks.Resource, org string) map[string]string {
	theirs := slices.DeleteFunc(slices.Clone(world), func(r checks.Resource) bool {
		return r.Org() != org || (r.Kind() != "Knowledge" && r.Kind() != "Memory")
	})
	out := map[string]string{}
	for id, op := range checks.Operations(theirs) {
		out[id.Name] = op.Effect
	}
	return out
}

// describe writes the version in force in the status. An agent is there only if it's the one that was accepted: another of its name has no
// rights. The notes name all that the version names and doesn't grant, and say what the status has no room for.
func describe(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, r *policyRecord, world []checks.Resource, published map[string]string, out *v1alpha1.AccessPolicyStatus) (notes []string, err error) {
	agents, tools := &v1alpha1.AgentList{}, &v1alpha1.ToolList{}
	if err := errors.Join(k.List(ctx, agents, client.InNamespace(o.Name)), k.List(ctx, tools, client.InNamespace(o.Name))); err != nil {
		return nil, err
	}
	effects := r.effects(tools.Items, published)
	if notes, err = r.notGranted(agents.Items, tools.Items, published); err != nil {
		return nil, err
	}
	out.Hash = r.Hash
	granted, _ := r.Spec["agents"].(map[string]any)
	var cut []string
	for _, a := range agents.Items {
		if _, named := granted[a.Name]; !named || r.Agents[a.Name] != a.UID {
			continue
		}
		rights := r.rightsOf(a.Name, effects)
		short := func(s []string) []string {
			if len(s) > mostListed {
				cut = append(cut, a.Name)
				return s[:mostListed]
			}
			return s
		}
		if out.Agents == nil {
			out.Agents = map[string]v1alpha1.AccessPolicyStatusAgent{}
		}
		out.Agents[a.Name] = v1alpha1.AccessPolicyStatusAgent{Tools: short(rights.Tools), Models: short(rights.Models), Egress: short(rights.Egress)}
	}
	// A set doesn't grant what was irreversible when the policy was accepted, and not what is now.
	now := checks.Operations(world)
	for _, w := range checks.Withheld(r.Spec, func(op string) string {
		tool, name, _ := strings.Cut(op, ".")
		if _, fixed := published[op]; !fixed && r.Tools[tool].Operations[name].Effect == "irreversible" {
			return "irreversible"
		}
		return now[checks.OperationID{Org: o.Name, Name: op}].Effect
	}) {
		out.Withheld = append(out.Withheld, w[0]+": "+w[1])
	}
	out.Withheld = listed(out.Withheld)
	if len(cut) > 0 {
		notes = append(notes, fmt.Sprintf("status.agents has only the first %d of a list for: %s", mostListed, strings.Join(slices.Compact(slices.Sorted(slices.Values(cut))), ", ")))
	}
	return notes, nil
}

// notGranted names each Agent, Tool and operation that the version in force names, and that gets nothing until the policy changes: it wasn't
// there when the version was accepted, or it isn't as it was. One that appeared since is named too: `status.unknown` doesn't have it any more.
func (r *policyRecord) notGranted(agents []v1alpha1.Agent, tools []v1alpha1.Tool, published map[string]string) (notes []string, err error) {
	b, err := json.Marshal(r.Spec)
	if err != nil {
		return nil, err
	}
	var spec v1alpha1.AccessPolicySpec
	if err := json.Unmarshal(b, &spec); err != nil {
		return nil, err
	}
	note := func(what, so string, names []string) {
		if len(names) > 0 {
			notes = append(notes, what+so+" until it changes: "+strings.Join(slices.Compact(slices.Sorted(slices.Values(names))), ", "))
		}
	}
	const missing, again = " weren't there when the policy was accepted", " were made again after the policy was accepted"
	const nothing, nobody = ", and get nothing", ", and nobody gets them"

	var noAgents, newAgents, noTools, newTools, moved, actsAs, noOps, changed, renamed []string
	for name := range spec.Agents {
		if _, there := r.Agents[name]; !there {
			noAgents = append(noAgents, name)
		}
	}
	for _, a := range agents {
		if was, there := r.Agents[a.Name]; there && was != a.UID {
			newAgents = append(newAgents, a.Name)
		}
	}
	now := map[string]*v1alpha1.Tool{}
	for i := range tools {
		now[tools[i].Name] = &tools[i]
	}
	for op := range operationsNamed(spec) {
		if _, fixed := published[op]; fixed {
			continue
		}
		tool, name, _ := strings.Cut(op, ".")
		was, there := r.Tools[tool]
		if !there {
			noTools = append(noTools, tool)
		}
		before := was.Operations[name]
		if before.Effect == "" {
			noOps = append(noOps, op)
		}
		t := now[tool]
		if !there || t == nil {
			continue
		}
		if reason, _ := r.approves(t); reason == "NewOwner" {
			newTools = append(newTools, tool)
		} else if reason != "" {
			if movedFrom(t, was.Host) {
				moved = append(moved, tool)
			}
			if was.ActsAs != actsAsOf(t) {
				actsAs = append(actsAs, fmt.Sprintf("%s (was %s, is %s)", tool, cmp.Or(was.ActsAs, "not recorded"), actsAsOf(t)))
			}
		} else if about, is := t.Spec.Operations[name]; is && before.Effect != "" {
			after := operationOf(name, about)
			if after.Effect != before.Effect {
				changed = append(changed, op+" (was "+before.Effect+", is "+after.Effect+")")
			}
			if after.BackendName != before.BackendName {
				renamed = append(renamed, op+" (was "+before.BackendName+", is "+after.BackendName+")")
			}
		}
	}
	note("these Agents"+missing, nothing, noAgents)
	note("these Agents"+again, nothing, newAgents)
	note("these Tools"+missing, nobody, noTools)
	note("these Tools"+again, nobody, newTools)
	note("these Tools have another host than the policy was accepted with", nobody, moved)
	note("these Tools have another actsAs than the policy was accepted with", nobody, actsAs)
	note("these operations"+missing, nobody, noOps)
	note("these operations have another effect than the policy was accepted with", nobody, changed)
	note("these operations have another name at the backend than the policy was accepted with", nobody, renamed)
	return notes, nil
}

// policyPublished says whether each gateway of the Org has the record with this name live.
func policyPublished(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, ref string) (status.Judged, error) {
	var said []verdict
	for _, part := range gatewayParts {
		at, err := atGateway(ctx, k, platform, o, part)
		if err != nil {
			return status.Judged{}, err
		}
		if at == nil {
			continue // neither the Platform nor the Org uses a gateway for it
		}
		org, v := at.org, at.waiting(platform)
		again := org.Deploying != nil && org.Deploying.Full && org.Deploying.Policy == ref
		switch {
		case at.wrong != nil:
			v = *at.wrong
		case org.Refused != nil && org.Refused.Policy == ref && !again:
			v = org.Refused.verdict()
		case org.Live != nil && org.Live.Policy == ref && org.Live.Full: // if not, only what a change takes away was deployed
			v = at.isLive()
			if left := org.Live.Left; len(left) > 0 {
				v = verdict{status.False, left[0].Reason, "the gateway's driver can't enforce all of it, and left out " + leftNames(left)}
			}
		}
		said = append(said, at.about(v))
	}
	if len(said) == 0 {
		return status.Judged{Status: status.False, Reason: "NoProvider", Message: "neither the Platform nor the Org uses a gateway, so nothing enforces the policy"}, nil
	}
	out := sum(said)
	if out.Status == status.True {
		out.Reason = "Published"
	}
	return out, nil
}

// --- what the gateways' records say ---

// orgAt is what's known of an Org at its gateway for one part, from the records of the gateways' loop.
type orgAt struct {
	provider, part string
	org            orgPart     // empty if the gateway has nothing of the Org's
	gateway        gatewayPart // the same for the gateway itself
	wrong          *verdict    // why the Org gets no rights there, whatever the records say
}

// orgRecordIn is an Org's record at a gateway. It's nil if the ConfigMap has none that can be used.
func orgRecordIn(cm *corev1.ConfigMap, o *v1alpha1.Org, provider string) *orgRecord {
	var r orgRecord
	if provider == "" || cm.Name != orgRecordName(o.Name, provider) || engine.Ours(cm, o.UID, cm.Name) != nil || !read(cm, &r) ||
		r.Format != 1 || r.OrgUID != o.UID || r.Provider != provider {
		return nil
	}
	return &r
}

// atGateway reads them. It's nil if the Org uses no gateway for the part. The gateways' loop writes the records, and this only reads: a policy
// or a Tool is Published only once that loop saw it live on each copy.
func atGateway(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, part string) (*orgAt, error) {
	at := &orgAt{provider: gatewayFor(platform, o, part), part: part}
	if at.provider == "" {
		return nil, nil
	}
	no := func(is, reason, message string) (*orgAt, error) {
		at.wrong = &verdict{is, reason, message}
		return at, nil
	}
	about, there := platform.Spec.Providers[at.provider]
	if !there {
		return no(status.False, "NotFound", "it isn't one of the Platform's providers")
	}
	if d := k.Drivers[about.Driver]; d == nil {
		return no(status.False, "DriverNotFound", "this program has no driver "+about.Driver)
	} else if _, is := d.(drivers.Gateway); !is {
		return no(status.False, "WrongPart", "this program's driver "+about.Driver+" can't deploy a gateway")
	}
	identity := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity)
	if _, is := k.Drivers[platform.Spec.Providers[identity].Driver].(drivers.Tokens); !is {
		return no(status.False, "NotSupported", "the driver of the identity provider "+identity+" can't say how a gateway knows the Org's tokens")
	}
	if o.Status.Scopes["identity"] == "" {
		return no(status.Unknown, "Deploying", "the Org has no place at its identity provider yet, so it gets no rights")
	}

	cm := &corev1.ConfigMap{}
	key := types.NamespacedName{Namespace: k.Namespace, Name: orgRecordName(o.Name, at.provider)}
	if err := k.Live.Get(ctx, key, cm); err == nil {
		if engine.Ours(cm, o.UID, cm.Name) != nil {
			return no(status.Unknown, "Deploying", "it waits until nothing of an earlier Org of this name is live")
		}
		if r := orgRecordIn(cm, o, at.provider); r != nil {
			at.org = or(r.Parts[part])
		}
	} else if !apierrors.IsNotFound(err) {
		return nil, err
	}
	cm = &corev1.ConfigMap{}
	key.Name = gatewayRecordName(at.provider)
	if err := k.Live.Get(ctx, key, cm); err == nil {
		var r gatewayRecord
		if read(cm, &r) && r.Format == 1 && r.Provider == at.provider {
			at.gateway = or(r.Parts[part])
		}
	} else if !apierrors.IsNotFound(err) {
		return nil, err
	}
	if to := at.gateway.Target; to != nil && !to.same(targetOf(about)) {
		return no(status.Unknown, "Deploying", "the provider's driver or settings changed, and the new place has no rights yet")
	}
	return at, nil
}

// leftNames is what was left out, each with its reason, and no more than 20.
func leftNames(all []left) string {
	const most = 20
	var out []string
	for i, l := range all {
		if i == most {
			out = append(out, fmt.Sprintf("and %d more", len(all)-most))
			break
		}
		out = append(out, l.What+" ("+l.Reason+")")
	}
	return strings.Join(out, ", ")
}

// isLive is the verdict on what the live configuration has.
func (at *orgAt) isLive() verdict {
	if l := at.gateway.Live; l != nil && l.Guess {
		return verdict{status.True, "", "the driver can't tell which configuration each copy uses, so this is a guess"}
	}
	return verdict{status.True, "", ""}
}

// waiting is the verdict on what the live configuration doesn't have yet. What the driver said of the whole configuration isn't in it: that can
// name another Org's objects. The Platform's condition has it.
func (at *orgAt) waiting(platform *v1alpha1.Platform) verdict {
	const see = ". The Platform's GatewaysDeployed says why"
	if f := at.gateway.Failed; f != nil {
		return verdict{status.False, f.Reason, "the gateway takes no new configuration" + see}
	}
	if d := at.gateway.Deploying; d != nil && now().Sub(d.Since) >= notLiveAfter {
		return verdict{status.False, "NotLive", fmt.Sprintf("the configuration isn't live %s after the deploy", notLiveAfter) + see}
	}
	if known, err := answers(platform, at.provider); known && err != nil {
		e := asError(err)
		return verdict{status.False, e.Reason, e.Message}
	}
	return deployingMessage("the live configuration doesn't have it yet")
}

// about names the gateway in a verdict's message, if it has one.
func (at *orgAt) about(v verdict) verdict {
	if v.message != "" {
		v.message = "provider " + at.provider + ", part " + at.part + ": " + v.message
	}
	return v
}
