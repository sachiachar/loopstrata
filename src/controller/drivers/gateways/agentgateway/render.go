package agentgateway

// This file makes the gateway's configuration: Render, and what it needs. It calls nobody, so the same input always gives the same bytes.
//
//	Render                     the whole configuration, and its hash
//	  run                      each Org in turn, and then the Models that they use
//	    org                    how to know the Org's tokens
//	    probe                  the route that answers with the hash, for Live
//	    modelRoutes            one route for each Model that the Org may use
//	    tools                  one address for all of the Org's Tools
//	      toolTarget           where a Tool's calls go
//	      toolRules            who may call each operation
//	      guardrails           what agents read about the Tools
//	    modelBackend           the service of each Model
//
// What can't be enforced is left out, with leave. To leave something out takes a right away, and never gives one.
//
// The rules are written in CEL, a small language for conditions. What goes into an expression is checked first (quoted, plain, claim): a name must
// never end a string and add a condition of its own.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
)

var (
	// plain is a DNS label: the names of Orgs, Agents, Tools, Models, providers and namespaces.
	plain = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`).MatchString
	// claim is a claim of a token, with dots between its parts, as CEL reads it after `jwt.`.
	claim = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`).MatchString
	// operation is an operation's name here.
	operation = regexp.MustCompile(`^[A-Za-z0-9_-]{1,63}$`).MatchString
	// toolName is a tool's name as every model API takes it.
	toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`).MatchString
	// path is a path that the gateway may send to: no query, no escapes.
	path = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*/?$`).MatchString
	// hashForm is the form of a configuration's hash.
	hashForm = regexp.MustCompile(`^1-[0-9a-f]{16}$`).MatchString
	// uidForm is a uid that can be part of a path, as Kubernetes' are.
	uidForm = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,62})$`).MatchString
)

const (
	// mostExpressions is the most expressions in one rule of agentgateway 1.8.1, and mostExpression the longest.
	mostExpressions = 256
	mostExpression  = 16384
	// mostTargets is the most servers in one MCP backend of agentgateway 1.8.1, so the most Tools of an Org.
	mostTargets = 128
	// mostGuardrails is the most guardrails of one MCP backend of agentgateway 1.8.1.
	mostGuardrails = 16
	// allTools is the last part of the names of the objects for an Org's Tools.
	allTools = "all"
	// hashHeader is in each answer of an Org's routes to Models and Tools, with the hash of the Org's own part of the configuration.
	hashHeader = "x-loopstrata-config"
	// longestTool is how long a Tool's call may take until its answer begins: the longest request that agent-proxy allows. Without a limit of ours,
	// agentgateway 1.8.1 ends a Tool's call after 10 seconds. It has no such limit for a Model's call.
	longestTool = "5m"
	// longestStep and longestList are for the other requests to an Org's Tools, such as a list. A list waits for each server that the agent may
	// use, and a server can take three steps. So one that hangs delays a list by three of these, and is then left out.
	longestStep = "3s"
	longestList = "15s"
)

// Render makes the configuration of one part. It's a JSON list of Kubernetes objects, in the order that Deploy writes them: backends, then
// policies, then routes. So a route never reaches a copy before what checks its calls, if the copy takes them in that order. If it doesn't,
// the policy DenyPolicy refuses the calls.
//
// Each Org gets a route that answers with the configuration's hash, at /.loopstrata/<part>/<the Org's uid>: Live asks each copy there. The
// path has the uid and not the name, so that nobody who reaches the gateway can find which Orgs it serves. A configuration without any Org has one
// such route, at /.loopstrata/<part>. Deploy writes these routes last.
//
// That hash is the whole configuration's, for every Org. With a hash of the Org's own there, nothing would change for the others when an Org leaves,
// or when a Model that Orgs share changes. A copy that's cut off would then pass for one that has the new configuration. The Org's other routes have
// a hash of its own part, so a change of one Org changes no rule of another's.
func (d *Driver) Render(p drivers.Provider, in drivers.Accepted) (drivers.Rendered, error) {
	s, err := settingsOf(p)
	if err != nil {
		return drivers.Rendered{}, err
	}
	if in.Part != "models" && in.Part != "tools" {
		return drivers.Rendered{}, &drivers.Error{Reason: "WrongPart", Message: "agentgateway's driver serves the parts models and tools only"}
	}
	gw, err := url.Parse(p.URL)
	if err != nil || gw.Hostname() == "" || !plain(p.Name) {
		return drivers.Rendered{}, &drivers.Error{Reason: "UrlMissing", Message: "provider " + p.Name + " needs a url with a host: agents reach the gateway there"}
	}
	r := &renderer{s: s, provider: p.Name, part: in.Part, gateway: strings.ToLower(gw.Hostname())}
	// The hash covers the configuration without it, and the version of each Secret it uses. Then it goes into the routes that answer with it.
	if err := r.run(in); err != nil {
		return drivers.Rendered{}, err
	}
	before, err := r.encode()
	if err != nil {
		return drivers.Rendered{}, err
	}
	hash := hashOf(before, r.versions)
	for _, a := range r.answers {
		a["body"] = hash
	}
	config, err := r.encode()
	if err != nil {
		return drivers.Rendered{}, err
	}
	return drivers.Rendered{Part: in.Part, Config: config, Hash: hash, Left: r.left, Keys: r.keys}, nil
}

// hashOf is the hash of objects and of the versions of the Secrets that they use.
func hashOf(objects []byte, versions []string) string {
	sum := sha256.New()
	sum.Write(objects)
	for _, v := range versions {
		sum.Write([]byte("\n" + v))
	}
	return "1-" + hex.EncodeToString(sum.Sum(nil))[:16]
}

// renderer is one call of Render: what it has made so far.
type renderer struct {
	s                       settings
	provider, part, gateway string

	objects  []map[string]any
	answers  []map[string]any // the answer of each route that has the configuration's hash. Render puts it in
	headers  []map[string]any // the header of each route of the Org that's being rendered. run puts the Org's hash in
	left     []drivers.Left
	keys     []drivers.Key
	versions []string // `<secret>=<version>`, for the configuration's hash
}

// leave notes what's left out, and why.
func (r *renderer) leave(what, reason, format string, args ...any) {
	r.left = append(r.left, drivers.Left{What: what, Reason: reason, Message: fmt.Sprintf(format, args...)})
}

// run makes all objects, and puts them in order.
func (r *renderer) run(in drivers.Accepted) error {
	models := map[string]drivers.Model{}
	if r.part == "models" {
		models = r.models(in.Models)
	}
	used := map[string]bool{} // the Models that an Org has a route to
	orgs := slices.Clone(in.Orgs)
	slices.SortFunc(orgs, func(a, b drivers.Rules) int { return strings.Compare(a.Org.Name, b.Org.Name) })
	for i, o := range orgs {
		if i > 0 && o.Org.Name == orgs[i-1].Org.Name {
			r.leave("Org "+o.Org.Name, "NotSupported", "the Org is given twice, so neither is rendered")
			continue
		}
		if i+1 < len(orgs) && o.Org.Name == orgs[i+1].Org.Name {
			continue
		}
		who, ok := r.org(o)
		if !ok {
			continue
		}
		r.probe(o.Org)
		// The Org's routes show a hash of its own part, so that a change of one Org changes no rule of another's.
		from, versions := len(r.objects), []string(nil)
		if r.headers = nil; r.part == "models" {
			versions = r.modelRoutes(o, who, models, used)
		} else {
			r.tools(o, who, in)
		}
		own, err := encode(r.objects[from:])
		if err != nil {
			return err
		}
		for _, h := range r.headers {
			h["value"] = "'" + hashOf(own, versions) + "'"
		}
	}
	if len(r.answers) == 0 {
		r.emptyProbe()
	}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		r.modelBackend(models[name])
	}
	slices.SortStableFunc(r.objects, func(a, b map[string]any) int {
		if c := rank[a["kind"].(string)] - rank[b["kind"].(string)]; c != 0 {
			return c
		}
		return strings.Compare(name(a), name(b))
	})
	slices.SortFunc(r.left, func(a, b drivers.Left) int { return strings.Compare(a.What+a.Message, b.What+b.Message) })
	slices.SortFunc(r.keys, func(a, b drivers.Key) int { return strings.Compare(a.Secret, b.Secret) })
	slices.Sort(r.versions)
	return nil
}

// rank is the order in which Deploy writes the kinds. It removes in the other order.
var rank = map[string]int{"NetworkPolicy": -4, "ConfigMap": -3, "Service": -2, "Deployment": -1, "AgentgatewayBackend": 0, "AgentgatewayPolicy": 1, "HTTPRoute": 2}

// name is an object's name.
func name(o map[string]any) string { return o["metadata"].(map[string]any)["name"].(string) }

// encode is all objects as JSON.
func (r *renderer) encode() ([]byte, error) { return encode(r.objects) }

// encode writes objects as JSON, without escapes for HTML.
func encode(objects []map[string]any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(objects); err != nil {
		return nil, &drivers.Error{Reason: "NotSupported", Message: "the configuration can't be written as JSON"}
	}
	return b.Bytes(), nil
}

// The names of objects have the provider, the part and the Org, with dots between them. None of those can have a dot, so two never share a
// name. The route that answers with the hash has three parts for an Org, and two in a configuration without any. A Model's has four. So has the one of all its Tools, which ends in `all`. The
// one to a Tool's small gateway has five.
func (r *renderer) named(parts ...string) string {
	return strings.Join(append([]string{r.provider, r.part}, parts...), ".")
}

// add makes one object, with the driver's labels: whose it is, and for which provider and part.
func (r *renderer) add(apiVersion, kind, name string, owner types.UID, labels map[string]string, spec map[string]any) {
	l := map[string]any{ownerLabel: string(owner), gatewayLabel: r.provider, partLabel: r.part, managedBy: "loopstrata"}
	for k, v := range labels {
		l[k] = v
	}
	r.objects = append(r.objects, map[string]any{
		"apiVersion": apiVersion, "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": r.s.namespace, "labels": l},
		"spec":     spec,
	})
}

// quoted is a string for CEL, or false if it has a character that the driver doesn't put in an expression.
func quoted(s string) (string, bool) {
	if s == "" || len(s) > 1024 {
		return "", false
	}
	for _, c := range s {
		if c < 0x20 || c > 0x7e || c == '"' || c == '\\' {
			return "", false
		}
	}
	return `"` + s + `"`, true
}

// list is a list in CEL.
func list(quoted []string) string { return "[" + strings.Join(quoted, ", ") + "]" }

// org checks an Org's Token, and gives the part of each expression that says whose token it is: its issuer.
func (r *renderer) org(o drivers.Rules) (string, bool) {
	what := "Org " + o.Org.Name
	if !plain(o.Org.Name) || !uidForm(string(o.Org.UID)) {
		r.leave(what, "NotSupported", "the Org has no name or uid that the driver can use")
		return "", false
	}
	for _, f := range slices.Sorted(slices.Values(o.Needs)) {
		if !slices.Contains(features, f) {
			r.leave(what, "NotSupported", "its AccessPolicy needs %s, which agentgateway's driver can't enforce. Nothing of the Org is in the configuration", f)
			return "", false
		}
	}
	if i := slices.IndexFunc(needCounter, func(f string) bool { return slices.Contains(o.Needs, f) }); i >= 0 && r.s.counter.namespace == "" {
		r.leave(what, "NotSupported", "its AccessPolicy needs %s, and the provider has no counter: each copy of the gateway would count for itself. Nothing of the Org is in the configuration", needCounter[i])
		return "", false
	}
	if o.TokensPerDay > mostCounted {
		r.leave(what, "NotSupported", "its modelTokensPerDay is more than the %d that the counter takes", mostCounted)
		return "", false
	}
	t := o.Token
	issuer, ok := quoted(t.Issuer)
	if u, err := url.Parse(t.Issuer); !ok || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		r.leave(what, "NotSupported", "the issuer of its tokens isn't an address that the driver can use")
		return "", false
	}
	if !keysAddress(t.Keys) {
		r.leave(what, "NotSupported", "the address of its issuer's keys must be https, or http to a Service in the cluster, with no user, query or fragment")
		return "", false
	}
	if _, ok := quoted(t.Audience); !ok {
		r.leave(what, "NotSupported", "the gateway's audience has a character that the driver doesn't put in a rule")
		return "", false
	}
	if !claim(t.Agent) || (r.part == "tools" && !claim(t.Roles)) {
		r.leave(what, "NotSupported", "the claims that name the agent and the user's roles must be names, with dots between them")
		return "", false
	}
	return "jwt.iss == " + issuer, true
}

// keysAddress is an address that agentgateway 1.8.1 takes for the keys: `^https?://[^/?#@]+(/[^?#]*)?$`. Over a network that the platform
// doesn't own, http would let anyone on the path give the gateway keys of their own, and sign tokens with any Org's issuer. So http is only
// for a Service in the cluster.
func keysAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || (u.Scheme == "http" && inCluster(u.Hostname()))) && u.Host != "" && u.User == nil &&
		u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && !strings.ContainsAny(s, " #?@\\\"") && len(s) <= 1024
}

