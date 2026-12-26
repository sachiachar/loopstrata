// Package routes is the format of routes-<org>, which the controller writes and the identity broker reads. Both use this package, so they can't
// disagree. docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker has the design.
package routes

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
)

const (
	// Namespace is the broker's. The records and the agents' credentials are there, and nothing else.
	Namespace = "loopstrata-broker"
	// Prefix is the start of a record's name, before the Org's.
	Prefix = "routes-"
	// Key is where the record is in its ConfigMap.
	Key = "record"
	// Format is the only one that this version knows.
	Format = 1
	// OwnerLabel is on an agent's Secret, with the Agent's uid.
	OwnerLabel = "loopstrata.org/owner"
	// ClientID and ClientSecret are the keys in an agent's Secret.
	ClientID, ClientSecret = "id", "secret"
)

// SecretOf is the name of an agent's Secret. No Org or Agent has `--` in its name.
func SecretOf(org, agent string) string { return org + "--" + agent }

// Routes is one Org's record. No secret is in it.
type Routes struct {
	Format int       `json:"format"`
	Org    string    `json:"org"`
	OrgUID types.UID `json:"orgUid"`
	// Space is the Org's `status.scopes.sandboxes`. The proof of a sandbox names it, and nothing else says which Org calls.
	Space string `json:"space"`
	// Issuer is the one of the Org's tokens, before and after an exchange.
	Issuer string `json:"issuer"`
	// User gives the user's id in a token: the expression of drivers.SignIn, in CEL.
	User string `json:"user"`
	// Audit says that the Org has an `audit`. There's no audit service yet, so the broker then refuses each call.
	Audit  bool             `json:"audit,omitempty"`
	Models *Models          `json:"models,omitempty"`
	Tools  *Tools           `json:"tools,omitempty"`
	Agents map[string]Agent `json:"agents,omitempty"` // by name
}

// Gateway is how the broker gets a token for one.
type Gateway struct {
	Audience string                `json:"audience"`
	Requests drivers.TokenRequests `json:"requests"`
}

// Models is the Org's model gateway, with each Model that it serves for the Org.
type Models struct {
	Gateway
	Models map[string]Model `json:"models,omitempty"` // by name
}

// Model is where one is served. The gateway's driver says both, so the broker knows no product and no format.
type Model struct {
	// Call is the path below MODEL_URL that an agent calls it at, such as chat/completions. Some libraries put v1/ before it.
	Call string `json:"call"`
	URL  string `json:"url"`
}

// Tools is the Org's tool gateway: one address for all of its Tools, over MCP.
type Tools struct {
	Gateway
	URL string `json:"url"`
}

// Agent is one that may have an id.
type Agent struct {
	UID      types.UID `json:"uid"`
	Audience string    `json:"audience"` // its status.audience: a user's token for it has this one
}

var (
	label = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`).MatchString
	call  = regexp.MustCompile(`^[a-z]+(/[a-z]+)*$`).MatchString
)

// Good says whether the record can be used. A part of it that can't makes it bad as a whole: the controller wrote it, so something is wrong.
func (r *Routes) Good() error {
	switch {
	case r.Format != Format:
		return fmt.Errorf("the format %d isn't known", r.Format)
	case !label(r.Org) || r.OrgUID == "" || !label(r.Space) || r.Issuer == "" || r.User == "":
		return errors.New("the org, its uid, its space, its issuer and the user's expression are needed")
	}
	if m := r.Models; m != nil {
		if err := m.good(); err != nil {
			return fmt.Errorf("models: %w", err)
		}
		for name, model := range m.Models {
			if !label(name) || !call(model.Call) {
				return errors.New("a Model has a name or a call that can't be")
			}
			if _, err := Address(model.URL); err != nil {
				return fmt.Errorf("Model %s: %w", name, err)
			}
		}
	}
	if t := r.Tools; t != nil {
		if err := t.good(); err != nil {
			return fmt.Errorf("tools: %w", err)
		}
		if _, err := Address(t.URL); err != nil {
			return fmt.Errorf("tools: %w", err)
		}
	}
	uids := map[types.UID]bool{}
	for name, a := range r.Agents {
		if !label(name) || strings.Contains(name, "--") || a.UID == "" || a.Audience == "" || uids[a.UID] {
			return errors.New("an agent needs a name, a uid of its own and an audience")
		}
		uids[a.UID] = true
	}
	return nil
}

func (g Gateway) good() error {
	if g.Audience == "" || len(g.Requests.User.Form) == 0 || g.Requests.User.TokenIn == "" {
		return errors.New("the audience and the request for a user's token are needed")
	}
	_, err := Address(g.Requests.Address)
	return err
}

// Address is one that a token may be sent to: https, or http to a Service in the cluster. It has no user, query or fragment, and its path has
// nothing that two readers could understand differently. The error doesn't show it.
func Address(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" ||
		strings.ContainsAny(u.EscapedPath(), `%\`) || strings.Contains(u.Path+"/", "/../") || strings.Contains(u.Path+"/", "/./") || strings.Contains(u.Path, "//") {
		return nil, errors.New("an address can't be used")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !inCluster(u.Hostname())) {
		return nil, errors.New("an address must be https, or http to a Service in the cluster")
	}
	return u, nil
}

// inCluster is a host that's a Service in the cluster: `<service>.<namespace>.svc`, with `.cluster.local` or without.
func inCluster(host string) bool {
	labels := strings.Split(strings.TrimSuffix(strings.ToLower(host), ".cluster.local"), ".")
	return len(labels) == 3 && labels[2] == "svc" && labels[0] != "" && labels[1] != ""
}
