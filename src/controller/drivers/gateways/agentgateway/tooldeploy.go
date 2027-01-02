package agentgateway

import (
	"cmp"
	"context"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// An Org's Tools share one backend. So a change of one Tool writes the object that all of them use, and Deploy takes care of three things:
//
//   - what's taken away goes first, and waits for no small gateway: takeAway;
//   - a Tool whose small gateway can't be written loses its place, and the others stay: withoutTools;
//   - what only moves to a new small gateway goes on at the old one until the new one has started: takeAway says for which it must wait.

// right is one operation of one Tool, and who may use it.
type right struct{ tool, name, may string }

var (
	// ruleForm is a rule as toolRule writes it. A quoted string there has no quote and no backslash inside.
	ruleForm   = regexp.MustCompile(`^mcp\.tool\.target == "([^"]+)" && mcp\.tool\.name in \[("[^"]+"(?:, "[^"]+")*)\] && (.+)$`)
	quotedForm = regexp.MustCompile(`"[^"]+"`)
)

var (
	rulesAt   = []string{"spec", "policies", "mcp", "authorization", "policy", "matchExpressions"}
	targetsAt = []string{"spec", "mcp", "targets"}
)

// rightsOf is every right that a backend gives, in the order of its rules. `all` is false if it has a rule that the driver didn't write in this form.
func rightsOf(backend *unstructured.Unstructured) (rights []right, all bool) {
	rules, _, err := unstructured.NestedStringSlice(backend.Object, rulesAt...)
	all = err == nil
	for _, rule := range rules {
		m := ruleForm.FindStringSubmatch(rule)
		if m == nil {
			all = false
			continue
		}
		for _, name := range quotedForm.FindAllString(m[2], -1) {
			rights = append(rights, right{m[1], name, m[3]})
		}
	}
	return rights, all
}

// and is the right for those whom both allow, in a rule that agentgateway takes. The two are for the same operation.
func (r right) and(other right) (right, bool) {
	// A deploy that's tried again finds what it wrote itself.
	if r.may == other.may || strings.HasSuffix(r.may, " && ("+other.may+")") {
		return r, true
	}
	r.may = "(" + r.may + ") && (" + other.may + ")"
	return r, len(toolRule(r.tool, []string{r.name}, r.may)) <= mostExpression
}

// setRights gives a backend these rights, and no others. The rights of one rule are next to each other, as rightsOf gives them.
func setRights(backend *unstructured.Unstructured, rights []right) {
	var rules []any
	for i := 0; i < len(rights); {
		first, names := rights[i], []string(nil)
		for ; i < len(rights) && rights[i].tool == first.tool && rights[i].may == first.may; i++ {
			// Two rules of the same agents, since one was too long, stay two.
			if len(names) > 0 && len(toolRule(first.tool, append(slices.Clone(names), rights[i].name), first.may)) > mostExpression {
				break
			}
			names = append(names, rights[i].name)
		}
		rules = append(rules, toolRule(first.tool, names, first.may))
	}
	if len(rules) == 0 {
		rules = []any{"false"} // agentgateway needs a rule, and without one it would allow each call
	}
	_ = unstructured.SetNestedSlice(backend.Object, rules, rulesAt...)
}

// serversOf is where a backend sends each Tool's calls.
func serversOf(backend *unstructured.Unstructured) map[string]any {
	out := map[string]any{}
	targets, _, _ := unstructured.NestedSlice(backend.Object, targetsAt...)
	for _, t := range targets {
		if t, ok := t.(map[string]any); ok {
			if name, _ := t["name"].(string); name != "" {
				out[name] = t["static"]
			}
		}
	}
	return out
}

// smallOf is the small gateway that a server is, or nothing.
func (s settings) smallOf(server any) string {
	t, _ := server.(map[string]any)
	host, _ := t["host"].(string)
	name, namespace, _ := strings.Cut(host, ".")
	if s.small.namespace == "" || namespace != s.small.namespace+".svc.cluster.local" {
		return ""
	}
	return name
}

// smallsOf is the small gateways that a backend sends calls to.
func (s settings) smallsOf(backend *unstructured.Unstructured) map[string]bool {
	out := map[string]bool{}
	for _, server := range serversOf(backend) {
		if n := s.smallOf(server); n != "" {
			out[n] = true
		}
	}
	return out
}

// takeAway takes from an Org's backend what the new one doesn't give, before anything else is written. `there` is the backend now. What's left
// goes on as it is until the new backend is written.
//
// A right goes if the new backend doesn't have it, or if its Tool's calls go to another place, which may be all that changed: nobody approves the old
// place any more. If the two backends give it to others, as with one more role or one agent less, those keep it whom both allow. A small gateway is the exception, if each call that the old one makes is approved now, with the same method, path and server.
// Then the Tool may stay there while the new one starts. If the driver can't tell, the right goes.
//
// It gives those new small gateways that the new backend must wait for, and what's there now.
func (d *Driver) takeAway(ctx context.Context, s settings, want, there *unstructured.Unstructured, deployments map[string]*unstructured.Unstructured) (now *unstructured.Unstructured, wait []string, err error) {
	if there == nil || marked(there.GetLabels(), want.GetLabels(), "") != nil {
		return there, nil, nil // nobody uses it yet, or put says whose it is
	}
	// 1. What may stay?
	was, all := rightsOf(there)
	kept, moves := d.keptRights(ctx, s, want, there, was, deployments)
	wait = slices.Sorted(maps.Keys(moves))
	if all && slices.Equal(kept, was) {
		return there, wait, nil
	}
	// 2. Write the backend with less.
	less := there.DeepCopy()
	less.SetLabels(want.GetLabels())
	setRights(less, kept)
	if rules, _, _ := unstructured.NestedSlice(less.Object, rulesAt...); len(rules) > mostExpressions {
		setRights(less, slices.DeleteFunc(kept, func(r right) bool { return !slices.Contains(was, r) }))
	}
	if !slices.ContainsFunc(slices.Collect(maps.Keys(s.smallsOf(want))), func(n string) bool { return !s.smallsOf(there)[n] }) {
		less = want // it waits for nothing, so one write does all
	}
	if err := d.put(ctx, less, there); err != nil {
		return there, wait, err
	}
	// 3. Read it again: the next write needs the newest version.
	now = object(agw, "AgentgatewayBackend")
	gctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	if err := d.kube.Get(gctx, client.ObjectKeyFromObject(want), now); apierrors.IsNotFound(err) {
		return nil, wait, nil
	} else if err != nil {
		return there, wait, asked(err, "to read the AgentgatewayBackend "+want.GetName())
	}
	return now, wait, nil
}

// keptRights is the rights of a backend that stay while the new one is on its way: those that both give. was is what it gives now. moves is the new
// small gateways that a Tool with such a right moves to.
func (d *Driver) keptRights(ctx context.Context, s settings, want, there *unstructured.Unstructured, was []right, deployments map[string]*unstructured.Unstructured) (kept []right, moves map[string]bool) {
	from, to := serversOf(there), serversOf(want)
	// The Tools whose calls go to the same place, or to a small gateway that makes the same calls.
	stays := map[string]bool{}
	for tool, server := range from {
		old, next := s.smallOf(server), s.smallOf(to[tool])
		switch {
		case to[tool] == nil:
		case reflect.DeepEqual(server, to[tool]):
			stays[tool] = true
		case old != "" && next != "" && d.callsStay(ctx, s, old, deployments[next]):
			stays[tool] = true
		}
	}
	is := map[string][]right{} // what the new backend gives, by Tool and operation
	next, _ := rightsOf(want)
	for _, r := range next {
		is[r.tool+"."+r.name] = append(is[r.tool+"."+r.name], r)
	}
	moves = map[string]bool{}
	for _, r := range was {
		if !stays[r.tool] {
			continue
		}
		for _, now := range is[r.tool+"."+r.name] {
			both, ok := r.and(now)
			if !ok {
				continue
			}
			kept = append(kept, both)
			if next := s.smallOf(to[r.tool]); next != "" && next != s.smallOf(from[r.tool]) {
				moves[next] = true
			}
		}
	}
	return kept, moves
}

// callsStay says whether each call that an old small gateway makes is one that the new one makes too.
func (d *Driver) callsStay(ctx context.Context, s settings, old string, next *unstructured.Unstructured) bool {
	if next == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	o := object("apps/v1", "Deployment")
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: s.small.namespace, Name: old}, o); err != nil {
		return false
	}
	// Without the annotation, `was` is empty, and no new one has that.
	was, is := o.GetAnnotations()[callsAnnotation], strings.Split(next.GetAnnotations()[callsAnnotation], ",")
	return !slices.ContainsFunc(strings.Split(was, ","), func(c string) bool { return !slices.Contains(is, c) })
}

// withoutTools takes the Tools with one of these small gateways, or one of these keys, out of an Org's backend. It's false if no Tool is left.
func (s settings) withoutTools(backend *unstructured.Unstructured, broken map[string]bool) bool {
	gone := map[string]bool{}
	for tool, server := range serversOf(backend) {
		if broken[s.smallOf(server)] || broken[keyAt(server)] {
			gone[tool] = true
		}
	}
	if len(gone) == 0 {
		return true
	}
	targets, _, _ := unstructured.NestedSlice(backend.Object, targetsAt...)
	targets = slices.DeleteFunc(targets, func(t any) bool { return gone[cmp.Or(text(t.(map[string]any)["name"]), "-")] })
	if len(targets) == 0 {
		return false
	}
	if len(targets) == 1 {
		delete(targets[0].(map[string]any), "condition") // agentgateway refuses one where there's only one server
	}
	_ = unstructured.SetNestedSlice(backend.Object, targets, targetsAt...)
	rights, _ := rightsOf(backend)
	setRights(backend, slices.DeleteFunc(rights, func(r right) bool { return gone[r.tool] }))
	return true
}
