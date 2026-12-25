package loops_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

// via is the cluster, with something between the controller and the API server.
func via(between func(*http.Request, http.RoundTripper) (*http.Response, error)) *testcluster.Cluster {
	c := *cluster
	c.Config = rest.CopyConfig(c.Config)
	c.Config.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return roundTripper(func(r *http.Request) (*http.Response, error) { return between(r, next) })
	})
	return &c
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// through lets the fuse count what the controller writes at the API server. The Lease isn't counted and goes on: a killed controller keeps it
// for 15 s, and these tests would only wait for that. cmd/controller tests who leads.
func (f *fuse) through(r *http.Request, next http.RoundTripper) (*http.Response, error) {
	dead := errors.New("the controller is dead")
	switch {
	case strings.Contains(r.URL.Path, "/leases") || strings.Contains(r.URL.Path, "/events"):
		return next.RoundTrip(r)
	case f.isBurnt():
		return nil, dead
	case r.Method == http.MethodGet:
		return next.RoundTrip(r)
	}
	var answer *http.Response
	var err error
	if !f.write(func() { answer, err = next.RoundTrip(r) }) {
		if answer != nil {
			answer.Body.Close()
		}
		return nil, dead
	}
	return answer, err
}

// The controller is killed after each single write, at the API server and at the products. The next one goes on, and the end is the same as
// for a controller that nobody killed.
func TestTheOrgsLoopCanBeKilledAnywhere(t *testing.T) {
	putSecret(t, "tracing", "traces.example.net", "public-key", "secret-key")
	orgPlatform(t, func(p *v1alpha1.Platform) {
		p.Spec.Providers["tracing"] = v1alpha1.Provider{Driver: "langfuse", URL: "https://traces.example.net", Credential: &v1alpha1.Secret{Name: "tracing"}}
		p.Spec.Use.Traces = "tracing"
	})
	for what, c := range map[string]struct {
		least   int // writes, so that the test notices if it kills nothing
		prepare func(products, *v1alpha1.Org)
	}{
		// Namespace, RoleBinding, place, two roles, how to check a token, space, the list, the status while it waits, the restart, the key for traces, the status.
		"new": {12, func(products, *v1alpha1.Org) {}},
		// It has a place already, with one role too many and one too few. So it needs one write less.
		"known": {11, func(p products, o *v1alpha1.Org) { p.login.put(o.Name, place{o.UID, []string{"old", "b"}}) }},
	} {
		t.Run(what, func(t *testing.T) {
			// end is all that's there in the end, without what differs between two Orgs.
			end := func(t *testing.T, p products, o *v1alpha1.Org) string {
				ns, b := namespaceOf(t, o.Name), &rbacv1.RoleBinding{}
				if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: o.Name, Name: "loopstrata"}, b); err != nil {
					t.Fatal(err)
				}
				for i := range o.Status.Conditions {
					o.Status.Conditions[i].LastTransitionTime = ""
				}
				key := tracesSecretOf(t, o.Name)
				if key == nil {
					t.Fatal("it has no key for its traces")
				}
				signIn := signInOf(t, o.Name)
				if signIn == nil {
					t.Fatal("nothing says how to check its tokens")
				}
				all := fmt.Sprintf("%v %v\n%v\n%v %v\n%v %v %s\n%v\n%v %v %v %v\n%+v", signIn.Labels, signIn.Data, ns.Labels, b.RoleRef, b.Subjects, key.Labels, key.Annotations, key.Data, p.login.get(o.Name), p.ate.spaces, p.ate.readers, p.ate.inForce, p.ate.changed.IsZero(), o.Status)
				return strings.NewReplacer(string(o.UID), "<uid>", string(o.UID[:8]), "<uid8>", o.Name, "<org>").Replace(all)
			}
			// A run is a test of its own, so that its Org is gone before the next: a new controller would do the work for that one too.
			run := func(name string, writes int) (killed bool, is string) {
				t.Run(name, func(t *testing.T) {
					p, f := newProducts(), newFuse(writes)
					p.ate.share = 300 * time.Millisecond // there's one Org, and many runs
					o := newOrg(t, "crash-"+what+"-"+name, "a", "b")
					c.prepare(p, o)
					t.Run("first", func(t *testing.T) {
						via(f.through).Start(t, p.drivers(f), loops.Org)
						testcluster.Eventually(t, func() error {
							if killed = f.isBurnt(); killed {
								return nil
							}
							if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
								return err
							}
							if n := len(o.Status.Conditions); n == 0 || o.Status.Conditions[n-1].Status != "True" {
								return fmt.Errorf("neither killed nor Ready: %+v", o.Status)
							}
							// That write can be the one that kills it. It has the lock until it's over.
							f.mu.Lock()
							defer f.mu.Unlock()
							killed = f.isBurnt()
							return nil
						})
					})
					if killed {
						t.Run("next", func(t *testing.T) {
							cluster.Start(t, p.drivers(nil), loops.Org)
							orgReady(t, o)
						})
					}
					orgReady(t, o)
					is = end(t, p, o)
				})
				return killed, is
			}

			_, want := run("never", 1000)
			n := 1
			for ; n < 30; n++ {
				killed, got := run(fmt.Sprintf("after-%d", n), n)
				if got != want {
					t.Errorf("killed after write %d, the end is\n%s\nand not\n%s", n, got, want)
				}
				if !killed {
					break
				}
			}
			t.Logf("killed after each of %d writes", n-1)
			if n-1 < c.least {
				t.Errorf("that's fewer than %d, so it left some out", c.least)
			}
		})
	}
}

