// Package agentgateway is the driver for agentgateway, the gateway for models and MCP tools. docs/DRIVERS.md has the contract, and the
// skill driver-agentgateway what to set up and what to watch out for. It's written against agentgateway 1.8.1.
//
// It writes the gateway's rules as Kubernetes resources, in the namespace of its Gateway (render.go, deploy.go). Then it asks each copy of
// the gateway which rules it uses (live.go): Kubernetes said a copy had the newest rules while that copy still allowed what they removed.
// The loop that calls it, and decides when, isn't built: issue 63.
package agentgateway

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

const (
	// longestCall ends one call to the API server, or to one copy of the gateway.
	longestCall = 4 * time.Second
	// stale is how long one copy of agentgateway 1.8.1 kept rules that were taken away, after a minute without its controller: 857 seconds.
	// The driver never says `unknown` while an Org has rules: so Wait is only for a gateway without any.
	stale = 15 * time.Minute

	agw     = "agentgateway.dev/v1alpha1"
	gwAPI   = "gateway.networking.k8s.io/v1"
	gwGroup = "gateway.networking.k8s.io"

	// The labels on each object that the driver makes. The owner mark is the uid of the Org, or of the Model, that it's for.
	ownerLabel   = "loopstrata.org/owner"
	gatewayLabel = "loopstrata.org/gateway" // the provider's name
	partLabel    = "loopstrata.org/part"    // models or tools
	probeLabel   = "loopstrata.org/probe"   // on the routes that only Live asks
	managedBy    = "app.kubernetes.io/managed-by"

	// hostsAnnotation is drivers.HostsAnnotation, on the gateway's Secrets too: where their value goes.
	hostsAnnotation = drivers.HostsAnnotation

	// copyLabel is the label that agentgateway's controller gives each pod of a Gateway.
	copyLabel = "gateway.networking.k8s.io/gateway-name"
	// DenyPolicy is the name of the policy that refuses every call that no route of the driver allows. The operator installs it: Check asks
	// for it, since a route can reach a copy before its policy does.
	DenyPolicy = "loopstrata-deny"
)

// features is what the driver can enforce. A test compares it with the description in src/drivers/gateways/agentgateway.py.
var features = []string{"openapi", "org-issuers", "rate-limits", "budgets"}

// needCounter is the features that need the shared counter: the setting `counter`. Each copy of agentgateway counts its own calls only.
var needCounter = []string{"rate-limits", "budgets"}

// Driver is the driver. New makes it.
type Driver struct {
	kube  client.Client // reads live, and not from a copy in memory
	probe *http.Client  // asks each copy, at its own address
	dial  func(ctx context.Context, network, address string) (net.Conn, error)
	waits waits
}

var _ drivers.Gateway = (*Driver)(nil)

// New is the driver, with a client that has no copy in memory.
func New(kube client.Client) *Driver {
	return newDriver(kube, (&net.Dialer{Timeout: longestCall}).DialContext)
}

