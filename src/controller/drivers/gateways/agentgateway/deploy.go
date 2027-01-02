package agentgateway

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// atOnce is the most calls to the API server that a deploy makes at the same time, and pageOf the most objects in one answer to a list.
const (
	atOnce = 16
	pageOf = 500
)

// Deploy makes the driver's objects of this provider and part in the Gateway's namespace those of the configuration. It lists what's there, and
// writes only what differs. It doesn't wait for the copies: Live says when they have it.
//
// The order is what makes it safe. Each step has a method of rollout, with the reason:
//
//  1. removeOld           remove what the configuration doesn't have
//  2. writeKeys           write the keys. For Tools, also take away what the Org's shared backend shouldn't give any more
//  3. writeSmallGateways  write the small gateways, and leave out each Tool whose own can't be written
//  4. writeRules          write backends, then policies, then routes
//  5. removeReplaced      remove old keys and old small gateways
//  6. writeProbes         write the routes that tell the new hash
//
// Two things follow from it:
//
//   - A right that's taken away goes first. So it also goes when a later write fails, or when the time that the loop gives a deploy is over. The loop
//     then sends the same configuration again, and each deploy goes on where the last one stopped.
//   - The new hash comes last, and only if all else succeeded. Until then, each copy answers with the hash before, and Live doesn't say `all`.
//
// An object of a wanted name without the driver's labels stays as it is: that's NotOurs, and the routes of its owner aren't written, so nothing
// reaches what another owner set up. An object of the driver's with the mark of an earlier owner of that name, such as a Model made again, is
// removed, and written again at the next deploy.
func (d *Driver) Deploy(ctx context.Context, p drivers.Provider, r drivers.Rendered) error {
	s, err := settingsOf(p)
	if err != nil {
		return err
	}
	objects, err := readObjects(s, p, r)
	if err != nil {
		return err
	}
	there, err := d.list(ctx, s, p.Name, r.Part)
	if err != nil {
		return err
	}
	gw, _ := url.Parse(p.URL)
	o := &rollout{d: d, s: s, p: p, r: r, gw: gw, objects: objects, there: there,
		failed: map[string]bool{}, noKey: map[string]bool{}, waitFor: map[string][]string{}, small: map[string]bool{}}

	o.removeOld(ctx)
	o.writeKeys(ctx)
	o.writeSmallGateways(ctx)
	o.writeRules(ctx)
	o.removeReplaced(ctx)
	if o.first != nil {
		return o.first // the hash stays the one before
	}
	return o.writeProbes(ctx)
}

// readObjects reads a configuration, and refuses one that this driver didn't render for this provider and part.
func readObjects(s settings, p drivers.Provider, r drivers.Rendered) ([]*unstructured.Unstructured, error) {
	var objects []*unstructured.Unstructured
	if err := json.Unmarshal(r.Config, &objects); err != nil {
		return nil, &drivers.Error{Reason: "NotSupported", Message: "the configuration isn't one that this driver rendered"}
	}
	for _, o := range objects {
		namespace := s.namespace
		if isSmall(o) {
			namespace = cmp.Or(s.small.namespace, "-")
		}
		_, known := rank[o.GetKind()]
		misnamed := isSmall(o) && o.GetLabels()[smallLabel] != o.GetName()
		if !known || o.GetNamespace() != namespace || misnamed || !ours(o.GetLabels(), p.Name, r.Part, "") {
			return nil, &drivers.Error{Reason: "NotSupported", Message: "the configuration isn't one that this driver rendered for this provider and part"}
		}
	}
	return objects, nil
}

// rollout is one deploy: what it writes, and how far it got.
//
// An error doesn't stop it, since one owner's fault must not hold up the others. It notes the error, and leaves out what depends on it. Deploy
// gives the first error at the end.
type rollout struct {
	d  *Driver
	s  settings
	p  drivers.Provider
	r  drivers.Rendered
	gw *url.URL // where agents reach the gateway

	objects []*unstructured.Unstructured          // what the cluster should have. A step takes out what can't be written
	there   map[string]*unstructured.Unstructured // what it has now, by kind and name

	first   error
	failed  map[string]bool     // the owners with an object that wasn't written: their routes aren't either
	noKey   map[string]bool     // the keys that weren't written, by the Secret's name
	waitFor map[string][]string // for a backend, the new small gateways that must start before it's written
	small   map[string]bool     // the small gateways that are wanted, and were written
}

