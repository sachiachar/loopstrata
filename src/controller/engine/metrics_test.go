package engine_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// tokenOf makes a service account and gives a token of it. No audience means the API server's.
func tokenOf(t *testing.T, name string, role string, audiences ...string) string {
	t.Helper()
	a := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}}
	create(t, cluster.Admin, a)
	if role != "" {
		create(t, cluster.Admin, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "default", Name: name}},
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role}})
	}
	r := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{Audiences: audiences}}
	if err := cluster.Admin.SubResource("token").Create(t.Context(), a, r); err != nil {
		t.Fatal(err)
	}
	return r.Status.Token
}

// Only a token with the right to read the controller's metrics, and made for them, gets them. They show what isn't True, a loop that's
// late and a Hold that hasn't stopped its agent. They never have a token or what a provider or a person wrote.
//
// Rule: docs/CONTROLLER.md#who-may-read-the-metrics
func TestTheMetrics(t *testing.T) {
	const reader = "loopstrata-metrics-reader" // in policies/controller-rights.yaml
	// It may read the API server's metrics, and not these.
	create(t, cluster.Admin, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "reads-other-metrics"}, Rules: []rbacv1.PolicyRule{{NonResourceURLs: []string{"/metrics"}, Verbs: []string{"get"}}}})
	good := tokenOf(t, "metrics-good", reader, engine.MetricsAudience)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	c := *cluster
	c.Metrics = address
	var fails atomic.Bool
	fails.Store(true)
	c.Start(t, nil, engine.For("model", func(ctx context.Context, k *engine.Kit, m *v1alpha1.Model) (time.Duration, error) {
		if m.Name == "metrics-fails" && fails.Load() {
			return 0, drivers.TryAgain("a-provider's-words")
		}
		j := engine.Judged{}
		if m.Name == "metrics-bad" {
			j.False("Available", "NoAnswer", "a-provider's-words")
		} else {
			j.True("Available")
			j.True(status.Ready)
		}
		return time.Hour, k.WriteStatus(ctx, m, m, j)
	}), engine.For("model-idle", func(context.Context, *engine.Kit, *v1alpha1.Model) (time.Duration, error) { return time.Hour, nil }))

	// Its certificate is its own, and nobody can check it. So the token is good for nothing else.
	web := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	asks := func(headers ...string) (int, string) {
		r, _ := http.NewRequestWithContext(t.Context(), "GET", "https://"+address+"/metrics", nil)
		r.Header["Authorization"] = headers
		a, err := web.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b)
	}
	testcluster.Eventually(t, func() error {
		if s, b := asks("Bearer " + good); s != 200 {
			return fmt.Errorf("the reader gets %d %s", s, b)
		}
		return nil
	})
	for what, x := range map[string]struct {
		headers []string
		status  int
	}{
		"no token":                         {nil, 401},
		"an empty token":                   {[]string{"Bearer "}, 401},
		"a made-up token":                  {[]string{"Bearer made-up"}, 401},
		"another scheme":                   {[]string{"Basic " + good}, 401},
		"two headers":                      {[]string{"Bearer " + good, "Bearer " + good}, 401},
		"a long token":                     {[]string{"Bearer " + strings.Repeat("a", 17<<10)}, 401},
		"a token for the API server":       {[]string{"Bearer " + tokenOf(t, "metrics-api", reader)}, 401},
		"a token without the right":        {[]string{"Bearer " + tokenOf(t, "metrics-nothing", "", engine.MetricsAudience)}, 403},
		"the right to read other metrics":  {[]string{"Bearer " + tokenOf(t, "metrics-other", "reads-other-metrics", engine.MetricsAudience)}, 403},
		"the right to read all of our own": {[]string{"Bearer " + tokenOf(t, "metrics-view", "view", engine.MetricsAudience)}, 403},
	} {
		if s, b := asks(x.headers...); s != x.status || strings.Contains(b, "loopstrata_") || strings.Contains(b, "go_") {
			t.Errorf("%s: %d, and not %d", what, s, x.status)
		}
	}
	if a, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + address + "/metrics"); err == nil {
		if a.Body.Close(); a.StatusCode == 200 {
			t.Error("it answers without TLS")
		}
	}

	lines := func() []string { _, b := asks("Bearer " + good); return strings.Split(b, "\n") }
	has := func(line string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if !slices.Contains(lines(), line) {
				return errors.New("the metrics don't have " + line)
			}
			return nil
		})
	}
	late := func(loop string) (by float64) {
		for _, l := range lines() {
			if n, is := strings.CutPrefix(l, `loopstrata_controller_loop_late_seconds{loop="`+loop+`"} `); is {
				fmt.Sscan(n, &by)
				return by
			}
		}
		t.Fatal("there's no such loop:", loop)
		return 0
	}
	create(t, cluster.Git, model("metrics-good"))
	create(t, cluster.Git, model("metrics-bad"))
	create(t, cluster.Git, model("metrics-fails"))
	hold := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "metrics-hold"}, Spec: v1alpha1.HoldSpec{Agent: "x", Reason: "somebody's-words", By: "system:serviceaccount:" + testcluster.Namespace + ":controller"}}
	create(t, cluster.Status, hold)
	is := func(name, condition, status, reason string) string {
		return fmt.Sprintf(`loopstrata_controller_condition_not_true{condition=%q,kind="Model",name=%q,org="",reason=%q,status=%q} 1`, condition, name, reason, status)
	}
	has(is("metrics-bad", "Available", "False", "NoAnswer"))
	has(is("metrics-bad", "Ready", "False", "NoAnswer"))
	has(`leader_election_master_status{name="` + engine.Lease + `"} 1`)

	// The loop that fails for one Model is late, though it runs well for the others.
	testcluster.Eventually(t, func() error {
		if by := late("model"); by < 2 {
			return fmt.Errorf("the loop is late by %f s", by)
		}
		return nil
	})
	if by := late("model-idle"); by != 0 {
		t.Errorf("the loop that runs well is late by %f s", by)
	}
	all := strings.Join(lines(), "\n")
	for _, s := range []string{"a-provider's-words", "somebody's-words", good, `name="metrics-good"`} {
		if strings.Contains(all, s) {
			t.Errorf("the metrics have %.20s", s)
		}
	}
	for _, l := range lines() {
		if strings.HasPrefix(l, "loopstrata_") && strings.Contains(l, "words") {
			t.Error("the metrics have", l)
		}
	}
	age := `loopstrata_controller_hold_not_stopped_seconds{name="metrics-hold",org="default"} `
	if !strings.Contains(all, age) || strings.Contains(all, age+"-") {
		t.Error("the metrics have no Hold")
	}
	fails.Store(false)
	testcluster.Eventually(t, func() error {
		if by := late("model"); by != 0 {
			return fmt.Errorf("the loop is still late by %f s", by)
		}
		return nil
	})

	// A Hold that's Stopped is no alarm.
	hold.Status.Conditions = []status.Condition{{Type: "InForce", Status: "True", Reason: "InForce", LastTransitionTime: "2026-12-27T00:00:00Z"}, {Type: "Stopped", Status: "True", Reason: "Stopped", LastTransitionTime: "2026-12-27T00:00:00Z"}}
	if err := cluster.Status.Status().Update(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	testcluster.Eventually(t, func() error {
		if strings.Contains(strings.Join(lines(), "\n"), age) {
			return errors.New("the Hold that's Stopped is still there")
		}
		return nil
	})
}