// inCluster is a host that's a Service in the cluster: `<service>.<namespace>.svc`, with `.cluster.local` or without.
func inCluster(host string) bool {
	labels := strings.Split(strings.TrimSuffix(strings.ToLower(host), ".cluster.local"), ".")
	return len(labels) >= 3 && labels[len(labels)-1] == "svc" && !slices.Contains(labels, "")
}

// agents is the Org's agents that can be in a rule, with their client quoted.
func (r *renderer) agents(o drivers.Rules) []agent {
	var out []agent
	for _, a := range o.Agents {
		what := "Agent " + o.Org.Name + "/" + a.Name
		c, ok := quoted(a.Client)
		if !plain(a.Name) || !ok {
			r.leave(what, "NotSupported", "the agent has no identity client, or its id has a character that the driver doesn't put in a rule. It gets nothing at this gateway")
			continue
		}
		out = append(out, agent{Rights: a, client: c})
	}
	slices.SortFunc(out, func(a, b agent) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// agent is an agent's rights, and its client as a string for CEL.
type agent struct {
	drivers.Rights
	client string
}

// who is the rule for a call by one of these clients, with a token of the Org's issuer. Both are checked together: a rule on the name alone
// let another Org's client of that name in.
func who(issuer string, t drivers.Token, clients []string) string {
	clients = slices.Compact(slices.Sorted(slices.Values(clients)))
	return issuer + " && jwt." + t.Agent + " in " + list(clients)
}

// whoAll is the same in as many rules as it takes, since the agents of all of an Org's Tools can be too many for one.
func whoAll(issuer string, t drivers.Token, clients []string) []string {
	clients = slices.Compact(slices.Sorted(slices.Values(clients)))
	var out, some []string
	empty := len(who(issuer, t, nil)) - 2 // the first client has no comma before it
	length := empty
	for _, c := range clients {
		if len(some) > 0 && length+len(c)+2 > mostExpression {
			out, some, length = append(out, who(issuer, t, some)), nil, empty
		}
		some, length = append(some, c), length+len(c)+2
	}
	return append(out, who(issuer, t, some))
}

// check is the policy of one of the Org's routes: only a token of its issuer, for this gateway, and only these agents.
func (r *renderer) check(o drivers.Rules, rules ...string) map[string]any {
	header := map[string]any{"name": hashHeader, "value": ""}
	r.headers = append(r.headers, header)
	return map[string]any{
		"jwtAuthentication": map[string]any{
			"mode": "Strict", // the other modes let a call without a token through
			"providers": []any{map[string]any{
				"issuer": o.Token.Issuer, "audiences": []any{o.Token.Audience},
				"jwks": map[string]any{"remote": map[string]any{"url": o.Token.Keys}},
			}},
		},
		"authorization":  allow(rules...),
		"transformation": map[string]any{"response": map[string]any{"set": []any{header}}},
	}
}

// allow is a rule of agentgateway that allows a call if one of the expressions is true. Never Deny: a Deny whose expression fails allows.
func allow(expressions ...string) map[string]any {
	e := make([]any, len(expressions))
	for i, x := range expressions {
		e[i] = x
	}
	return map[string]any{"action": "Allow", "policy": map[string]any{"matchExpressions": e}}
}

// route is an HTTPRoute that sends one path to a backend, or nowhere if there's none. It has each field that the API server would fill in: group and
// kind of the parent, and the weight. Without them, put would see a difference each time, and write a route that hasn't changed.
func route(gateway, path, pathType string, backend string) map[string]any {
	rule := map[string]any{"matches": []any{map[string]any{"path": map[string]any{"type": pathType, "value": path}}}}
	if backend != "" {
		rule["backendRefs"] = []any{map[string]any{"group": "agentgateway.dev", "kind": "AgentgatewayBackend", "name": backend, "weight": int64(1)}}
	}
	return map[string]any{"parentRefs": []any{map[string]any{"group": gwGroup, "kind": "Gateway", "name": gateway}}, "rules": []any{rule}}
}

// targets is what a policy is for.
func targets(kind, group, name string) []any {
	return []any{map[string]any{"group": group, "kind": kind, "name": name}}
}

// probe is the Org's route that answers with the configuration's hash, without a token. The hash is public. The path has the Org's uid, not
// its name: a name that anyone could try would show which Orgs the gateway serves.
func (r *renderer) probe(o drivers.Org) {
	r.hashAt(r.named(o.Name), o.UID, "/.loopstrata/"+r.part+"/"+string(o.UID))
}

// emptyProbe is the same for a configuration without any Org. Without it, no copy could say that it has that configuration, and so that the
// last Org's rights are gone. It's no Org's, so its owner mark is noOrg.
func (r *renderer) emptyProbe() { r.hashAt(r.named(), noOrg, "/.loopstrata/"+r.part) }

// hashAt makes a route that answers with the hash by itself, to anyone. Render puts the hash in once it's known.
func (r *renderer) hashAt(n string, owner types.UID, path string) {
	answer := map[string]any{"status": int64(200), "body": ""}
	r.answers = append(r.answers, answer)
	r.add(gwAPI, "HTTPRoute", n, owner, map[string]string{probeLabel: "true"}, route(r.s.gateway, path, "Exact", ""))
	r.add(agw, "AgentgatewayPolicy", n, owner, map[string]string{probeLabel: "true"}, map[string]any{
		"targetRefs": targets("HTTPRoute", gwGroup, n),
		"traffic":    map[string]any{"authorization": allow("true"), "directResponse": answer},
	})
}

// smallProbe is a route that leads to a small gateway's port hashPort, without a token. The small gateway answers with its name. So Live sees what a
// call from this copy of the first gateway meets on its way: the name in DNS, the Service, the node's rules and the NetworkPolicy. The answer is the
// name in the path, so it tells nothing new.
func (r *renderer) smallProbe(o drivers.Org, n string, g small) {
	labels := map[string]string{probeLabel: "true", smallLabel: g.name}
	r.add(agw, "AgentgatewayBackend", n, o.UID, labels, map[string]any{"static": map[string]any{"host": g.host, "port": int64(hashPort)}})
	r.add(agw, "AgentgatewayPolicy", n, o.UID, labels, map[string]any{"targetRefs": targets("HTTPRoute", gwGroup, n), "traffic": map[string]any{"authorization": allow("true")}})
	r.add(gwAPI, "HTTPRoute", n, o.UID, labels, route(r.s.gateway, smallPath(g.name), "Exact", n))
}

// models checks each Model, and gives those that the gateway can serve.
func (r *renderer) models(given []drivers.Model) map[string]drivers.Model {
	out := map[string]drivers.Model{}
	for _, m := range given {
		what := "Model " + m.Name
		svc := m.Service
		u, err := url.Parse(svc.URL)
		switch {
		case !plain(m.Name) || m.UID == "":
			r.leave(what, "NotSupported", "the Model has no name or uid that the driver can use")
		case endpoints[m.API] == "":
			r.leave(what, "NotSupported", "agentgateway's driver serves the formats openai-chat and anthropic-messages only, and not %s", m.API)
		case m.Upstream == "" || len(m.Upstream) > 253 || strings.ContainsFunc(m.Upstream, func(c rune) bool { return c < 0x20 || c == 0x7f }):
			r.leave(what, "NotSupported", "its name at the service can't be used")
		case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
			r.leave(what, "NotSupported", "the address of %s must be http or https, with no user, query or fragment", svc.Name)
		case u.Path != "" && u.Path != "/" && u.Path != "/v1" && u.Path != "/v1/":
			r.leave(what, "NotSupported", "the address of %s has a path, and the driver doesn't send one yet", svc.Name)
		case svc.Auth == "api-key" && u.Scheme != "https" && !inCluster(u.Hostname()):
			// Over a network that the platform doesn't own, anyone on the path could read the key.
			r.leave(what, "HostNotAllowed", "the gateway sends the key of %s over https only, or over http to a Service in the cluster", svc.Name)
		case svc.Auth == "oauth":
			r.leave(what, "CannotSignIn", "agentgateway's driver can't renew an OAuth token for %s", svc.Name)
		case svc.Auth != "api-key" && svc.Auth != "none":
			r.leave(what, "CannotSignIn", "agentgateway's driver can't sign in to %s", svc.Name)
		case svc.Auth == "api-key" && svc.Credential.Allows(r.gateway) != nil:
			r.leave(what, "HostNotAllowed", "the Secret of %s doesn't name the gateway's host %s, so its key isn't copied there", svc.Name, r.gateway)
		case svc.Auth == "api-key" && svc.Credential.Allows(u.Hostname()) != nil:
			r.leave(what, "HostNotAllowed", "the Secret of %s doesn't name the host of its address, so its key isn't sent there", svc.Name)
		default:
			if _, twice := out[m.Name]; twice {
				r.leave(what, "NotSupported", "the Model is given twice, so neither is rendered")
				out[m.Name] = drivers.Model{}
				continue
			}
			out[m.Name] = m
		}
	}
	maps.DeleteFunc(out, func(_ string, m drivers.Model) bool { return m.Name == "" })
	return out
}

// modelRoutes gives each Model that one of the Org's agents is granted a route, which only those agents pass. It returns the versions of the keys of
// those Models, for the Org's hash.
func (r *renderer) modelRoutes(o drivers.Rules, issuer string, models map[string]drivers.Model, used map[string]bool) (versions []string) {
	granted, by := map[string][]string{}, map[string][]agent{}
	for _, a := range r.agents(o) {
		if why := uncountable(a.Rights); why != "" {
			r.leave("Agent "+o.Org.Name+"/"+a.Name, "NotSupported", "%s. It gets no Models at this gateway", why)
			continue
		}
		for _, m := range a.Models {
			granted[m], by[m] = append(granted[m], a.client), append(by[m], a)
		}
	}
	for _, m := range slices.Sorted(maps.Keys(granted)) {
		if _, ok := models[m]; !ok {
			continue // reported once, as the Model
		}
		rule := who(issuer, o.Token, granted[m])
		if len(rule) > mostExpression {
			// Only this Org's route is left out, so What names the Org. The Model alone would say it of each Org that uses it.
			r.leave("Model "+o.Org.Name+"/"+m, "NotSupported", "too many agents may use it: their rule has more than the %d characters that agentgateway takes", mostExpression)
			continue
		}
		limits, fits := r.limits(o, by[m])
		if !fits {
			r.leave("Model "+o.Org.Name+"/"+m, "NotSupported", "too many agents may use it: their limits have more than the %d characters that agentgateway takes", mostExpression)
			continue
		}
		used[m] = true
		n := r.named(o.Org.Name, m)
		traffic := r.check(o, rule)
		if limits != nil {
			traffic["rateLimit"] = limits
		}
		r.add(agw, "AgentgatewayPolicy", n, o.Org.UID, nil, map[string]any{
			"targetRefs": targets("HTTPRoute", gwGroup, n),
			"traffic":    traffic,
		})
		r.add(gwAPI, "HTTPRoute", n, o.Org.UID, nil, route(r.s.gateway, modelPath(o.Org.Name, m), "PathPrefix", r.named(m)))
		if models[m].Service.Auth == "api-key" {
			versions = append(versions, r.version(models[m]))
		}
	}
	return versions
}

// version names a Model's key and the version of its Secret. Another version gives another hash, or a new key would never be deployed.
func (r *renderer) version(m drivers.Model) string { return r.named(m.Name) + "=" + m.Service.Version }

// modelBackend is a Model's service, with the Model's name there fixed: a call can't choose another model of the same service. The key goes
// in a Secret of the gateway's, which Deploy writes, and which has the name of the backend.
func (r *renderer) modelBackend(m drivers.Model) {
	u, _ := url.Parse(m.Service.URL)
	format := map[string]string{"openai-chat": "openai", "anthropic-messages": "anthropic"}[m.API]
	// The path is fixed too. Without it, agentgateway 1.8.1 sent the path of the call as it came, /models/<org>/<model>/..., to the service.
	// So an agent reaches only the one endpoint of its format.
	endpoint := endpoints[m.API]
	provider := map[string]any{format: map[string]any{"model": m.Upstream}, "host": u.Hostname(), "port": int64(port(u)), "path": endpoint}
	// agentgateway 1.8.1 takes every call to an AI backend as OpenAI's completions unless a route says otherwise: a call in Anthropic's
	// format got an answer in OpenAI's. The keys are path suffixes. So the agent calls the Model in its own format, and gets it back.
	kind := map[string]string{"openai-chat": "Completions", "anthropic-messages": "Messages"}[m.API]
	policies := map[string]any{"ai": map[string]any{"routes": map[string]any{endpoint: kind}}}
	if u.Scheme == "https" {
		policies["tls"] = map[string]any{}
	}
	n := r.named(m.Name)
	if m.Service.Auth == "api-key" {
		policies["auth"] = map[string]any{"secretRef": map[string]any{"name": n}}
		r.keys = append(r.keys, drivers.Key{Secret: n, Owner: m.UID, Credential: m.Service.Credential, Key: "api-key", To: u})
		r.versions = append(r.versions, r.version(m))
	}
	spec := map[string]any{"ai": map[string]any{"provider": provider}, "policies": policies}
	r.add(agw, "AgentgatewayBackend", n, m.UID, nil, spec)
}

// port is an address's port, or the usual one of http or https.
func port(u *url.URL) int {
	if p, err := strconv.Atoi(u.Port()); err == nil {
		return p
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// tools gives the Org one address for all of its Tools, with one backend: each Tool is a target there. A call needs the issuer and an agent of the
// Org's on the route. At the backend it needs the agent's grant of that operation of that Tool, and a role that may use it, all together.
func (r *renderer) tools(o drivers.Rules, issuer string, in drivers.Accepted) {
	given := slices.Clone(o.Tools)
	slices.SortFunc(given, func(a, b drivers.Tool) int { return strings.Compare(a.Name, b.Name) })
	words, _ := guardrails(nil)
	all := &toolSet{o: o, issuer: issuer, agents: r.agents(o), keys: map[string]toolKey{}, words: words}
	for i, t := range given {
		if (i > 0 && t.Name == given[i-1].Name) || (i+1 < len(given) && t.Name == given[i+1].Name) {
			r.leave("Tool "+o.Org.Name+"/"+t.Name, "NotSupported", "the Tool is given twice, so neither is rendered")
			continue
		}
		r.addTool(all, t, in)
	}
	if len(all.servers) == 0 {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(all.keys)) {
		r.toolKey(all.keys[name])
	}
	r.toolObjects(all)
}

// toolSet is an Org's Tools that will be served, as far as they're looked at. They share one backend, and agentgateway limits how much one may
// hold. So each Tool is added to what's there already, and one that doesn't fit any more is left out.
type toolSet struct {
	o      drivers.Rules
	issuer string
	agents []agent

	servers    []any              // where each Tool's calls go
	conditions []string           // who may see each server, in the same order
	rules      []string           // who may call each operation
	clients    []string           // the agents that may use one Tool at least
	said       []spoken           // the Tools' own words
	words      map[string]any     // the same, as agentgateway takes them
	keys       map[string]toolKey // by the Tool's name
	small      int                // how many have a small gateway
}

// addTool adds one Tool to the set, or leaves it out with the reason. It changes the set only once everything fits.
func (r *renderer) addTool(all *toolSet, t drivers.Tool, in drivers.Accepted) {
	o, what := all.o, "Tool "+all.o.Org.Name+"/"+t.Name
	// 1. Where do its calls go, and who may make them?
	target, small, ok := r.toolTarget(o.Org, t, what, in)
	if !ok {
		return
	}
	its, grantees := r.toolRules(o, all.issuer, t, what, all.agents)
	if len(its) == 0 {
		return // nobody may use it
	}

	// 2. Does it fit beside the Tools that are there already?
	condition := who(all.issuer, o.Token, grantees)
	if len(condition) > mostExpression || slices.ContainsFunc(its, func(x string) bool { return len(x) > mostExpression }) {
		r.leave(what, "NotSupported", "too many agents may use it: their rule has more than the %d characters that agentgateway takes", mostExpression)
		return
	}
	if len(all.rules)+len(its) > mostExpressions {
		r.leave(what, "NotSupported", "the Org's Tools need more than the %d rules that agentgateway takes. The first Tools by name are served", mostExpressions)
		return
	}
	if len(all.servers) == mostTargets {
		r.leave(what, "NotSupported", "agentgateway serves at most %d Tools of an Org, the first by name", mostTargets)
		return
	}
	granted := "jwt." + o.Token.Agent + " in " + list(slices.Compact(slices.Sorted(slices.Values(grantees))))
	said := append(slices.Clone(all.said), spoken{t, granted})
	words, fits := guardrails(said)
	if !fits {
		r.leave(what, "NotSupported", "the descriptions of the Org's Tools are longer than agentgateway takes, together or one of them. The first Tools by name are served")
		return
	}
	if small.name != "" {
		if all.small++; all.small > r.s.toolsPerOrg {
			r.leave(what, "NotSupported", "the provider serves at most %d openapi Tools of an Org, the first by name. Its setting is openapi.toolsPerOrg", r.s.toolsPerOrg)
			return
		}
		r.objects = append(r.objects, small.objects...)
		r.smallProbe(o.Org, r.named(o.Org.Name, t.Name, "live"), small)
	}

	// 3. It's served.
	if target.key != nil {
		all.keys[t.Name] = *target.key
	}
	all.servers = append(all.servers, map[string]any{"name": t.Name, "static": target.server()})
	all.conditions = append(all.conditions, condition)
	all.rules = append(all.rules, its...)
	all.clients = append(all.clients, grantees...)
	all.said, all.words = said, words
}

// server is a target in agentgateway's form.
func (t target) server() map[string]any {
	policies := map[string]any{"auth": t.auth()}
	if t.tls {
		policies["tls"] = map[string]any{} // the certificate must be of a public authority, and for this host
	}
	return map[string]any{"host": t.host, "port": int64(t.port), "path": t.path, "protocol": "StreamableHTTP", "policies": policies}
}

// toolObjects makes the three objects of an Org's Tools: one backend, one policy and one route, all with the same name.
func (r *renderer) toolObjects(all *toolSet) {
	o := all.o
	// The gateway asks only the servers of Tools that the agent was granted. agentgateway refuses a condition where there's only one server.
	if len(all.servers) > 1 {
		for i, c := range all.conditions {
			all.servers[i].(map[string]any)["condition"] = c
		}
	}
	n := r.named(o.Org.Name, allTools)
	r.add(agw, "AgentgatewayBackend", n, o.Org.UID, nil, map[string]any{
		"mcp": map[string]any{
			"sessionRouting": "Stateless",
			"prefixMode":     "Always",   // `<tool>_<name>`, also for an Org with one Tool: a second one must not change the first one's names
			"failureMode":    "FailOpen", // a server that fails is left out of a list, and the other Tools go on
			"targets":        all.servers,
		},
		"policies": map[string]any{
			// No `auth` here: each target says for itself what it gets. One here would hold for each target whose own agentgateway can't use, so a
			// user's token could go to a server outside.
			"mcp": map[string]any{"authorization": allow(all.rules...), "guardrails": all.words},
		},
	})
	r.add(agw, "AgentgatewayPolicy", n, o.Org.UID, nil, map[string]any{
		"targetRefs": targets("HTTPRoute", gwGroup, n),
		"traffic":    r.check(o, whoAll(all.issuer, o.Token, all.clients)...),
	})
	r.add(gwAPI, "HTTPRoute", n, o.Org.UID, nil, toolsRoute(r.s.gateway, o.Org.Name, n))
}

// toolsRoute is the route to an Org's Tools. It has two rules for the same path, which differ in their time limits: a tool's call may take long, and
// any other request, such as a list, may not.
//
// The identity broker says which request is a tool call. An agent can't: the broker passes on no such header of a call.
func toolsRoute(gateway, org, backend string) map[string]any {
	route := route(gateway, toolsPath(org), "Exact", backend)
	other := route["rules"].([]any)[0].(map[string]any)
	call := maps.Clone(other)
	call["matches"] = []any{map[string]any{"path": map[string]any{"type": "Exact", "value": toolsPath(org)},
		"headers": []any{map[string]any{"type": "Exact", "name": drivers.ToolCallHeader, "value": "true"}}}}
	// A request can take three steps at a Tool: agentgateway may open a session first. backendRequest limits each step, and request all of them.
	call["timeouts"] = map[string]any{"request": longestTool, "backendRequest": longestTool}
	other["timeouts"] = map[string]any{"request": longestList, "backendRequest": longestStep}
	route["rules"] = []any{call, other}
	return route
}

// toolRules is the rules of a Tool's operations, and the clients of the agents that are granted one. Operations that the same agents and roles may
// use share a rule: agentgateway takes a limited number of rules for all of an Org's Tools.
func (r *renderer) toolRules(o drivers.Rules, issuer string, t drivers.Tool, what string, agents []agent) (rules, clients []string) {
	names := map[string][]string{} // the operations' names at the backend, by who may use them
	for _, op := range slices.Sorted(maps.Keys(t.Operations)) {
		// The agent sees the backend's name after the Tool's: agentgateway can't give another. A model API refuses a whole request for one tool
		// with a name that it doesn't take.
		seen := t.Name + "_" + t.Operations[op]
		if !operation(op) || !toolName(seen) {
			r.leave(what, "NotSupported", "an operation is left out: `<tool>_<the operation's name at the backend>` must have at most 64 letters, digits, _ and -")
			continue
		}
		at, _ := quoted(t.Operations[op])
		var grantees []string
		for _, a := range agents {
			if slices.Contains(a.Operations, t.Name+"."+op) {
				grantees = append(grantees, a.client)
			}
		}
		var roles []string
		for _, role := range o.Roles[t.Name+"."+op] {
			if q, ok := quoted(role); ok {
				roles = append(roles, q)
			}
		}
		if len(grantees) == 0 || len(roles) == 0 {
			continue // nobody may use it
		}
		slices.Sort(roles)
		clients = append(clients, grantees...)
		may := who(issuer, o.Token, grantees) + " && jwt." + o.Token.Roles + ".exists(r, r in " + list(slices.Compact(roles)) + ")"
		names[may] = append(names[may], at)
	}
	for _, may := range slices.Sorted(maps.Keys(names)) {
		slices.Sort(names[may])
		var some []string
		for _, n := range slices.Compact(names[may]) {
			if len(some) > 0 && len(toolRule(t.Name, append(slices.Clone(some), n), may)) > mostExpression {
				rules, some = append(rules, toolRule(t.Name, some, may)), nil
			}
			some = append(some, n)
		}
		rules = append(rules, toolRule(t.Name, some, may))
	}
	return rules, clients
}

// toolRule is one rule: these operations of this Tool, for who may use them. rightsOf reads it again.
func toolRule(tool string, quotedNames []string, may string) string {
	return `mcp.tool.target == "` + tool + `" && mcp.tool.name in ` + list(quotedNames) + " && " + may
}

// toolsPath is where an Org's Tools are.
func toolsPath(org string) string { return "/tools/" + org }

// spoken is a Tool whose words agents read, and the expression that's true for an agent that was granted the Tool.
type spoken struct {
	drivers.Tool
	granted string
}

// guardrails puts the Tools' own words where an agent would read the backends': their descriptions in place of the servers' instructions, and the
// description of each operation that has one. It's false if they're too long. agentgateway evaluates these itself, and gives an error instead of
// the backends' words if it can't. It does so once, on the answer for all Tools together, and each expression gets what the one before made.
//
// The rest of the backends' text stays: the description of an operation for which the Tool has none, titles, and what's in a schema or a result.
func guardrails(tools []spoken) (map[string]any, bool) {
	var all []any
	fits := true
	answers := func(transform string, methods ...string) {
		on := map[string]any{}
		for _, m := range methods {
			on[m] = "Response"
		}
		fits = fits && len(transform) <= mostExpression
		all = append(all, map[string]any{"methods": on, "expression": map[string]any{"transform": transform}})
	}
	// Always, also without a description: the servers' instructions are for a whole conversation, and nobody approved them. An agent reads only of
	// the Tools that it was granted.
	about, first := `""`, true
	instructions := func() {
		answers(`mcp.result.merge({"instructions": `+about+`})`, "initialize", "server/discover")
		about, first = "mcp.result.instructions", false
	}
	for _, t := range tools {
		if t.Description == "" {
			continue
		}
		next := " + (" + t.granted + " ? " + literal("["+t.Name+"]\n"+t.Description+"\n") + ` : "")`
		if len(about)+len(next)+len(`mcp.result.merge({"instructions": })`) > mostExpression {
			instructions()
		}
		about += next
	}
	if first || about != "mcp.result.instructions" {
		instructions()
	}

	words := map[string]string{} // by the name that an agent sees
	list := func(words map[string]string) string {
		return `mcp.result.merge({"tools": mcp.result.tools.map(t, ` + literal(words) + `.with(d, t.name in d ? t.merge({"description": d[t.name]}) : t))})`
	}
	length := len(list(words))
	for _, t := range tools {
		for _, op := range slices.Sorted(maps.Keys(t.Descriptions)) {
			at, there := t.Operations[op]
			if !there {
				continue
			}
			one := map[string]string{t.Name + "_" + at: t.Descriptions[op]}
			more := len(literal(one)) - 1 // without the braces, with a comma
			if len(words) > 0 && length+more > mostExpression {
				answers(list(words), "tools/list")
				words, length = map[string]string{}, len(list(map[string]string{}))
			}
			maps.Copy(words, one)
			length += more
		}
	}
	if len(words) > 0 {
		answers(list(words), "tools/list")
	}
	return map[string]any{"processors": all}, fits && len(all) <= mostGuardrails
}

// literal writes a string, or a map of strings, for an expression. JSON's form of both is also CEL's, and JSON sorts the keys.
func literal(v any) string {
	b, _ := json.Marshal(v) // no string can fail
	return string(b)
}

// toolTarget is where the first gateway sends a Tool's calls: to an mcp backend itself, and to the small gateway of an openapi one.
func (r *renderer) toolTarget(org drivers.Org, t drivers.Tool, what string, in drivers.Accepted) (target, small, bool) {
	if t.Backend == "openapi" && r.s.small.namespace == "" {
		r.leave(what, "NotSupported", "the provider has no setting openapi, which agentgateway's driver needs to serve a Tool with an openapi backend")
		return target{}, small{}, false
	}
	if t.Backend != "openapi" {
		to, ok := r.backendOf(org.Name, t, what)
		if ok && t.Credential {
			to.key, ok = r.keyOf(org.Name, t, what, to, in.ToolKeys)
		}
		return to, small{}, ok
	}
	if !r.usable(t, what) {
		return target{}, small{}, false
	}
	var document []byte
	if t.API != nil {
		document = in.Documents[t.API.Hash]
	}
	g, err := smallGateway(r.s.small, r.provider, org, t, document)
	if err != nil {
		reason := "NotSupported"
		if e, ok := errors.AsType[*drivers.Error](err); ok {
			reason = e.Reason
		}
		r.leave(what, reason, "%s", err)
		return target{}, small{}, false
	}
	return g.calls, g, true
}

// usable says whether the driver can serve a Tool at all, whatever its backend.
func (r *renderer) usable(t drivers.Tool, what string) bool {
	switch {
	case !plain(t.Name) || t.UID == "":
		r.leave(what, "NotSupported", "the Tool has no name or uid that the driver can use")
	case t.Credential && t.Backend == "openapi":
		r.leave(what, "NotSupported", "agentgateway's driver can't add a key for an openapi backend yet")
	case t.Credential && t.ActsAs != "agent":
		r.leave(what, "NotSupported", "a backend that gets a key can't tell users apart, so the Tool must act as the agent")
	case t.ActsAs != "user" && !t.Credential:
		r.leave(what, "NotSupported", "the Tool acts as the agent and has no key, and agentgateway's driver can't give the backend the agent's own identity yet")
	default:
		return true
	}
	return false
}

// target is where the first gateway sends a Tool's calls.
type target struct {
	host, path string
	port       int
	tls        bool
	key        *toolKey // what the backend gets in place of the user's token
}

// backendOf is where a Tool's calls go. An Org's team wrote the address, so it's checked as the reader checks it, and the gateway gets it only
// as a host, a port and a path.
//
// A Tool that acts as the user must also be a Service in the Org's own namespace. The backend gets the user's token for this gateway, which it could
// use at the gateway as that user. Until the token is exchanged for one of the backend's own, it may go only to the Org's own Services.
//
// A Tool with a key can be outside, over https only. The gateway resolves the name itself, and the driver can't check what it resolves to: a public name
// could resolve to an address in the cluster, or a name of two labels be completed by the search list. What answers there needs a certificate of a
// public authority for that name. Without one, the gateway ends the connection before it sends the key or the call.
func (r *renderer) backendOf(org string, t drivers.Tool, what string) (target, bool) {
	switch {
	case t.Backend != "mcp":
		r.leave(what, "NotSupported", "agentgateway's driver serves Tools with an mcp or openapi backend only, and not %s", t.Backend)
	case !r.usable(t, what):
	case checks.AddressError(t.URL, org) != "":
		r.leave(what, "HostNotAllowed", "%s", checks.AddressError(t.URL, org))
	default:
		u, err := url.Parse(t.URL)
		if err == nil && !inCluster(u.Hostname()) && !t.Credential {
			// AddressError takes a Service only in the Org's own namespace, so a Service here is one of the Org's.
			r.leave(what, "HostNotAllowed", "agentgateway's driver sends a Tool's calls, with the user's token, only to a Service in the Org's own namespace, %s", org)
			return target{}, false
		}
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			!path(u.EscapedPath()) || u.EscapedPath() != u.Path || len(t.URL) > 1024 {
			r.leave(what, "HostNotAllowed", "its address must be http or https, with a plain path, and no user, query or fragment")
			return target{}, false
		}
		p := u.Path
		if p == "" {
			p = "/mcp" // agentgateway's default
		}
		return target{host: strings.ToLower(u.Hostname()), path: p, port: port(u), tls: u.Scheme == "https"}, true
	}
	return target{}, false
}