// note keeps the first error.
func (o *rollout) note(err error) {
	if o.first == nil {
		o.first = err
	}
}

// fail is note, for an owner: its routes aren't written then.
func (o *rollout) fail(owner string, err error) {
	if err != nil {
		o.failed[owner] = true
		o.note(err)
	}
}

// removeOld removes what the configuration doesn't have. That takes rights away, so it's first, and nothing that fails later stops it.
func (o *rollout) removeOld(ctx context.Context) {
	o.note(o.d.prune(ctx, o.s, o.p.Name, o.r, o.objects, o.there))
}

// writeKeys copies the keys to the gateway's namespace. A key comes before the backend that names it.
func (o *rollout) writeKeys(ctx context.Context) {
	if o.r.Part == "tools" {
		// A Tool whose key can't be written loses its place in the Org's backend, and the others stay.
		var err error
		o.noKey, err = o.d.putToolKeys(ctx, o.s, o.p, o.r, o.gw, o.objects, o.there)
		o.note(err)
		o.takeRightsAway(ctx)
		return
	}
	// A Model's backend has the name of its key. Without its key, neither it nor a route to it is written.
	for _, k := range o.r.Keys {
		if err := o.d.putKey(ctx, o.s, o.p.Name, o.r.Part, o.gw, k); err != nil {
			o.noKey[k.Secret] = true
			o.fail(string(k.Owner), err)
		}
	}
}

// takeRightsAway takes out of each Org's shared backend what the new one doesn't give (tooldeploy.go). It comes before the small gateways are
// written, since that can take long.
func (o *rollout) takeRightsAway(ctx context.Context) {
	deployments := map[string]*unstructured.Unstructured{}
	var backends []*unstructured.Unstructured
	for _, x := range o.objects {
		switch x.GetKind() {
		case "Deployment":
			deployments[x.GetName()] = x
		case "AgentgatewayBackend":
			if x.GetLabels()[probeLabel] == "" && !isKey(x) && o.s.withoutTools(x, o.noKey) {
				backends = append(backends, x)
			}
		}
	}
	// Several at the same time, each with a place of its own for its answer.
	now, wait := make([]*unstructured.Unstructured, len(backends)), make([][]string, len(backends))
	places := make([]int, len(backends))
	for i := range places {
		places[i] = i
	}
	errs := each(places, func(i int) (err error) {
		now[i], wait[i], err = o.d.takeAway(ctx, o.s, backends[i], o.there[id(backends[i])], deployments)
		return err
	})
	for i, x := range backends {
		o.fail(x.GetLabels()[ownerLabel], errs[i])
		o.waitFor[x.GetName()] = wait[i]
		if now[i] == nil {
			delete(o.there, id(x))
		} else {
			o.there[id(x)] = now[i]
		}
	}
}

// writeSmallGateways writes the small gateways, which must be there before the calls to them.
//
// A Tool whose small gateway can't be written loses its place in the Org's backend. If the Org has no other Tool, its backend, policy and route go
// too. Nothing else of the Org's is touched.
func (o *rollout) writeSmallGateways(ctx context.Context) {
	broken, again := o.d.putSmall(ctx, o.objects)
	o.note(again)
	if o.r.Part == "tools" {
		maps.Copy(broken, o.noKey)
	}
	empty := map[string]bool{} // the Orgs' backends without any Tool left. The Org's route and policy have the same name
	for _, x := range o.objects {
		switch {
		case x.GetKind() == "Deployment" && !broken[x.GetName()]:
			o.small[x.GetName()] = true
		case o.r.Part == "tools" && x.GetKind() == "AgentgatewayBackend" && !isKey(x) && !o.s.withoutTools(x, broken):
			empty[x.GetName()] = true
		}
	}
	// What's left are the objects of the first gateway.
	o.objects = slices.DeleteFunc(o.objects, func(x *unstructured.Unstructured) bool {
		return isSmall(x) || empty[x.GetName()] || broken[x.GetLabels()[smallLabel]]
	})
	if len(broken) > 0 {
		o.note(o.d.prune(ctx, o.s, o.p.Name, o.r, o.objects, o.there))
	}
}

