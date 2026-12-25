package view

import (
	"encoding/json"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/api/v1alpha1"
)

const (
	signInPrefix = "signin-"
	policyPrefix = "policy-"
	// recordKey is the key of a record in its ConfigMap.
	recordKey = "record"
	// recordFormat is the only format that this version knows.
	recordFormat = 1
)

// SignIn is signin-<org>: how to check a token of the Org's users. docs/AGENT-PROXY.md#what-the-controller-gives-it has an example.
type SignIn struct {
	Format     int       `json:"format"`
	OrgUID     types.UID `json:"orgUid"`
	Issuer     string    `json:"issuer"`
	Keys       string    `json:"keys"`
	Algorithms []string  `json:"algorithms"`
	Org        struct {
		From string `json:"from"`
		Is   string `json:"is"`
	} `json:"org"`
	User   string `json:"user"`
	Roles  string `json:"roles"`
	Person string `json:"person"`
}

// Policy is policy-<org>: the policy in force, as far as the proxy needs it. docs/AGENT-PROXY.md#who-may-use-an-agent has an example.
type Policy struct {
	Format int       `json:"format"`
	OrgUID types.UID `json:"orgUid"`
	Hash   string    `json:"hash"`
	// Agents has the uid of each Agent that the policy was accepted for.
	Agents map[string]types.UID      `json:"agents"`
	Spec   v1alpha1.AccessPolicySpec `json:"spec"`
}

// record is one of the two. Both are nil if it can't be read, or has a format that this version doesn't know.
type record struct {
	signIn *SignIn
	policy *Policy
}

func isRecord(name string) bool {
	return strings.HasPrefix(name, signInPrefix) || strings.HasPrefix(name, policyPrefix)
}

func readRecord(cm *corev1.ConfigMap) *record {
	text := []byte(cm.Data[recordKey])
	if strings.HasPrefix(cm.Name, signInPrefix) {
		s := &SignIn{}
		if json.Unmarshal(text, s) != nil || s.Format != recordFormat {
			s = nil
		}
		return &record{signIn: s}
	}
	p := &Policy{}
	if json.Unmarshal(text, p) != nil || p.Format != recordFormat {
		p = nil
	}
	return &record{policy: p}
}
