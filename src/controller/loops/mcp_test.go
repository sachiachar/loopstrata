package loops_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/testcluster"
)

// at gives a Tool an MCP server at this address.
func at(address string) func(*v1alpha1.Tool) {
	return func(tl *v1alpha1.Tool) {
		tl.Spec.Backend = v1alpha1.ToolBackend{MCP: &v1alpha1.ToolBackendMCP{URL: address}}
	}
}

// An MCP Tool has the operations that its server offers, and its status names one that's missing. If the list can't be read, what was
// found stays. After a refusal or a new address, nothing stays. No message shows a secret in the address. The reader isn't asked for
// another Org's server.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestAnMCPToolFindsItsOperations(t *testing.T) {
	acme(t, hosted)
	toolOrg(t, "mcp-found")
	r := startReader(t)
	all := readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}}
	r.says(all)
	cluster.Start(t, nil, loops.Tool)
	tool := newTool("mcp-found", "orders", "")
	at("http://orders.mcp-found.svc:8080/mcp?key=secret")(tool)
	put(t, cluster.Git, tool)
	becomes(t, tool, "OperationsFound", "True", "OperationsFound")
	foundIs(t, tool, "get_order", "issue_refund")
	becomes(t, tool, "Published", "False", "NotApproved")
	noCopy(t, tool.UID)

	r.mu.Lock()
	q, path := r.asked[0], r.paths[0]
	r.mu.Unlock()
	if path != readerpkg.ToolsPath || q["address"] != "http://orders.mcp-found.svc:8080/mcp?key=secret" || q["org"] != "mcp-found" || len(q) != 3 || fmt.Sprint(q["operations"]) != "[get_order refunds.issue]" {
		t.Errorf("it asked %v at %s", q, path)
	}

	for _, c := range []struct {
		name         string
		answer       readerpkg.Answer
		reason, says string
		found        []string
	}{
		{"one is missing", readerpkg.Answer{Found: []string{"get_order"}}, "NotFound", "the MCP server offers no tool for issue_refund", []string{"get_order"}},
		{"its list can't be read", readerpkg.Answer{Unread: true}, "NoAnswer", "mcp http://orders.mcp-found.svc:8080: the server's list of tools could not be read", []string{"get_order", "issue_refund"}},
		{"its address is refused", readerpkg.Answer{Refused: "address", Why: "private"}, "HostNotAllowed", "leads to an address inside the cluster", nil},
		{"two tools have one name", readerpkg.Answer{Refused: "tools", Why: "duplicate", Operation: "refunds.issue"}, "UnsafeDocument", "two tools with the name refunds.issue", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r.says(all)
			wakeThroughOrg(t, "mcp-found")
			becomes(t, tool, "OperationsFound", "True", "OperationsFound")
			r.says(c.answer)
			wakeThroughOrg(t, "mcp-found")
			if m := becomes(t, tool, "OperationsFound", "False", c.reason); !strings.Contains(m, c.says) || strings.Contains(m, "secret") {
				t.Errorf("it says %q", m)
			}
			foundIs(t, tool, c.found...)
		})
	}
	t.Run("another address that can't be read: nothing stays", func(t *testing.T) {
		r.says(all)
		lookAgainAt(t, tool)
		foundIs(t, tool, "get_order", "issue_refund")
		r.says(readerpkg.Answer{Unread: true})
		edit(t, tool, at("http://orders.mcp-found.svc:8080/other"))
		becomes(t, tool, "OperationsFound", "False", "NoAnswer")
		foundIs(t, tool)
	})
	t.Run("another Org's server: the reader isn't asked", func(t *testing.T) {
		edit(t, tool, at("http://orders.mcp-other.svc:8080/mcp"))
		becomes(t, tool, "OperationsFound", "False", "HostNotAllowed")
		for _, q := range r.questions() {
			if strings.Contains(fmt.Sprint(q["address"]), "mcp-other") {
				t.Errorf("it asked %v", q)
			}
		}
	})
}