// writeRules writes backends, then policies, then routes, each kind only once the one before is done. So a route never comes before what checks its
// calls. Backends that wait for a new small gateway come last.
func (o *rollout) writeRules(ctx context.Context) {
	var later []*unstructured.Unstructured
	for _, kind := range ownKinds {
		var now []*unstructured.Unstructured
		for _, x := range o.objects {
			switch {
			case x.GetKind() != kind.kind || x.GetLabels()[probeLabel] == "true" || o.mustStay(x):
			case kind.kind == "AgentgatewayBackend" && o.waits(x, func(string) bool { return true }):
				later = append(later, x)
			default:
				now = append(now, x)
			}
		}
		o.put(ctx, now)
	}
	if len(later) == 0 {
		return
	}
	// A new small gateway that doesn't start in time gets the calls all the same: its document may be bad, and the old one isn't approved any more.
	started := o.d.waits.until(ctx, o.d.waits.ready, func() bool {
		return !slices.ContainsFunc(later, func(x *unstructured.Unstructured) bool {
			return o.waits(x, func(n string) bool { return !o.d.ready(ctx, o.s, n) })
		})
	})
	if started {
		o.d.waits.until(ctx, o.d.waits.reach, func() bool { return false }) // only time helps: each node must learn the new address
	}
	o.put(ctx, later)
}

// mustStay says whether an object isn't written, because something that it needs wasn't.
func (o *rollout) mustStay(x *unstructured.Unstructured) bool {
	keyless := func(backend string) bool { return o.r.Part == "models" && o.noKey[backend] }
	switch x.GetKind() {
	case "AgentgatewayBackend":
		return keyless(x.GetName())
	case "HTTPRoute":
		return o.failed[x.GetLabels()[ownerLabel]] || slices.ContainsFunc(backendsOf(x), keyless)
	}
	return false
}

// waits says whether a backend waits for a small gateway that was written, and for which `so` is true.
func (o *rollout) waits(backend *unstructured.Unstructured, so func(small string) bool) bool {
	return slices.ContainsFunc(o.waitFor[backend.GetName()], func(n string) bool { return o.small[n] && so(n) })
}

// put writes objects of one kind, and notes whose couldn't be written.
func (o *rollout) put(ctx context.Context, objects []*unstructured.Unstructured) {
	for i, err := range o.d.putAll(ctx, objects, o.there) {
		o.fail(objects[i].GetLabels()[ownerLabel], err)
	}
}

// removeReplaced removes the old keys and the old small gateways of Tools, and only if all was written so far: until then, a backend can still name
// an old key, and the first gateway can still send calls to an old small gateway.
func (o *rollout) removeReplaced(ctx context.Context) {
	if o.first == nil && o.r.Part == "tools" {
		o.note(o.d.pruneToolKeys(ctx, o.s, o.p.Name, o.r, o.there))
	}
	if o.first == nil && o.r.Part == "tools" && o.s.small.namespace != "" {
		o.note(o.d.pruneSmall(ctx, o.s, o.p.Name, o.small))
	}
}

// writeProbes writes the routes that only Live asks, and their backends and policies. Those with the new hash are among them.
func (o *rollout) writeProbes(ctx context.Context) error {
	for _, kind := range ownKinds {
		var probes []*unstructured.Unstructured
		for _, x := range o.objects {
			if x.GetKind() == kind.kind && x.GetLabels()[probeLabel] == "true" {
				probes = append(probes, x)
			}
		}
		if err := cmp.Or(o.d.putAll(ctx, probes, o.there)...); err != nil {
			return err
		}
	}
	return nil
}

// ownKinds are the kinds in the Gateway's namespace, in the order that Deploy writes them. It removes them in the other order.
var ownKinds = []struct{ apiVersion, kind string }{{agw, "AgentgatewayBackend"}, {agw, "AgentgatewayPolicy"}, {gwAPI, "HTTPRoute"}}

// id names an object in a map of several kinds.
func id(o *unstructured.Unstructured) string { return o.GetKind() + "/" + o.GetName() }

