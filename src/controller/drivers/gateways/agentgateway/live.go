package agentgateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// copiesAtOnce is how many copies Live asks at the same time which configuration they use.
const copiesAtOnce = 16

// Live asks each copy of the gateway, at its own address, which configuration it uses: once for each Org, at the Org's route that answers
// with the hash. Without any Org, there's one such route, which is no Org's.
//
// Kubernetes' status isn't asked. When agentgateway 1.8.1 lost its controller for a minute, the status said that each copy had the newest rules, and
// was ready, while one copy allowed what those rules took away for 14 minutes.
//
// A copy has the configuration only if every Org's route there answers with its hash. A copy that doesn't answer, or is cut off from the
// controller, doesn't. So Live says `all` only when each copy that takes calls said so itself. Then it names each Model and Tool whose tokens the
// copies can't check yet (keyslive.go), and asks the small gateways, through each copy (smalllive.go).
func (d *Driver) Live(ctx context.Context, p drivers.Provider, want drivers.Rendered) (drivers.Live, error) {
	s, err := settingsOf(p)
	if err != nil {
		return drivers.Live{}, err
	}
	var objects []*unstructured.Unstructured
	if err := json.Unmarshal(want.Config, &objects); err != nil {
		return drivers.Live{}, &drivers.Error{Reason: "NotSupported", Message: "the configuration isn't one that this driver rendered"}
	}
	paths := hashPaths(objects)
	if len(paths) == 0 {
		return drivers.Live{}, &drivers.Error{Reason: "NotSupported", Message: "the configuration has no route that tells its hash, so this driver didn't render it"}
	}

	// 1. Ask each copy.
	copies, addresses, err := d.askCopies(ctx, s, paths)
	if err != nil {
		return drivers.Live{}, err
	}
	out := drivers.Live{Has: "some", Copies: copies}
	if len(copies) == 0 || slices.ContainsFunc(copies, func(c drivers.Copy) bool { return c.Hash != want.Hash }) {
		return out, nil
	}

	// 2. Each has the configuration. What of it doesn't work yet?
	out.Has = "all"
	policies, err := d.policies(ctx, s, p.Name, want.Part)
	if err != nil {
		return drivers.Live{}, err
	}
	if out.Left, err = unready(s, objects, policies); err != nil {
		return drivers.Live{}, err
	}
	small, err := d.silent(ctx, s, p.Name, objects, policies, addresses)
	if err != nil {
		return drivers.Live{}, err
	}
	out.Left = append(out.Left, small...)
	slices.SortFunc(out.Left, func(a, b drivers.Left) int { return strings.Compare(a.What, b.What) })
	return out, nil
}

// hashPaths is the path of each route that answers with the configuration's hash.
func hashPaths(objects []*unstructured.Unstructured) (paths []string) {
	for _, o := range objects {
		if o.GetKind() != "HTTPRoute" || o.GetLabels()[probeLabel] != "true" || o.GetLabels()[smallLabel] != "" {
			continue
		}
		rules, _, _ := unstructured.NestedSlice(o.Object, "spec", "rules")
		if len(rules) != 1 {
			continue
		}
		matches, _, _ := unstructured.NestedSlice(rules[0].(map[string]any), "matches")
		if len(matches) != 1 {
			continue
		}
		if at, _, _ := unstructured.NestedString(matches[0].(map[string]any), "path", "value"); path(at) {
			paths = append(paths, at)
		}
	}
	return paths
}

