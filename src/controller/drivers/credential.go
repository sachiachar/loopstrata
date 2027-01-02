package drivers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// HostsAnnotation is on a Secret, and says where its values may be sent: host names with commas between them, and no wildcards.
const HostsAnnotation = "loopstrata.org/hosts"

// OrgAnnotation is on a Secret in the controller's namespace, and names the one Org whose resources may use it. The Platform and the Orgs themselves are
// written by the Platform's admins, and name any Secret there. All else, an Org's team can write: it gets only what has its Org's name.
const OrgAnnotation = "loopstrata.org/org"

// Credential is the values of a Secret. To get one, a driver must say where it will send it, and the Secret must name that host:
//
//	key, err := p.Credential.Value("api-key", address)
//
// Why: an address is in a resource, and other people can change that than those who gave the key. Nobody gets a key by changing an address.
// Printed or logged, a Credential shows nothing.
type Credential struct {
	secret string
	// value is a function, since fmt prints all else that it finds: in another struct's unexported field, it doesn't call Format.
	value func(key string) []byte
	hosts []string
}

// NewCredential reads a Secret: its values, and the hosts in its annotation.
func NewCredential(s *corev1.Secret) Credential {
	c := Credential{secret: s.Name, value: func(key string) []byte { return s.Data[key] }}
	for h := range strings.SplitSeq(s.Annotations[HostsAnnotation], ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			c.hosts = append(c.hosts, h)
		}
	}
	return c
}

// Has says whether the Secret has a value for each of the keys.
func (c Credential) Has(keys ...string) bool {
	return !slices.ContainsFunc(keys, func(k string) bool { return c.value == nil || len(c.value(k)) == 0 })
}

// Allows says whether the Secret names each of the hosts. Ask before anything else is done with them.
func (c Credential) Allows(hosts ...string) error {
	for _, h := range hosts {
		if !slices.Contains(c.hosts, strings.ToLower(h)) {
			return &Error{Reason: "HostNotAllowed", Message: fmt.Sprintf("Secret %s doesn't name the host %s in its annotation %s, so nothing was sent there", c.secret, h, HostsAnnotation)}
		}
	}
	return nil
}

// Value is the value of a key, to send to this address and no other. Ask for it at each request, with the address of that request.
func (c Credential) Value(key string, to *url.URL) (string, error) {
	if err := c.Allows(to.Hostname()); err != nil {
		return "", err
	}
	if !c.Has(key) {
		return "", &Error{Reason: "CredentialMissing", Message: fmt.Sprintf("Secret %s has no key %s", c.secret, key)}
	}
	return string(c.value(key)), nil
}

// Format is what fmt calls, for every verb. So no log line or error can have a value by mistake.
func (Credential) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "(a credential)") }

// MarshalJSON gives the Secret's name and hosts, and never a value. A record or a hash can then hold a Credential.
func (c Credential) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Secret string   `json:"secret,omitempty"`
		Hosts  []string `json:"hosts,omitempty"`
	}{c.secret, c.hosts})
}
