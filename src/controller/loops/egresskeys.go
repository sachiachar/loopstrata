package loops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
)

// egressSecret is in an Org's namespace, with the keys that its agents' profiles add, each under egressKey. A Platform admin makes a key in the
// controller's namespace, and this is the copy that the Org's space may read. policies/controller-rights.yaml names it.
const egressSecret = "egress"

// egressKey is a key's name in the Secret. It begins with the Agent's name, so that each Agent's loop changes its own only. It has the host too,
// so a rule for an earlier host never gets a later key.
func egressKey(agent string, from drivers.SecretKey, host string) string {
	return agent + "." + hashOf([]string{from.Name, from.Key, host})
}

// addKeys copies the keys that the rules name, and gives the rules with the copies. A host whose key can't be used is left out, and r.keys says why.
func (r *release) addKeys(ctx context.Context, rules []drivers.Reach) ([]drivers.Reach, error) {
	var out, keyed []drivers.Reach
	var wrong []error
	secrets, want := map[string]*corev1.Secret{}, map[string][]byte{}
	for _, rule := range rules {
		if len(rule.Add) == 0 {
			out = append(out, rule)
			continue
		}
		add := rule.Add[0] // a profile's rule has one at most
		from := *add.Secret
		s, asked := secrets[from.Name]
		if !asked {
			var err error
			if s, err = r.k.SecretFor(ctx, r.o.Name, from.Name); err != nil {
				return nil, err
			}
			secrets[from.Name] = s
		}
		// One message for all of these: the Agent's owner may not know which Secrets the platform has, or what's in one.
		if s == nil || !drivers.NewCredential(s).Has(from.Key) {
			wrong = append(wrong, &drivers.Error{Reason: "CredentialMissing", Message: fmt.Sprintf("egress to %s: its key can't be used: a Platform admin hasn't made the Secret %s for this Org, or the Secret has no such key",
				strings.Join(rule.Hosts, ", "), from.Name)})
			continue
		}
		credential := drivers.NewCredential(s)
		for _, host := range rule.Hosts {
			err := credential.Allows(host)
			if err != nil && strings.HasSuffix(host, ".svc") && credential.Allows(host+".cluster.local") == nil {
				err = nil // a Service's other name
			}
			if err != nil {
				wrong = append(wrong, err)
				continue
			}
			key := egressKey(r.a.Name, from, host)
			want[key] = s.Data[from.Key]
			keyed = append(keyed, drivers.Reach{Hosts: []string{host}, Ports: rule.Ports, Plain: rule.Plain,
				Add: []drivers.Added{{Header: add.Header, Prefix: add.Prefix, Secret: &drivers.SecretKey{Namespace: r.o.Name, Name: egressSecret, Key: key}}}})
		}
	}
	has, err := keepEgress(ctx, r.k, drivers.Org{Name: r.o.Name, UID: r.o.UID}, r.a.Name, want)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		return nil, err
	} else if err != nil {
		wrong = append(wrong, err)
	}
	for _, rule := range keyed {
		if has[rule.Add[0].Secret.Key] {
			out = append(out, rule)
		}
	}
	r.keys = joined(wrong)
	return out, nil
}

// joined is one *Error with the reason of the first, and what each says once.
func joined(all []error) error {
	var first *drivers.Error
	var texts []string
	for _, err := range all {
		if e, ok := errors.AsType[*drivers.Error](err); ok {
			if first == nil {
				first = e
			}
			if !slices.Contains(texts, e.Message) {
				texts = append(texts, e.Message)
			}
		}
	}
	if first == nil {
		return nil
	}
	return &drivers.Error{Reason: first.Reason, Message: strings.Join(texts, "; ")}
}

// keepEgress lets an Agent have these keys in its Org's Secret and no others, and takes away those of Agents that are gone. One write does both. It
// says which of them are there now. An *Error says why not all are: then those that were there stay usable, since a moment without the API server
// takes no right away. Any other error says that nothing was found out.
func keepEgress(ctx context.Context, k *engine.Kit, o drivers.Org, agent string, want map[string][]byte) (map[string]bool, error) {
	var has map[string]bool
	var err error
	for range 5 { // another Agent of the Org can write at the same time
		var clash bool
		if has, clash, err = tryEgress(ctx, k, o, agent, want); !clash {
			break
		}
	}
	return has, err
}

func tryEgress(ctx context.Context, k *engine.Kit, o drivers.Org, agent string, want map[string][]byte) (has map[string]bool, clash bool, err error) {
	there, err := findSecret(ctx, k, o, egressSecret)
	if e, ok := errors.AsType[*drivers.Error](err); ok && (e.Reason == "NotOurs" || e.Reason == "Refused") {
		if len(want) == 0 { // a team's own Secret, or the Org's namespace isn't set up yet
			return nil, false, nil
		}
		return nil, false, err
	} else if err != nil {
		return nil, false, errors.New(err.Error())
	}
	old := or(there)
	// Read after the Secret: an Agent whose key is in it was there before.
	agents := &v1alpha1.AgentList{}
	if err := k.List(ctx, agents, client.InNamespace(o.Name)); err != nil {
		return nil, false, err
	}
	data := maps.Clone(want)
	if data == nil {
		data = map[string][]byte{}
	}
	for key, value := range old.Data {
		whose, _, _ := strings.Cut(key, ".")
		if whose != agent && slices.ContainsFunc(agents.Items, func(a v1alpha1.Agent) bool { return a.Name == whose }) {
			data[key] = value
		}
	}
	now := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: egressSecret, Namespace: o.Name, Labels: map[string]string{engine.OwnerLabel: string(o.UID), credentialLabel: "true"}}, Data: data}
	what := "change"
	switch {
	case there == nil && len(data) == 0, there != nil && len(data) > 0 && maps.Equal(old.Labels, now.Labels) && maps.EqualFunc(old.Data, data, slices.Equal):
	case there == nil:
		what, err = "make", k.Create(ctx, now)
	case len(data) == 0 || or(old.Immutable): // one that nobody can change can be made again
		what = "remove"
		err = client.IgnoreNotFound(k.Delete(ctx, there, client.Preconditions{UID: &old.UID, ResourceVersion: &old.ResourceVersion}))
		if err == nil && len(data) > 0 {
			return nil, true, drivers.TryAgain("the Secret %s is made again", egressSecret)
		}
	default:
		now.ResourceVersion, now.Type = old.ResourceVersion, old.Type
		err = k.Update(ctx, now)
	}
	has = map[string]bool{}
	for key := range want {
		_, was := old.Data[key]
		has[key] = err == nil || was
	}
	return has, apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err), written(err, what, egressSecret)
}