func newDriver(kube client.Client, dial func(ctx context.Context, network, address string) (net.Conn, error)) *Driver {
	t := &http.Transport{
		Proxy:                  nil, // a copy's address is in the cluster, and no proxy may stand in between
		DialContext:            dial,
		DisableKeepAlives:      true, // a new connection for each question: an old one could reach a copy that's gone
		MaxResponseHeaderBytes: 16 << 10,
	}
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	return &Driver{kube: kube, dial: dial, waits: usualWaits, probe: &http.Client{Transport: t, Timeout: longestCall,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Hosts is none: the controller sends no credential of this provider. It copies model services' keys to the gateway's namespace, and those
// Secrets name the gateway's host themselves.
func (*Driver) Hosts(drivers.Provider) []string { return nil }

// settings is the provider's config, with its defaults.
type settings struct {
	namespace, gateway string
	port               int
	small              smallSettings // without a namespace, the driver serves no openapi Tools
	counter            counter       // without a namespace, the driver enforces no limits
	toolsPerOrg        int           // the most openapi Tools of one Org. It isn't in small: a small gateway's name is made of that
}

func settingsOf(p drivers.Provider) (settings, error) {
	s := settings{namespace: text(p.Config["namespace"]), gateway: text(p.Config["gateway"]), port: whole(p.Config["port"])}
	if !plain(s.namespace) || !plain(s.gateway) || s.port < 1 || s.port > 65535 {
		return s, &drivers.Error{Reason: "ConfigInvalid", Message: "provider " + p.Name + ": its namespace, gateway and port must be set"}
	}
	count, set := p.Config["counter"].(map[string]any)
	s.counter = counter{namespace: text(count["namespace"]), service: text(count["service"]), port: whole(count["port"])}
	if c := s.counter; set && (!plain(c.namespace) || !plain(c.service) || c.port < 1 || c.port > 65535 || c.namespace == s.namespace) {
		return s, &drivers.Error{Reason: "ConfigInvalid", Message: "provider " + p.Name + ": its counter needs a namespace, which isn't the Gateway's, a service and a port"}
	}
	openapi, set := p.Config["openapi"].(map[string]any)
	s.small = smallSettings{namespace: text(openapi["namespace"]), image: text(openapi["image"]),
		gatewayNamespace: s.namespace, gateway: s.gateway, controllerNamespace: "loopstrata-system"}
	s.toolsPerOrg = whole(openapi["toolsPerOrg"])
	if set && (!plain(s.small.namespace) || !pinned(s.small.image) || s.small.namespace == s.namespace || s.small.namespace == s.small.controllerNamespace || s.toolsPerOrg < 1) {
		return s, &drivers.Error{Reason: "ConfigInvalid", Message: "provider " + p.Name +
			": openapi Tools need a namespace of their own, which isn't the Gateway's or the controller's, the image of agentgateway with its digest, and a limit for each Org"}
	}
	return s, nil
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func whole(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		if n == float64(int(n)) {
			return int(n)
		}
	}
	return 0
}

// Check asks for the Gateway and the policy that refuses what no route allows, and whether the controller may list the gateway's copies. If the
// provider has a counter, it asks that too. If it serves openapi Tools, it also looks at the namespace of the small gateways.
func (d *Driver) Check(ctx context.Context, p drivers.Provider) error {
	s, err := settingsOf(p)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	gw := object(gwAPI, "Gateway")
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: s.namespace, Name: s.gateway}, gw); apierrors.IsNotFound(err) {
		return drivers.Refused("there's no Gateway %s in the namespace %s", s.gateway, s.namespace)
	} else if err != nil {
		return asked(err, fmt.Sprintf("to read the Gateway %s in the namespace %s", s.gateway, s.namespace))
	}
	if class, _, _ := unstructured.NestedString(gw.Object, "spec", "gatewayClassName"); class != "agentgateway" {
		return drivers.Refused("the Gateway %s in the namespace %s isn't of the class agentgateway", s.gateway, s.namespace)
	}
	deny := object(agw, "AgentgatewayPolicy")
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: s.namespace, Name: DenyPolicy}, deny); err != nil {
		if apierrors.IsNotFound(err) {
			return drivers.Refused("there's no policy %s in the namespace %s. Without it, a route that reaches a copy of the gateway before its policy lets every call through. "+
				"The skill driver-agentgateway has it", DenyPolicy, s.namespace)
		}
		return asked(err, "to read the policy "+DenyPolicy)
	}
	if !reflect.DeepEqual(deny.Object["spec"], denySpec(s.gateway)) {
		return drivers.Refused("the policy %s in the namespace %s isn't the one in the skill driver-agentgateway. It must refuse every call to the Gateway %s that no route allows, and do nothing else",
			DenyPolicy, s.namespace, s.gateway)
	}
	if err := asked(d.kube.List(ctx, &unstructured.UnstructuredList{Object: map[string]any{"apiVersion": "v1", "kind": "PodList"}},
		client.InNamespace(s.namespace), client.MatchingLabels{copyLabel: s.gateway}, client.Limit(1)), "to list the copies of the gateway"); err != nil {
		return err
	}
	if err := d.checkCounter(ctx, s.counter); err != nil {
		return err
	}
	return d.checkSmall(ctx, s)
}