// For a moment, the copy in memory has an Org that's gone, or the one before of the same name. A namespace with its mark would keep the new
// one out for ever. With the spec before, a new role would be removed.
func TestNothingIsMadeForAnOrgThatIsGoneOrChanged(t *testing.T) {
	orgPlatform(t, nil)
	replace := func(r *http.Response, old, with string) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(old)) {
			t.Errorf("the API server's answer has no %s: %s", old, body)
		}
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(bytes.Replace(body, []byte(old), []byte(with), 1))), -1
		r.Header.Del("Content-Length")
	}
	for what, answer := range map[string]func(*http.Response, *v1alpha1.Org){
		"gone": func(r *http.Response, _ *v1alpha1.Org) {
			r.StatusCode = http.StatusNotFound
			r.Body = io.NopCloser(strings.NewReader(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
			r.ContentLength = -1
		},
		"again": func(r *http.Response, o *v1alpha1.Org) {
			replace(r, string(o.UID), "00000000-0000-0000-0000-000000000000")
		},
		"going": func(r *http.Response, _ *v1alpha1.Org) {
			replace(r, `"metadata":{`, `"metadata":{"deletionTimestamp":"2026-01-01T00:00:00Z",`)
		},
		"changed": func(r *http.Response, _ *v1alpha1.Org) { replace(r, `"generation":1`, `"generation":2`) },
	} {
		t.Run(what, func(t *testing.T) {
			o, asked := newOrg(t, "org-stale-"+what, "a"), make(chan struct{}, 100)
			p := newProducts()
			via(func(r *http.Request, next http.RoundTripper) (*http.Response, error) {
				got, err := next.RoundTrip(r)
				if err == nil && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/orgs/"+o.Name) {
					answer(got, o)
					asked <- struct{}{}
				}
				return got, err
			}).Start(t, p.drivers(nil), loops.Org)
			select {
			case <-asked:
			case <-time.After(20 * time.Second):
				t.Fatal("the loop didn't ask the API server")
			}
			time.Sleep(time.Second)
			if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: o.Name}, &metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"}}); !apierrors.IsNotFound(err) {
				t.Errorf("has a namespace: %v", err)
			}
			if p.login.writes+p.ate.writes > 0 {
				t.Error("made something at a product")
			}
		})
	}
}

// refused is an answer of the API server that says no, in words that nobody may see.
func refused(r *http.Request, code int) *http.Response {
	body := fmt.Sprintf(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":%q,"code":%d,"message":"a webhook says %s"}`,
		map[int]string{403: "Forbidden", 500: "InternalError"}[code], code, password)
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

// The API server says no, in words that can be another program's. Nobody but the log gets those.
func TestWhatTheAPIServerRefuses(t *testing.T) {
	orgPlatform(t, nil)
	for what, c := range map[string]struct {
		method, path      string
		code              int
		condition, reason string
		says              string
	}{
		"namespace": {http.MethodPost, "/api/v1/namespaces", http.StatusForbidden, "NamespaceReady", "Refused", "refuses to create namespace"},
		"binding":   {http.MethodPost, "/rolebindings", http.StatusForbidden, "NamespaceReady", "Refused", "refuses to create RoleBinding"},
		"secret":    {http.MethodGet, "/secrets/login", http.StatusInternalServerError, "IdentityReady", "NoAnswer", "didn't give its Secret"},
	} {
		t.Run(what, func(t *testing.T) {
			via(func(r *http.Request, next http.RoundTripper) (*http.Response, error) {
				if r.Method != c.method || !strings.HasSuffix(r.URL.Path, c.path) {
					return next.RoundTrip(r)
				}
				return refused(r, c.code), nil
			}).Start(t, newProducts().drivers(nil), loops.Org)
			if m := orgIs(t, newOrg(t, "org-refused-"+what, "a"), c.condition, "False", c.reason); !strings.Contains(m, c.says) { // it looks for the password too
				t.Error(m)
			}
		})
	}
}

// withoutPolicy turns an admission policy off, as a cluster admin can, and returns what turns it on again. `refused` is what it refuses.
func withoutPolicy(t *testing.T, name string, refused func() error) (on func()) {
	t.Helper()
	b := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: name}, b); err != nil {
		t.Fatal(err)
	}
	if err := cluster.Admin.Delete(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	return func() {
		b.ObjectMeta = metav1.ObjectMeta{Name: name}
		if err := cluster.Admin.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		testcluster.Eventually(t, func() error {
			if refused() == nil {
				return errors.New("the policy isn't on again")
			}
			return nil
		})
	}
}