// askCopies finds the copies of the gateway that take calls, and asks each which configuration it uses. It gives the copies by name, and the
// addresses of the same copies, in any order. A copy without an address has an empty one.
func (d *Driver) askCopies(ctx context.Context, s settings, paths []string) (copies []drivers.Copy, addresses []string, err error) {
	pods := &corev1.PodList{}
	lctx, cancel := context.WithTimeout(ctx, longestCall)
	err = d.kube.List(lctx, pods, client.InNamespace(s.namespace), client.MatchingLabels{copyLabel: s.gateway})
	cancel()
	if err != nil {
		return nil, nil, asked(err, "to list the copies of the gateway")
	}
	var all sync.WaitGroup
	room := make(chan struct{}, copiesAtOnce)
	// Each pod has a place of its own in these three, since several are asked at the same time.
	found := make([]drivers.Copy, len(pods.Items))
	at := make([]string, len(pods.Items))   // where it answers
	closed := make([]bool, len(pods.Items)) // it ends, and takes no new call
	for i, pod := range pods.Items {
		switch pod.Status.Phase {
		case corev1.PodPending, corev1.PodSucceeded, corev1.PodFailed:
			continue // it serves nothing: when it starts, it asks agentgateway's controller for the newest rules
		}
		// Any other phase must answer, Unknown above all: its node lost the API server, and the copy can still serve the agents that reach it.
		c := &found[i]
		c.Name, c.Version = pod.Name, version(pod)
		ip := pod.Status.PodIP
		if net.ParseIP(ip) == nil {
			c.Problem = "it has no address yet"
			continue
		}
		at[i] = net.JoinHostPort(ip, strconv.Itoa(s.port))
		room <- struct{}{}
		all.Go(func() {
			defer func() { <-room }()
			var refused bool
			c.Hash, c.Problem, refused = d.ask(ctx, at[i], paths)
			// A copy that's told to stop closes its port after `shutdown.min`, and then only finishes its open calls, for minutes. Those go on in
			// every copy when a right is taken away. Only a refused connection shows that it takes no new call: one that's cut off gives no answer.
			closed[i] = refused && pod.DeletionTimestamp != nil
		})
	}
	all.Wait()
	for i, c := range found {
		if c.Name != "" && !closed[i] { // it takes calls
			copies, addresses = append(copies, c), append(addresses, at[i])
		}
	}
	slices.SortFunc(copies, func(a, b drivers.Copy) int { return strings.Compare(a.Name, b.Name) })
	return copies, addresses, nil
}

// ask asks one copy at each path, and stops at the first that shows it lacks the configuration: a copy that doesn't answer takes the time of
// a call for each. Its hash is the one that every path gave. The problem doesn't name an Org: who reads it may not see them. `refused` says that
// the copy's port is closed.
//
// All these questions go over one connection, which is closed at the end. The next call of Live makes a new one: an old one could reach a copy that's gone.
func (d *Driver) ask(ctx context.Context, address string, paths []string) (hash, problem string, refused bool) {
	began := time.Now()
	defer func() {
		// The answer is the hash of the configuration that the copy has, or why it told none.
		drivers.Called(ctx, "agentgateway", "ask the copy at "+address+" for its configuration", began, cmp.Or(hash, problem), nil)
	}()
	t := d.probe.Transport.(*http.Transport).Clone()
	t.DisableKeepAlives, t.MaxConnsPerHost = false, 1
	defer t.CloseIdleConnections()
	probe := *d.probe
	probe.Transport = t
	for _, p := range paths {
		h, err := textAt(ctx, &probe, "http://"+address+p)
		switch {
		case !hashForm(h):
			return "", "a route that tells the configuration didn't answer with one", errors.Is(err, syscall.ECONNREFUSED)
		case hash != "" && h != hash:
			return "", "its routes tell different configurations: it has part of a new one", false
		}
		hash = h
	}
	return hash, "", false
}

// textAt is the short text that an address answers with, or nothing. The error is only that of the connection.
func textAt(ctx context.Context, probe *http.Client, address string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", nil
	}
	answer, err := probe.Do(req)
	if err != nil {
		return "", err
	}
	defer answer.Body.Close()
	body, err := io.ReadAll(io.LimitReader(answer.Body, 64))
	if err != nil || answer.StatusCode != http.StatusOK {
		return "", nil
	}
	return string(body), nil
}

// version is the version of agentgateway in a copy: the tag or the digest of its image.
func version(pod corev1.Pod) string {
	image := ""
	for i, c := range pod.Spec.Containers {
		if i == 0 || c.Name == "agentgateway" {
			image = c.Image
		}
	}
	if _, digest, ok := strings.Cut(image, "@"); ok {
		return digest
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[i+1:]
	}
	return "unknown"
}
