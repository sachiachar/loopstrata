package loops_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// The stand-ins for reaching a provider, and for a service that serves models. They're in test files only, so no program can have them.

// password is the value of every key of every Secret here. It must show up at the right hosts, and nowhere else.
const password = "hunter2"

// network is every host there is: how each answers, and what it was sent.
type network struct {
	products
	mu    sync.Mutex
	how   map[string]string   // by host; it's fine if none. `answer` has the others
	asked map[string]int      // by host
	got   map[string][]string // the credentials that a host was sent
}

func (n *network) set(host, how string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.how[host] = how
}

// of is how often a host was asked, and what it got.
func (n *network) of(host string) (int, []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.asked[host], slices.Clone(n.got[host])
}

func (n *network) answer(ctx context.Context, host, credential string) error {
	n.mu.Lock()
	n.asked[host]++
	if credential != "" {
		n.got[host] = append(n.got[host], credential)
	}
	how := n.how[host]
	if how == "loses one answer" {
		n.how[host] = ""
	}
	n.mu.Unlock()
	switch how {
	case "down", "loses one answer":
		return drivers.TryAgain("nothing answers")
	case "slow":
		<-ctx.Done()
		return ctx.Err()
	case "refuses":
		return drivers.Refused("it doesn't take the credential")
	case "raw": // a mistake in a driver: it passes on what the product said
		return errors.New("401: the password " + credential + password + " is wrong")
	case "crashes":
		panic("at the password " + password)
	}
	return nil
}

// caller is a driver. It sends its credential to the provider's url, and to its tokenUrl if it has one.
type caller struct {
	*network
	key       string // of the value that it sends. Empty for a service that serves models, which must get no credential here
	elsewhere string // a mistake in a driver: it sends the credential here too, and doesn't say so in Hosts
}

func (caller) Hosts(p drivers.Provider) []string {
	if to, _ := p.Config["tokenUrl"].(string); to != "" {
		u, err := url.Parse(to)
		if err != nil {
			panic(err)
		}
		return []string{u.Hostname()}
	}
	return nil
}

func (c caller) Check(ctx context.Context, p drivers.Provider) error {
	if c.key == "" {
		host := "api.models.example.net" // fixed in the code of a driver that needs no url
		if p.URL != "" {
			host = hostOf(p.URL)
		}
		for _, key := range []string{"api-key", "client-id", "client-secret"} {
			if p.Credential.Has(key) {
				return c.answer(ctx, host, "a credential that the controller mustn't send")
			}
		}
		return c.answer(ctx, host, "")
	}
	for _, address := range []string{p.URL, c.elsewhere} {
		if address == "" {
			continue
		}
		to, err := url.Parse(address)
		if err != nil {
			return drivers.Refused("its url can't be read")
		}
		value, err := p.Credential.Value(c.key, to)
		if err != nil {
			return err
		}
		if err := c.answer(ctx, to.Hostname(), value); err != nil {
			return err
		}
	}
	return nil
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		panic(err)
	}
	return u.Hostname()
}

// identity is a caller that keeps Orgs too.
type identity struct{ caller }

func (i identity) KeepOrg(ctx context.Context, p drivers.Provider, o drivers.Org, roles []string) (string, error) {
	if err := i.Check(ctx, p); err != nil { // each call signs in
		return "", err
	}
	return loginDriver{login: i.login}.KeepOrg(ctx, p, o, roles)
}

func (i identity) RemoveOrg(ctx context.Context, p drivers.Provider, o drivers.Org) error {
	if err := i.Check(ctx, p); err != nil {
		return err
	}
	return loginDriver{login: i.login}.RemoveOrg(ctx, p, o)
}

func (identity) SignIn(p drivers.Provider, o drivers.Org, place string) (drivers.SignIn, error) {
	return loginDriver{}.SignIn(p, o, place)
}

func (identity) Token(p drivers.Provider, o drivers.Org, place, audience string) (drivers.Token, error) {
	return loginDriver{}.Token(p, o, place, audience)
}

func (i identity) KeepAgent(ctx context.Context, p drivers.Provider, o drivers.Org, place string, a drivers.Agent, audiences []string, renew bool) (drivers.AgentClient, error) {
	if err := i.Check(ctx, p); err != nil {
		return drivers.AgentClient{}, err
	}
	return loginDriver{login: i.login}.KeepAgent(ctx, p, o, place, a, audiences, renew)
}

func (identity) RemoveAgent(ctx context.Context, p drivers.Provider, o drivers.Org, place string, a drivers.Agent) error {
	return loginDriver{}.RemoveAgent(ctx, p, o, place, a)
}

func (i identity) Agents(ctx context.Context, p drivers.Provider, o drivers.Org, place string) ([]drivers.Agent, error) {
	return loginDriver{login: i.login}.Agents(ctx, p, o, place)
}

func (identity) TokenRequests(p drivers.Provider, o drivers.Org, place, audience string) (drivers.TokenRequests, error) {
	return loginDriver{}.TokenRequests(p, o, place, audience)
}

// store is a caller that keeps Orgs' projects too.
type store struct{ caller }

func (s store) KeepProject(ctx context.Context, p drivers.Provider, o drivers.Org) (drivers.Project, error) {
	if err := s.Check(ctx, p); err != nil {
		return drivers.Project{}, err
	}
	return tracingDriver{tracing: s.tracing}.KeepProject(ctx, p, o)
}

// modelService is a caller that also says where its Models are, for a gateway that can deploy.
type modelService struct{ caller }

func (modelService) Address(p drivers.Provider) string {
	return service{fixed: "https://api.models.example.net"}.Address(p)
}