// checkSmall looks at the namespace of the small gateways, and whether the controller may list each kind there. It can't see whether the
// controller may write them, or whether the admission policies are installed.
func (d *Driver) checkSmall(ctx context.Context, s settings) error {
	if s.small.namespace == "" {
		return nil
	}
	ns := object("v1", "Namespace")
	if err := d.kube.Get(ctx, types.NamespacedName{Name: s.small.namespace}, ns); apierrors.IsNotFound(err) {
		return drivers.Refused("there's no namespace %s, which openapi Tools need", s.small.namespace)
	} else if err != nil {
		return asked(err, "to read the namespace "+s.small.namespace)
	}
	// An Org's team could change the small gateways there, or start pods that pass for the controller's or the first gateway's.
	if ns.GetLabels()[ownerLabel] != "" {
		return drivers.Refused("the namespace %s belongs to an Org. openapi Tools need one of their own", s.small.namespace)
	}
	// Without the label, no admission policy limits what the controller starts there.
	if ns.GetLabels()[smallNamespaceLabel] != "true" {
		return drivers.Refused("the namespace %s doesn't have the label %s=true, so the policies for small gateways don't hold there: install policies/controller-openapi.yaml", s.small.namespace, smallNamespaceLabel)
	}
	for _, k := range append(slices.Clone(smallKinds), struct{ apiVersion, kind string }{"v1", "Pod"}) {
		found := &unstructured.UnstructuredList{}
		found.SetAPIVersion(k.apiVersion)
		found.SetKind(k.kind + "List")
		if err := d.kube.List(ctx, found, client.InNamespace(s.small.namespace), client.Limit(1)); err != nil {
			return asked(err, "to list the "+k.kind+" objects in the namespace "+s.small.namespace)
		}
	}
	return nil
}

// denySpec is what the policy DenyPolicy holds: an Allow rule that's never true, on the whole Gateway. agentgateway joins it with the rules
// on each route, so a call is allowed only by those. Without a rule on the route, nothing is.
func denySpec(gateway string) map[string]any {
	return map[string]any{
		"targetRefs": []any{map[string]any{"group": gwGroup, "kind": "Gateway", "name": gateway}},
		"traffic": map[string]any{"authorization": map[string]any{"action": "Allow",
			"policy": map[string]any{"matchExpressions": []any{"false"}}}},
	}
}

func object(apiVersion, kind string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	return u
}

// asked turns the API server's error into the driver's. Its text isn't repeated: it can hold an object's content.
func asked(err error, what string) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsForbidden(err):
		return drivers.Refused("the API server doesn't let the controller %s: install policies/controller-agentgateway.yaml, in the Gateway's namespace. "+
			"For openapi Tools, install policies/controller-openapi.yaml too", what)
	case apierrors.IsNotFound(err):
		return drivers.Refused("the API server didn't find what the controller needed, %s", what)
	case meta.IsNoMatchError(err):
		return drivers.Refused("the API server doesn't know agentgateway's kinds, or those of the Gateway API: install agentgateway first")
	case apierrors.IsInvalid(err):
		return drivers.Refused("the API server refuses %s: the resource isn't valid for this version of agentgateway, or an admission policy doesn't allow it", what)
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		return &drivers.Error{Reason: "NoAnswer", Message: "somebody else changed it at the same time, " + what, Again: true}
	}
	return drivers.TryAgain("the API server didn't answer the controller, %s", what)
}

// wrote is asked after a change. After a conflict, nothing was changed, so the log has no line.
func wrote(ctx context.Context, err error, what string) error {
	clash := apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
	err = asked(err, what)
	if !clash {
		drivers.Changed(ctx, "agentgateway", strings.TrimPrefix(what, "to "), err)
	}
	return err
}