// each does the same for each item, for some at the same time, and gives the errors in the items' order. If one crashes, each crashes too, once
// the others are done: the loop then catches it. A crash that's left in a goroutine would end the controller.
func each[T any](items []T, do func(T) error) []error {
	out := make([]error, len(items))
	places := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	var crash atomic.Pointer[any]
	for i, item := range items {
		places <- struct{}{}
		wg.Go(func() {
			defer func() { <-places }()
			defer func() {
				if v := recover(); v != nil {
					text := any(fmt.Sprintf("%v\n%s", v, debug.Stack()))
					crash.Store(&text)
				}
			}()
			out[i] = do(item)
		})
	}
	wg.Wait()
	if v := crash.Load(); v != nil {
		panic(*v)
	}
	return out
}

// list is the driver's objects of this provider and part in the Gateway's namespace, by kind and name.
func (d *Driver) list(ctx context.Context, s settings, provider, part string) (map[string]*unstructured.Unstructured, error) {
	found := make([][]unstructured.Unstructured, len(ownKinds))
	errs := each([]int{0, 1, 2}, func(i int) error {
		for next := ""; ; {
			page := &unstructured.UnstructuredList{}
			page.SetAPIVersion(ownKinds[i].apiVersion)
			page.SetKind(ownKinds[i].kind + "List")
			lctx, cancel := context.WithTimeout(ctx, longestCall)
			err := d.kube.List(lctx, page, client.InNamespace(s.namespace), client.MatchingLabels{gatewayLabel: provider, partLabel: part}, client.Limit(pageOf), client.Continue(next))
			cancel()
			if err != nil {
				return asked(err, "to list the "+ownKinds[i].kind+"s")
			}
			found[i] = append(found[i], page.Items...)
			if next = page.GetContinue(); next == "" {
				return nil
			}
		}
	})
	if err := cmp.Or(errs...); err != nil {
		return nil, err
	}
	out := map[string]*unstructured.Unstructured{}
	for _, items := range found {
		for i := range items {
			if o := &items[i]; ours(o.GetLabels(), provider, part, "") {
				out[id(o)] = o
			}
		}
	}
	return out, nil
}

