package kubelog_test

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"loopstrata.org/controller/drivers/kubelog"
	"loopstrata.org/controller/testlog"
)

// Each call has a line, which names the object. What's in the object, and the API server's words, stay out.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestTheKubernetesClientsCallsAreInTheDebugLog(t *testing.T) {
	kube := kubelog.Calls("substrate", fake.NewClientBuilder().Build())
	secret := func() *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "acme", Name: "key", Annotations: map[string]string{"a": "hunter2"}}, Data: map[string][]byte{"k": []byte("hunter2")}}
	}
	there := secret()
	for _, c := range []struct {
		line, answer string
		do           func(context.Context) error
	}{
		{"create Secret acme/key", "OK", func(ctx context.Context) error { return kube.Create(ctx, there) }},
		{"create Secret acme/key", "AlreadyExists", func(ctx context.Context) error { return kube.Create(ctx, secret()) }},
		{"get Secret acme/key", "OK", func(ctx context.Context) error { return kube.Get(ctx, client.ObjectKeyFromObject(there), there) }},
		{"get Secret acme/none", "NotFound", func(ctx context.Context) error {
			return kube.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "none"}, &corev1.Secret{})
		}},
		{"update Secret acme/key", "OK", func(ctx context.Context) error { return kube.Update(ctx, there) }},
		{"patch Secret acme/key", "OK", func(ctx context.Context) error {
			return kube.Patch(ctx, there, client.RawPatch("application/merge-patch+json", []byte(`{"data":{"k":"aHVudGVyMg=="}}`)))
		}},
		{"list SecretList acme/", "OK", func(ctx context.Context) error {
			return kube.List(ctx, &corev1.SecretList{}, client.InNamespace("acme"))
		}},
		{"delete Secret acme/key", "OK", func(ctx context.Context) error { return kube.Delete(ctx, there) }},
	} {
		ctx, lines := testlog.Debug(t.Context())
		if err := c.do(ctx); (err == nil) != (c.answer == "OK") {
			t.Errorf("%s: %v", c.line, err)
		}
		want := `"driver":"substrate","call":"` + c.line + `","answer":"` + c.answer + `","took"`
		if len(lines()) != 1 || !strings.Contains(lines()[0], want) {
			t.Errorf("no %s in %v", want, lines())
		}
		if text := strings.Join(lines(), ""); strings.Contains(text, "hunter2") || strings.Contains(text, "aHVudGVyMg") {
			t.Errorf("%s: a Secret's content is in the log: %s", c.line, text)
		}
	}
}