// acmes is a network, and all the drivers that examples/acme needs, and acme below.
func acmes() (*network, drivers.Set) {
	n := &network{products: newProducts(), how: map[string]string{}, asked: map[string]int{}, got: map[string][]string{}}
	return n, drivers.Set{
		"keycloak":              identity{caller{network: n, key: "client-secret"}},
		"agentgateway":          caller{network: n}, // it needs no credential
		"akamai-ai-api-manager": caller{network: n, key: "deploy-key"},
		"ragflow":               caller{network: n, key: "api-key"},
		"langfuse":              store{caller{network: n, key: "secret-key"}},
		"s3":                    caller{network: n, key: "secretAccessKey"},
		"anthropic":             caller{network: n},
		"openai-compatible":     caller{network: n},
		"substrate":             ateDriver{ate: n.ate},
	}
}

// acmeSecrets is the hosts and the keys of each provider's Secret.
var acmeSecrets = map[string]struct {
	hosts string
	keys  []string
}{
	"login":          {"auth.example.net", []string{"client-id", "client-secret"}},
	"ai-gateway":     {"ai-gateway.example.net", []string{"deploy-key"}},
	"mcp-gateway":    {"mcp-gateway.example.net", []string{"deploy-key"}},
	"anthropic":      {"ai-gateway.example.net,gateway.example.net", []string{"api-key"}},
	"in-house":       {"models.internal.example.net,login.internal.example.net,ai-gateway.example.net,gateway.example.net", []string{"api-key", "client-id", "client-secret"}},
	"knowledge-base": {"ragflow.example.net", []string{"api-key"}},
	"traces-acme":    {"traces-acme.example.net", []string{"public-key", "secret-key"}},
	"traces-birch":   {"traces-birch.example.net", []string{"public-key", "secret-key"}},
	"audit-records":  {"storage.example.net", []string{"accessKeyId", "secretAccessKey"}},
}

func putSecret(t *testing.T, name, hosts string, keys ...string) {
	t.Helper()
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		StringData: map[string]string{}}
	for _, key := range keys {
		s.StringData[key] = password
	}
	if err := client.IgnoreNotFound(cluster.Admin.Delete(t.Context(), s.DeepCopy())); err != nil {
		t.Fatal(err)
	}
	put(t, cluster.Admin, s)
}

// put makes an object until the test ends.
func put(t *testing.T, by client.Client, o client.Object) {
	t.Helper()
	if err := by.Create(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.IgnoreNotFound(by.Delete(context.Background(), o)); err != nil {
			t.Error(err)
		}
		if _, ours := o.(v1alpha1.Object); ours { // the controller may have stopped, and then nobody cleans up
			if err := client.IgnoreNotFound(letGo(o)); err != nil {
				t.Error(err)
			}
		}
	})
}

// letGo takes the finalizers from a resource that's being deleted, as a person may.
func letGo(o client.Object) error {
	return cluster.Admin.Patch(context.Background(), o.DeepCopyObject().(client.Object), client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`)))
}

// acme puts the Platform of examples/acme in the cluster, after a change, and all its Secrets. It also has two gateways that can do what agentgateway's
// driver can't yet, and a model service that takes OAuth.
func acme(t *testing.T, change func(*v1alpha1.Platform)) *v1alpha1.Platform {
	t.Helper()
	for name, s := range acmeSecrets {
		putSecret(t, name, s.hosts, s.keys...)
	}
	docs, err := testcluster.Read(testcluster.Root() + "/examples/acme/platform.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := &v1alpha1.Platform{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(docs[0].Object, p); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ai-gateway", "mcp-gateway"} {
		p.Spec.Providers[name] = v1alpha1.Provider{Driver: "akamai-ai-api-manager", URL: "https://" + name + ".example.net", Credential: &v1alpha1.Secret{Name: name}, Config: map[string]any{"project": name}}
	}
	service := p.Spec.Providers["in-house"]
	service.Config = map[string]any{"auth": "oauth", "tokenUrl": "https://login.internal.example.net/oauth/token"}
	p.Spec.Providers["in-house"] = service
	if change != nil {
		change(p)
	}
	put(t, cluster.Git, p)
	return p
}

// hosted makes the Platform use the other two gateways, which can sign in with OAuth.
func hosted(p *v1alpha1.Platform) { p.Spec.Use.Models, p.Spec.Use.Tools = "ai-gateway", "mcp-gateway" }

// edit changes a resource's spec, as Argo CD does.
func edit[T v1alpha1.Object](t *testing.T, o T, change func(T)) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error { // a loop may write the status meanwhile
		if err := cluster.Git.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			return err
		}
		change(o)
		return cluster.Git.Update(t.Context(), o)
	}); err != nil {
		t.Fatal(err)
	}
}

// onProvider changes one provider of a Platform.
func onProvider(name string, change func(*v1alpha1.Provider)) func(*v1alpha1.Platform) {
	return func(p *v1alpha1.Platform) {
		one := p.Spec.Providers[name]
		change(&one)
		p.Spec.Providers[name] = one
	}
}

// becomes waits until a condition is so, for the newest spec, and gives its message.
func becomes(t *testing.T, o v1alpha1.Object, condition, is, reason string) string {
	t.Helper()
	var message string
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			return err
		}
		for _, c := range o.Head().Conditions {
			if c.Type == condition && c.Status == is && c.Reason == reason && c.ObservedGeneration == o.GetGeneration() {
				message = c.Message
				return nil
			}
		}
		return fmt.Errorf("%s isn't %s %s %s: %+v", o.GetName(), condition, is, reason, o.Head().Conditions)
	})
	return message
}

// conditionOf is a condition as it was last read.
func conditionOf(o v1alpha1.Object, condition string) status.Condition {
	for _, c := range o.Head().Conditions {
		if c.Type == condition {
			return c
		}
	}
	return status.Condition{}
}
