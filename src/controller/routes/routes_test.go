package routes

import (
	"encoding/json"
	"testing"

	"loopstrata.org/controller/drivers"
)

func good() *Routes {
	to := func(a string) Gateway {
		return Gateway{Audience: a, Requests: drivers.TokenRequests{Address: "https://login.example.net/token", User: drivers.TokenRequest{TokenIn: "t", Form: map[string]string{"a": "b"}}}}
	}
	return &Routes{Format: 1, Org: "acme", OrgUID: "o", Space: "acme-3f9c21ab", Issuer: "https://login.example.net", User: "claims.sub",
		Models: &Models{Gateway: to("models"), Models: map[string]Model{"fast": {Call: "chat/completions", URL: "https://gw.example.net/models/acme/fast/v1/chat/completions"}}},
		Tools:  &Tools{Gateway: to("tools"), URL: "http://gw.agents.svc.cluster.local/tools/acme"},
		Agents: map[string]Agent{"helper": {UID: "a", Audience: "agent-acme--helper"}, "other": {UID: "b", Audience: "agent-acme--other"}}}
}

// A record for the identity broker is taken only if all in it is right: the Org, the addresses, the audiences and each agent. Two agents
// with one uid are refused.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestGood(t *testing.T) {
	b, err := json.Marshal(good())
	r := &Routes{}
	if err != nil || json.Unmarshal(b, r) != nil || r.Good() != nil {
		t.Fatal(err, r.Good())
	}
	if (&Routes{Format: 1, Org: "acme", OrgUID: "o", Space: "s", Issuer: "i", User: "u"}).Good() != nil {
		t.Error("an Org without a gateway or an agent has no good routes")
	}
	for what, change := range map[string]func(*Routes){
		"another format":           func(r *Routes) { r.Format = 2 },
		"no uid":                   func(r *Routes) { r.OrgUID = "" },
		"a space with a slash":     func(r *Routes) { r.Space = "a/b" },
		"no issuer":                func(r *Routes) { r.Issuer = "" },
		"no user":                  func(r *Routes) { r.User = "" },
		"no audience":              func(r *Routes) { r.Models.Audience = "" },
		"no place for the token":   func(r *Routes) { r.Tools.Requests.User.TokenIn = "" },
		"the provider over http":   func(r *Routes) { r.Tools.Requests.Address = "http://login.example.net/token" },
		"a Model's address":        func(r *Routes) { r.Models.Models["fast"] = Model{"chat", "http://gw.example.net/"} },
		"a Model's call with dots": func(r *Routes) { r.Models.Models["fast"] = Model{"../x", "https://gw.example.net/"} },
		"a Model's name":           func(r *Routes) { r.Models.Models["a/b"] = r.Models.Models["fast"] },
		"the tools' address":       func(r *Routes) { r.Tools.URL = "gw" },
		"two agents with one uid":  func(r *Routes) { r.Agents["other"] = r.Agents["helper"] },
		"an agent with two dashes": func(r *Routes) { r.Agents["a--b"] = Agent{"c", "d"} },
		"an agent, no audience":    func(r *Routes) { r.Agents["other"] = Agent{UID: "b"} },
	} {
		r := good()
		if change(r); r.Good() == nil {
			t.Errorf("%s: it's good", what)
		}
	}
}

// The broker may call a gateway with https, or with http inside the cluster only. An address with a user name, a query or a path that
// isn't plain is refused.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestAddress(t *testing.T) {
	for a, ok := range map[string]bool{
		"https://gw.example.net/a/b": true, "https://gw.example.net:8443": true, "http://gw.agents.svc/a": true, "http://gw.agents.svc.cluster.local:80/a": true,
		"http://gw.example.net": false, "http://svc": false, "http://a.b.svc.example.net": false, "http://.b.svc": false, "ftp://gw.agents.svc": false, "https://": false, "": false,
		"https://u:p@gw.example.net": false, "https://gw.example.net/?a": false, "https://gw.example.net/#a": false, "https://gw.example.net/a%2Fb": false,
		"https://gw.example.net/a/../b": false, "https://gw.example.net/a/..": false, "https://gw.example.net/a//b": false, "https://gw.example.net/./a": false,
	} {
		if _, err := Address(a); (err == nil) != ok {
			t.Errorf("%q: %v", a, err)
		}
	}
}
