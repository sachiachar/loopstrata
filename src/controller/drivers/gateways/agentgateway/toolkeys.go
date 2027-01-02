package agentgateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
)

// The key of a Tool's backend is copied to a Secret of the gateway's, as a model service's is. Three things differ:
//
//   - A Secret never changes. Its name has a hash of the Tool, the host, the Secret with the key and its version. So a new key never goes to the host
//     before, and the old key never to a new host: the backend names the Secret and the host in one write.
//   - Each has a backend of the same name, which no route leads to. The controller may not list Secrets, so it finds the old ones by these.
//   - An old one goes last, once the Org's backend doesn't name it any more.

// toolKey is a Tool's key at the gateway.
type toolKey struct {
	secret         string // the name of the gateway's Secret, and of the backend that stands for it
	header, prefix string
	host           string
	port           int
	key            drivers.Key
}

// auth is what the backend gets: its key, or the user's token.
func (t target) auth() map[string]any {
	if t.key == nil {
		return map[string]any{"passthrough": map[string]any{}}
	}
	header := map[string]any{"name": t.key.header}
	if t.key.prefix != "" {
		header["prefix"] = t.key.prefix
	}
	return map[string]any{"secretRef": map[string]any{"name": t.key.secret, "key": keyInSecret}, "location": map[string]any{"header": header}}
}

// keyOf is the key of a Tool's backend, if its Secret allows both the gateway and the backend.
func (r *renderer) keyOf(org string, t drivers.Tool, what string, to target, keys []drivers.ToolKey) (*toolKey, bool) {
	i := slices.IndexFunc(keys, func(k drivers.ToolKey) bool { return k.Tool == t.UID })
	switch {
	case i < 0 || keys[i].Version == "":
		r.leave(what, "CredentialMissing", "there's no Secret with its key for this Org")
	case !keys[i].Credential.Has(keys[i].Key):
		r.leave(what, "CredentialMissing", "its Secret doesn't have the key that the Tool names")
	case !to.tls && !inCluster(to.host):
		r.leave(what, "HostNotAllowed", "the gateway sends a key over https only, or over http to a Service in the Org's namespace")
	case keys[i].Credential.Allows(r.gateway) != nil:
		r.leave(what, "HostNotAllowed", "its Secret doesn't name the gateway's host %s, so its key isn't copied there", r.gateway)
	case keys[i].Credential.Allows(to.host) != nil:
		r.leave(what, "HostNotAllowed", "its Secret doesn't name the host of its address, so its key isn't sent there")
	default:
		k := keys[i]
		scheme := "http"
		if to.tls {
			scheme = "https"
		}
		sum := sha256.Sum256([]byte(strings.Join([]string{string(t.UID), to.host, k.Key, k.Version}, "\n")))
		name := r.named(org, t.Name, "key-"+hex.EncodeToString(sum[:])[:16])
		return &toolKey{secret: name, header: k.Header, prefix: k.Prefix, host: to.host, port: to.port,
			key: drivers.Key{Secret: name, Owner: t.UID, Credential: k.Credential, Key: k.Key, To: &url.URL{Scheme: scheme, Host: to.host}}}, true
	}
	return nil, false
}

// toolKey adds a Tool's key, and the backend that stands for it.
func (r *renderer) toolKey(k toolKey) {
	r.keys = append(r.keys, k.key)
	r.add(agw, "AgentgatewayBackend", k.secret, k.key.Owner, map[string]string{keyLabel: "true"}, map[string]any{"static": map[string]any{"host": k.host, "port": int64(k.port)}})
}

// isKey says whether an object is a backend that only stands for a Tool's key.
func isKey(o *unstructured.Unstructured) bool { return o.GetLabels()[keyLabel] != "" }

// keyAt is the Secret that a server of an Org's backend gets its key from, or nothing.
func keyAt(server any) string {
	s, _ := server.(map[string]any)
	name, _, _ := unstructured.NestedString(s, "policies", "auth", "secretRef", "name")
	return name
}

// putToolKeys writes the keys of the Tools, each after the backend that stands for it: a Secret without one would never be found again. It gives those
// that couldn't be written.
func (d *Driver) putToolKeys(ctx context.Context, s settings, p drivers.Provider, r drivers.Rendered, gw *url.URL, objects []*unstructured.Unstructured, there map[string]*unstructured.Unstructured) (broken map[string]bool, first error) {
	stands := map[string]*unstructured.Unstructured{}
	for _, o := range objects {
		if isKey(o) {
			stands[o.GetName()] = o
		}
	}
	broken = map[string]bool{}
	for i, err := range each(r.Keys, func(k drivers.Key) error {
		o := stands[k.Secret]
		if o == nil {
			return &drivers.Error{Reason: "NotSupported", Message: "the configuration isn't one that this driver rendered"}
		}
		if err := d.put(ctx, o, there[id(o)]); err != nil {
			return err
		}
		return d.putKey(ctx, s, p.Name, r.Part, gw, k)
	}) {
		if err != nil {
			broken[r.Keys[i].Secret] = true
			if first == nil {
				first = err
			}
		}
	}
	return broken, first
}

// pruneToolKeys removes the Tools' keys that the configuration doesn't have. Call it once no backend names them.
func (d *Driver) pruneToolKeys(ctx context.Context, s settings, provider string, r drivers.Rendered, there map[string]*unstructured.Unstructured) error {
	wanted := map[string]types.UID{}
	for _, k := range r.Keys {
		wanted[k.Secret] = k.Owner
	}
	keep := func(_ string, labels map[string]string, name string) bool {
		owner, ok := wanted[name]
		return ok && labels[ownerLabel] == string(owner)
	}
	var old []*unstructured.Unstructured
	for _, o := range there {
		if isKey(o) && !keep("", o.GetLabels(), o.GetName()) {
			old = append(old, o)
		}
	}
	slices.SortFunc(old, func(a, b *unstructured.Unstructured) int { return strings.Compare(a.GetName(), b.GetName()) })
	for _, err := range each(old, func(o *unstructured.Unstructured) error {
		if err := d.pruneKey(ctx, s, provider, r.Part, o.GetName(), keep); err != nil {
			return err
		}
		return d.remove(ctx, o.DeepCopy(), "to remove the AgentgatewayBackend "+o.GetName())
	}) {
		if err != nil {
			return err
		}
	}
	return nil
}