// The security owner approves an MCP server's whole address, and the names of its tools. All else gives nobody anything, until the policy changes.
//
// Rule: docs/CONTROLLER.md#accesspolicy
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestAnMCPToolIsAsThePolicyAcceptedIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	all := readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}}
	r.says(all)
	g := newGate()
	w := policyWorld(t, "ap-mcp", nil)
	const address = "https://orders.example.net/mcp"
	edit(t, w.tool, at(address))
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(both))
	isPublished(t, p)
	becomes(t, w.tool, "Published", "True", "Published")
	before := policyMap(t, "ap-mcp")
	record, _ := recordOf(t, "policy-ap-mcp")
	if field(record, "tools", "orders", "backend") != "mcp" || field(record, "tools", "orders", "server") != address || field(record, "tools", "orders", "host") != "orders.example.net" ||
		fmt.Sprint(field(record, "tools", "orders", "operations", "issue_refund")) != "map[backendName:refunds.issue effect:irreversible]" {
		t.Fatalf("the record: %v", record["tools"])
	}

	// is waits until the gateway and the policy's status say the same, and still do after the loops looked again.
	is := func(t *testing.T, says string, helper ...string) {
		t.Helper()
		agrees := func() {
			t.Helper()
			liveIs(t, g, map[string][]string{"ap-mcp": {"helper:" + strings.Join(helper, ",")}})
			testcluster.Eventually(t, func() error {
				if rules, _ := g.rulesOf("tools", "ap-mcp"); (len(rules.Tools) > 0) != (len(helper) > 0) {
					return fmt.Errorf("the gateway has the Tools %+v", rules.Tools)
				}
				if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
					return err
				}
				m, tools := conditionOf(p, "Enforceable").Message, slices.Sorted(slices.Values(p.Status.Agents["helper"].Tools))
				if !strings.HasSuffix(m, says) || says == "" && m != "" || !slices.Equal(tools, helper) {
					return fmt.Errorf("the status has %v, and says %q", tools, m)
				}
				return nil
			})
		}
		agrees()
		looksAgain(t, g, 3)
		agrees()
	}
	ops := []string{"orders.get_order", "orders.issue_refund"}
	is(t, "", ops...)
	if rules, _ := g.rulesOf("tools", "ap-mcp"); len(rules.Tools) != 1 || rules.Tools[0].Backend != "mcp" || rules.Tools[0].URL != address || rules.Tools[0].API != nil ||
		rules.Tools[0].ActsAs != "user" || rules.Tools[0].Operations["issue_refund"] != "refunds.issue" {
		t.Errorf("the gateway has the Tools %+v", rules.Tools)
	}
	// The Tool's own words go to the gateway. They give nobody anything, so nobody approves them again.
	said := "Pays an order back."
	edit(t, w.tool, func(tl *v1alpha1.Tool) {
		tl.Spec.Description = "Orders and refunds."
		op := tl.Spec.Operations["issue_refund"]
		op.Description = &said
		tl.Spec.Operations["issue_refund"] = op
	})
	becomes(t, w.tool, "Published", "True", "Published")
	is(t, "", ops...)
	if rules, _ := g.rulesOf("tools", "ap-mcp"); len(rules.Tools) != 1 || rules.Tools[0].Description != "Orders and refunds." || fmt.Sprint(rules.Tools[0].Descriptions) != "map[issue_refund:"+said+"]" {
		t.Errorf("the gateway has the Tools %+v", rules.Tools)
	}

	const until = ", and nobody gets them until it changes: orders"
	const addresses = "the MCP servers of these Tools have another address than the policy was accepted with" + until
	const hosts = "these Tools have another host than the policy was accepted with" + until
	const kinds = "these Tools have another kind of backend than the policy was accepted with" + until
	for _, c := range []struct {
		name         string
		change       func(*v1alpha1.Tool)
		policy, tool string // what each status says
	}{
		{"another path", at("https://orders.example.net/admin?key=secret"), addresses + " (was https://orders.example.net, and has another path there)",
			"the address of the Tool's MCP server was https://orders.example.net, and has another path there"},
		{"another port", at("https://orders.example.net:8443/mcp"), addresses + " (was https://orders.example.net, and is https://orders.example.net:8443)", "and is https://orders.example.net:8443"},
		{"another host", at("https://new.example.net/mcp"), hosts, `approved the host "orders.example.net"`},
		{"an OpenAPI document on the same host", func(tl *v1alpha1.Tool) {
			tl.Spec.Backend = v1alpha1.ToolBackend{OpenAPI: &v1alpha1.ToolBackendOpenAPI{URL: address}}
		}, kinds + " (was mcp, and is openapi)", "the kind of the Tool's backend was mcp, and is openapi"},
	} {
		t.Run(c.name, func(t *testing.T) {
			edit(t, w.tool, c.change)
			if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, c.tool) || strings.Contains(m, "secret") {
				t.Errorf("the Tool says %q", m)
			}
			is(t, c.policy)
			unchanged(t, before)
			edit(t, w.tool, at(address))
			becomes(t, w.tool, "Published", "True", "Published")
			is(t, "", ops...)
		})
	}

	t.Run("its list can't be read: it stays live", func(t *testing.T) {
		n := g.deployed("tools")
		for _, fault := range []func(){func() { r.says(readerpkg.Answer{Unread: true}) }, r.goesDown} {
			fault()
			wakeThroughOrg(t, "ap-mcp")
			becomes(t, w.tool, "OperationsFound", "False", "NoAnswer")
			is(t, "", ops...)
		}
		r.says(all)
		wakeThroughOrg(t, "ap-mcp")
		becomes(t, w.tool, "Published", "True", "Published")
		if got := g.deployed("tools"); got != n {
			t.Errorf("the gateway got %d deploys, and nothing changed", got-n)
		}
	})
	t.Run("a tool is gone: the Tool goes, and a fault brings nothing back", func(t *testing.T) {
		r.says(readerpkg.Answer{Found: []string{"get_order"}})
		wakeThroughOrg(t, "ap-mcp")
		becomes(t, w.tool, "OperationsFound", "False", "NotFound")
		liveIs(t, g, map[string][]string{"ap-mcp": {"helper:"}})
		r.says(readerpkg.Answer{Unread: true})
		wakeThroughOrg(t, "ap-mcp")
		becomes(t, w.tool, "OperationsFound", "False", "NoAnswer")
		looksAgain(t, g, 3)
		liveIs(t, g, map[string][]string{"ap-mcp": {"helper:"}})
		r.says(all)
		wakeThroughOrg(t, "ap-mcp")
		is(t, "", ops...)
	})
	t.Run("the server offers a new tool, and the Tool then names it", func(t *testing.T) {
		n := g.deployed("tools")
		more := readerpkg.Answer{Found: append(slices.Clone(all.Found), "delete_order")}
		r.says(more)
		wakeThroughOrg(t, "ap-mcp")
		is(t, "", ops...)
		if got := g.deployed("tools"); got != n {
			t.Errorf("the gateway got %d deploys, and the Tool doesn't name the new tool", got-n)
		}
		edit(t, w.tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Operations["delete_order"] = v1alpha1.ToolOperation{Effect: "irreversible"}
		})
		if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "delete_order (it wasn't there)") {
			t.Errorf("the Tool says %q", m)
		}
		is(t, "", ops...)
		if rules, _ := g.rulesOf("tools", "ap-mcp"); len(rules.Tools) != 1 || len(rules.Tools[0].Operations) != 2 {
			t.Errorf("the gateway has the Tools %+v", rules.Tools)
		}
		unchanged(t, before)
		edit(t, w.tool, func(tl *v1alpha1.Tool) { delete(tl.Spec.Operations, "delete_order") })
		becomes(t, w.tool, "Published", "True", "Published")
	})
	t.Run("the security owner approves another address", func(t *testing.T) {
		edit(t, w.tool, at("https://orders.example.net/v2"))
		is(t, addresses+" (was https://orders.example.net, and has another path there)")
		spec := granting(both)
		spec.Roles["orders.get_order"] = []string{"customer", "clerk"}
		changePolicy(t, p, spec)
		is(t, "", ops...)
		becomes(t, w.tool, "Published", "True", "Published")
		if record, _ := recordOf(t, "policy-ap-mcp"); field(record, "tools", "orders", "server") != "https://orders.example.net/v2" {
			t.Errorf("the record: %v", record["tools"])
		}
	})
	// The controller before this one recorded only the host of an MCP Tool.
	for name, lacks := range map[string]struct {
		fields []string
		says   string
	}{
		"a record without the kind and the address": {[]string{"backend", "server"}, " (was not recorded, and is mcp)"},
		"a record without the address":              {[]string{"server"}, " (was mcp, without its address)"},
	} {
		t.Run(name, func(t *testing.T) {
			cm := policyMap(t, "ap-mcp")
			good := cm.Data["record"]
			record, _ := recordOf(t, cm.Name)
			for _, f := range lacks.fields {
				delete(field(record, "tools", "orders").(map[string]any), f)
			}
			b, _ := json.Marshal(record)
			cm.Data["record"] = string(b)
			if err := cluster.Admin.Update(t.Context(), cm); err != nil {
				t.Fatal(err)
			}
			wakeThroughOrg(t, "ap-mcp")
			is(t, kinds+lacks.says)
			becomes(t, w.tool, "Published", "False", "NotApproved")
			cm.Data["record"] = good
			if err := cluster.Admin.Update(t.Context(), cm); err != nil {
				t.Fatal(err)
			}
			wakeThroughOrg(t, "ap-mcp")
			is(t, "", ops...)
		})
	}
}

// An openapi record of the controller before this one has no kind. It still counts for its document, and never for an MCP server on that host.
func TestARecordWithoutAKindOfBackend(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	g := newGate()
	w := policyWorld(t, "ap-no-kind", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(both))
	isPublished(t, p)
	cm := policyMap(t, "ap-no-kind")
	record, _ := recordOf(t, cm.Name)
	if field(record, "tools", "orders", "backend") != "openapi" {
		t.Errorf("the record: %v", record["tools"])
	}
	delete(field(record, "tools", "orders").(map[string]any), "backend")
	b, _ := json.Marshal(record)
	cm.Data["record"] = string(b)
	if err := cluster.Admin.Update(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
	const everything = "helper:orders.get_order,orders.issue_refund"
	wakeThroughOrg(t, "ap-no-kind")
	looksAgain(t, g, 3)
	liveIs(t, g, map[string][]string{"ap-no-kind": {everything}})
	becomes(t, w.tool, "Published", "True", "Published")
	edit(t, w.tool, at("https://orders.example.net/openapi.json"))
	becomes(t, w.tool, "Published", "False", "NotApproved")
	liveIs(t, g, map[string][]string{"ap-no-kind": {"helper:"}})
	unchanged(t, cm)
}