// backendsOf is the backends that a route sends to.
func backendsOf(route *unstructured.Unstructured) []string {
	var out []string
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
	for _, r := range rules {
		refs, _, _ := unstructured.NestedSlice(r.(map[string]any), "backendRefs")
		for _, ref := range refs {
			if n, _, _ := unstructured.NestedString(ref.(map[string]any), "name"); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// ours says whether an object there is the driver's, for this provider and part, and this owner if one is given.
func ours(labels map[string]string, provider, part, owner string) bool {
	return labels[gatewayLabel] == provider && labels[partLabel] == part && labels[ownerLabel] != "" && (owner == "" || labels[ownerLabel] == owner)
}

// marked says whether the object there may be changed into the one wanted. One without the driver's labels of this provider and part is
// another's: NotOurs. One with them, and the mark of another owner, was made for an earlier owner of that name, such as a Model deleted and
// made again. It isn't changed: prune removes it, and the next deploy writes the new one.
func marked(there, want map[string]string, what string) error {
	switch {
	case !ours(there, want[gatewayLabel], want[partLabel], ""):
		return drivers.NotOurs(what, types.UID(want[ownerLabel]))
	case there[ownerLabel] != want[ownerLabel]:
		return drivers.TryAgain("%s has the mark of an earlier owner of that name. It's removed now, and written at the next deploy", what)
	}
	return nil
}

// putAll writes objects of one kind that differ from what's there. An object whose rules change comes first, since that can take a right away: one
// that's new, or that only gets another hash, can't.
func (d *Driver) putAll(ctx context.Context, wanted []*unstructured.Unstructured, there map[string]*unstructured.Unstructured) []error {
	var order []int
	for _, changes := range []bool{true, false} {
		for i, o := range wanted {
			if changesRules(there[id(o)], o) == changes {
				order = append(order, i)
			}
		}
	}
	out := make([]error, len(wanted))
	for i, err := range each(order, func(i int) error { return d.put(ctx, wanted[i], there[id(wanted[i])]) }) {
		out[order[i]] = err
	}
	return out
}

// changesRules says whether an object that's there gets something else than another hash.
func changesRules(there, want *unstructured.Unstructured) bool {
	if there == nil {
		return false
	}
	if want.GetKind() != "AgentgatewayPolicy" {
		return !reflect.DeepEqual(there.Object["spec"], want.Object["spec"])
	}
	for _, field := range []string{"jwtAuthentication", "authorization", "rateLimit"} {
		was, _, _ := unstructured.NestedFieldNoCopy(there.Object, "spec", "traffic", field)
		is, _, _ := unstructured.NestedFieldNoCopy(want.Object, "spec", "traffic", field)
		if !reflect.DeepEqual(was, is) {
			return true
		}
	}
	return false
}

// put writes an object if it differs from the one there, which is nil if the list didn't have it. Somebody else can have made or changed it since:
// agentgateway's controller writes the status of each. Then put reads it, and asks again whose it is.
func (d *Driver) put(ctx context.Context, want, there *unstructured.Unstructured) error {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	what := fmt.Sprintf("to write the %s %s", want.GetKind(), want.GetName())
	var err error
	for range 3 {
		if there == nil {
			if err = d.kube.Create(ctx, want.DeepCopy()); !apierrors.IsAlreadyExists(err) {
				return wrote(ctx, err, what)
			}
		} else {
			if err := marked(there.GetLabels(), want.GetLabels(), fmt.Sprintf("The %s %s in the namespace %s", want.GetKind(), want.GetName(), want.GetNamespace())); err != nil {
				return err
			}
			if reflect.DeepEqual(there.Object["spec"], want.Object["spec"]) && maps.Equal(there.GetLabels(), want.GetLabels()) {
				return nil
			}
			changed := there.DeepCopy()
			changed.Object["spec"] = want.DeepCopy().Object["spec"]
			changed.SetLabels(want.GetLabels())
			if err = d.kube.Update(ctx, changed); !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
				return wrote(ctx, err, what)
			}
		}
		there = object(want.GetAPIVersion(), want.GetKind())
		if gone := d.kube.Get(ctx, client.ObjectKeyFromObject(want), there); apierrors.IsNotFound(gone) {
			there = nil
		} else if gone != nil {
			return asked(gone, what)
		}
	}
	return asked(err, what)
}

// keyInSecret is the key in each Secret of the gateway's.
const keyInSecret = "Authorization"

// putKey copies the key of a model service, or of a Tool's backend, to the gateway's Secret. Credential.Value refuses it if its Secret doesn't name the host it's for.
// The gateway receives it, and sends it to k.To: the Secret must name both hosts.
func (d *Driver) putKey(ctx context.Context, s settings, provider, part string, gw *url.URL, k drivers.Key) error {
	if gw == nil || gw.Hostname() == "" {
		return &drivers.Error{Reason: "UrlMissing", Message: "provider " + provider + " needs a url with a host"}
	}
	if err := k.Credential.Allows(gw.Hostname(), k.To.Hostname()); err != nil {
		return err
	}
	value, err := k.Credential.Value(k.Key, k.To)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	what := "to write the Secret " + k.Secret
	labels := map[string]string{ownerLabel: string(k.Owner), gatewayLabel: provider, partLabel: part, managedBy: "loopstrata"}
	// agentgateway 1.8.1 reads the key `Authorization`, and sends its value in the form that the model's format needs.
	data := map[string][]byte{keyInSecret: []byte(value)}
	there := &corev1.Secret{}
	err = d.kube.Get(ctx, types.NamespacedName{Namespace: s.namespace, Name: k.Secret}, there)
	if apierrors.IsNotFound(err) {
		return wrote(ctx, d.kube.Create(ctx, &corev1.Secret{ObjectMeta: objectMeta(s.namespace, k.Secret, labels, k.To.Hostname()), Data: data}), what)
	}
	if err != nil {
		return asked(err, what)
	}
	if err := marked(there.Labels, labels, "The Secret "+k.Secret+" in the namespace "+s.namespace); err != nil {
		return err
	}
	if maps.EqualFunc(there.Data, data, slices.Equal) && maps.Equal(there.Labels, labels) && there.Annotations[hostsAnnotation] == k.To.Hostname() {
		return nil
	}
	there.Data, there.Labels = data, labels
	if there.Annotations == nil {
		there.Annotations = map[string]string{}
	}
	there.Annotations[hostsAnnotation] = k.To.Hostname()
	return wrote(ctx, d.kube.Update(ctx, there), what)
}

// prune removes the driver's objects of this provider and part that the configuration doesn't have, or has for another owner: routes, then
// policies, then backends and their keys. Their owner may be gone, so it isn't asked for: the labels of the provider and the part say that
// the driver made them.
//
// One that can't go doesn't stop the others of its kind. But the next kind then stays: a route must never be there without its policy.
//
// What it removed is no longer in `there`, unless the configuration has it for another owner: put then says so, and the next deploy writes it.
func (d *Driver) prune(ctx context.Context, s settings, provider string, r drivers.Rendered, objects []*unstructured.Unstructured, there map[string]*unstructured.Unstructured) error {
	wanted := map[string]string{} // the owner of each object that's wanted, by kind and name
	for _, o := range objects {
		wanted[id(o)] = o.GetLabels()[ownerLabel]
	}
	for _, k := range r.Keys {
		wanted["Secret/"+k.Secret] = string(k.Owner)
	}
	keep := func(kind string, labels map[string]string, name string) bool {
		owner, ok := wanted[kind+"/"+name]
		return ok && labels[ownerLabel] == owner
	}
	for _, kind := range slices.Backward(ownKinds) {
		var of []*unstructured.Unstructured
		for _, n := range slices.Sorted(maps.Keys(there)) {
			o := there[n]
			// A model's key has the name of its backend. The controller may not list Secrets, so it looks for each by that name.
			hasKey := kind.kind == "AgentgatewayBackend" && r.Part == "models"
			if o.GetKind() == kind.kind && !isKey(o) && (hasKey || !keep(kind.kind, o.GetLabels(), o.GetName())) {
				of = append(of, o)
			}
		}
		errs := each(of, func(o *unstructured.Unstructured) error {
			// The key goes before its backend: if it can't go, the backend stays, and the next deploy finds the key again by it.
			if kind.kind == "AgentgatewayBackend" && r.Part == "models" {
				if err := d.pruneKey(ctx, s, provider, r.Part, o.GetName(), keep); err != nil {
					return err
				}
			}
			if keep(kind.kind, o.GetLabels(), o.GetName()) {
				return nil
			}
			return d.remove(ctx, o.DeepCopy(), "to remove the "+kind.kind+" "+o.GetName())
		})
		for i, o := range of {
			if _, again := wanted[id(o)]; errs[i] == nil && !again {
				delete(there, id(o))
			}
		}
		if err := cmp.Or(errs...); err != nil {
			return err
		}
	}
	return nil
}

// pruneKey removes the Secret of a model's backend, if it's the driver's and isn't wanted for the same owner.
func (d *Driver) pruneKey(ctx context.Context, s settings, provider, part, n string, keep func(kind string, labels map[string]string, name string) bool) error {
	there := &corev1.Secret{}
	gctx, cancel := context.WithTimeout(ctx, longestCall)
	err := d.kube.Get(gctx, types.NamespacedName{Namespace: s.namespace, Name: n}, there)
	cancel()
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return asked(err, "to read the Secret "+n)
	case !ours(there.Labels, provider, part, "") || keep("Secret", there.Labels, n):
		return nil
	}
	return d.remove(ctx, there, "to remove the Secret "+n)
}

// remove deletes an object, if it's still the one that was read and still the driver's. agentgateway's controller writes the status of
// each object, and that changes its resourceVersion. So on a conflict, remove reads the object again, and asks again whether it's the
// driver's, of this provider and part.
func (d *Driver) remove(ctx context.Context, o client.Object, what string) error {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	labels := o.GetLabels()
	uid := o.GetUID()
	for range 3 {
		version := o.GetResourceVersion()
		err := d.kube.Delete(ctx, o, client.Preconditions{UID: &uid, ResourceVersion: &version})
		switch {
		case apierrors.IsNotFound(err):
			return nil
		case !apierrors.IsConflict(err):
			return wrote(ctx, err, what)
		}
		if err := d.kube.Get(ctx, client.ObjectKeyFromObject(o), o); apierrors.IsNotFound(err) {
			return nil
		} else if err != nil {
			return asked(err, what)
		}
		if o.GetUID() != uid || !ours(o.GetLabels(), labels[gatewayLabel], labels[partLabel], "") {
			return nil // another object now, or no longer the driver's: it stays
		}
	}
	return asked(apierrors.NewConflict(schema.GroupResource{}, o.GetName(), nil), what)
}

// objectMeta is the metadata of one of the gateway's Secrets. host is where its value goes.
func objectMeta(namespace, name string, labels map[string]string, host string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels, Annotations: map[string]string{hostsAnnotation: host}}
}
