package agentgateway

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
	// hashHeader is in each answer of an Org's routes to Models and Tools, with the hash of the Org's own part of the configuration.
	hashHeader = "x-loopstrata-config"
	// longestTool is how long a Tool's call may take until its answer begins: the longest request that agent-proxy allows. Without a limit of ours,
	// agentgateway 1.8.1 ends a Tool's call after 10 seconds. It has no such limit for a Model's call.
	longestTool = "5m"
)

// Render makes the configuration of one part. It's a JSON list of Kubernetes objects, in the order that Deploy writes them: backends, then
// policies, then routes. So a route never reaches a copy before what checks its calls, if the copy takes them in that order. If it doesn't,
// the policy DenyPolicy refuses the calls.
//
// Each Org gets a route that answers with the configuration's hash, at /.loopstrata/<part>/<the Org's uid>: Live asks each copy there. The
// path has the uid and not the name, so that nobody who reaches the gateway can find which Orgs it serves. Deploy writes these routes last.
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

type renderer struct {
	s                       settings
	provider, part, gateway string

	objects  []map[string]any
	answers  []map[string]any // the answer of each Org's route that has the configuration's hash. Render puts it in
	headers  []map[string]any // the header of each route of the Org that's being rendered. run puts the Org's hash in
	left     []drivers.Left
	keys     []drivers.Key
	versions []string // `<secret>=<version>`, for the configuration's hash
}

func (r *renderer) leave(what, reason, format string, args ...any) {
	r.left = append(r.left, drivers.Left{What: what, Reason: reason, Message: fmt.Sprintf(format, args...)})
}

func (r *renderer) run(in drivers.Accepted) error {
	models := map[string]drivers.Model{}
	if r.part == "models" {
		models = r.models(in.Models)
	}
	used := map[string]bool{}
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

func name(o map[string]any) string { return o["metadata"].(map[string]any)["name"].(string) }

func (r *renderer) encode() ([]byte, error) { return encode(r.objects) }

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
// name. Each Org's route that answers with the hash has three parts, a Model's or a Tool's four, and the one to a Tool's small gateway five.
func (r *renderer) named(parts ...string) string {
	return strings.Join(append([]string{r.provider, r.part}, parts...), ".")
}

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

type agent struct {
	drivers.Rights
	client string
}

// who is the rule for a call by one of these clients, with a token of the Org's issuer. Both are checked together: a rule on the name alone
// let another Org's client of that name in.
func who(issuer string, t drivers.Token, clients []string) string {
	slices.Sort(clients)
	return issuer + " && jwt." + t.Agent + " in " + list(slices.Compact(clients))
}

// check is the policy of one of the Org's routes: only a token of its issuer, for this gateway, and only these agents.
func (r *renderer) check(o drivers.Rules, rule string) map[string]any {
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
		"authorization":  allow(rule),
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

func route(gateway, path, pathType string, backend string) map[string]any {
	rule := map[string]any{"matches": []any{map[string]any{"path": map[string]any{"type": pathType, "value": path}}}}
	if backend != "" {
		rule["backendRefs"] = []any{map[string]any{"group": "agentgateway.dev", "kind": "AgentgatewayBackend", "name": backend}}
	}
	return map[string]any{"parentRefs": []any{map[string]any{"name": gateway}}, "rules": []any{rule}}
}

func targets(kind, group, name string) []any {
	return []any{map[string]any{"group": group, "kind": kind, "name": name}}
}

// probe is the Org's route that answers with the configuration's hash, without a token. The hash is public. The path has the Org's uid, not
// its name: a name that anyone could try would show which Orgs the gateway serves.
func (r *renderer) probe(o drivers.Org) {
	n := r.named(o.Name)
	answer := map[string]any{"status": int64(200), "body": ""}
	r.answers = append(r.answers, answer)
	r.add(gwAPI, "HTTPRoute", n, o.UID, map[string]string{probeLabel: "true"}, route(r.s.gateway, "/.loopstrata/"+r.part+"/"+string(o.UID), "Exact", ""))
	r.add(agw, "AgentgatewayPolicy", n, o.UID, map[string]string{probeLabel: "true"}, map[string]any{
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
		case m.API != "openai-chat" && m.API != "anthropic-messages":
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
	granted := map[string][]string{}
	for _, a := range r.agents(o) {
		for _, m := range a.Models {
			granted[m] = append(granted[m], a.client)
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
		used[m] = true
		n := r.named(o.Org.Name, m)
		r.add(agw, "AgentgatewayPolicy", n, o.Org.UID, nil, map[string]any{
			"targetRefs": targets("HTTPRoute", gwGroup, n),
			"traffic":    r.check(o, rule),
		})
		r.add(gwAPI, "HTTPRoute", n, o.Org.UID, nil, route(r.s.gateway, "/models/"+o.Org.Name+"/"+m, "PathPrefix", r.named(m)))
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
	endpoint := map[string]string{"openai-chat": "/v1/chat/completions", "anthropic-messages": "/v1/messages"}[m.API]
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

func port(u *url.URL) int {
	if p, err := strconv.Atoi(u.Port()); err == nil {
		return p
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// tools gives each of the Org's Tools a backend and a route. A call needs the issuer and the agent on the route, and at the backend the
// agent's grant of that operation and a role that may use it, both together.
func (r *renderer) tools(o drivers.Rules, issuer string, in drivers.Accepted) {
	agents := r.agents(o)
	given := slices.Clone(o.Tools)
	slices.SortFunc(given, func(a, b drivers.Tool) int { return strings.Compare(a.Name, b.Name) })
	own := 0 // the Tools that have a small gateway
	for i, t := range given {
		what := "Tool " + o.Org.Name + "/" + t.Name
		if (i > 0 && t.Name == given[i-1].Name) || (i+1 < len(given) && t.Name == given[i+1].Name) {
			r.leave(what, "NotSupported", "the Tool is given twice, so neither is rendered")
			continue
		}
		target, small, ok := r.toolTarget(o.Org, t, what, in.Documents)
		if !ok {
			continue
		}
		var rules []string
		var clients []string
		for _, op := range slices.Sorted(maps.Keys(t.Operations)) {
			at, ok := quoted(t.Operations[op])
			if !operation(op) || !ok {
				r.leave(what, "NotSupported", "an operation's name has a character that the driver doesn't put in a rule, so the operation is left out")
				continue
			}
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
			rules = append(rules, "mcp.tool.name == "+at+" && "+who(issuer, o.Token, grantees)+" && jwt."+o.Token.Roles+".exists(r, r in "+list(slices.Compact(roles))+")")
		}
		if len(rules) == 0 {
			continue
		}
		if len(rules) > mostExpressions || slices.ContainsFunc(rules, func(x string) bool { return len(x) > mostExpression }) {
			r.leave(what, "NotSupported", "its rules are more than agentgateway takes: at most %d operations, and a rule of at most %d characters", mostExpressions, mostExpression)
			continue
		}
		// The route's rule has the agents of all operations, so it can be too long when no operation's rule is.
		rule := who(issuer, o.Token, clients)
		if len(rule) > mostExpression {
			r.leave(what, "NotSupported", "too many agents may use it: their rule has more than the %d characters that agentgateway takes", mostExpression)
			continue
		}
		n := r.named(o.Org.Name, t.Name)
		var labels map[string]string
		if small.name != "" { // Deploy finds by it which small gateway the Tool uses
			if own++; own > r.s.toolsPerOrg {
				r.leave(what, "NotSupported", "the provider serves at most %d openapi Tools of an Org, the first by name. Its setting is openapi.toolsPerOrg", r.s.toolsPerOrg)
				continue
			}
			labels = map[string]string{smallLabel: small.name}
			r.objects = append(r.objects, small.objects...)
		}
		words, ok := guardrails(t)
		if !ok {
			r.leave(what, "NotSupported", "the descriptions of its operations are longer together than the %d characters that agentgateway takes", mostExpression)
			continue
		}
		policies := map[string]any{
			"mcp": map[string]any{"authorization": allow(rules...), "guardrails": words},
			// The backend sees the user's token: it acts as the user. That token is valid at this gateway, so the backend could use it here
			// too. backendOf takes only a Service in the Org's own namespace for that reason.
			"auth": map[string]any{"passthrough": map[string]any{}},
		}
		if target.tls {
			policies["tls"] = map[string]any{}
		}
		r.add(agw, "AgentgatewayBackend", n, o.Org.UID, labels, map[string]any{
			"mcp": map[string]any{
				"sessionRouting": "Stateless",
				"targets": []any{map[string]any{"name": t.Name, "static": map[string]any{
					"host": target.host, "port": int64(target.port), "path": target.path, "protocol": "StreamableHTTP"}}},
			},
			"policies": policies,
		})
		r.add(agw, "AgentgatewayPolicy", n, o.Org.UID, labels, map[string]any{
			"targetRefs": targets("HTTPRoute", gwGroup, n),
			"traffic":    r.check(o, rule),
		})
		to := route(r.s.gateway, "/tools/"+o.Org.Name+"/"+t.Name, "PathPrefix", n)
		// A call can take three steps at the Tool: agentgateway may open a session first. backendRequest limits each step, and request all of them.
		to["rules"].([]any)[0].(map[string]any)["timeouts"] = map[string]any{"request": longestTool, "backendRequest": longestTool}
		r.add(gwAPI, "HTTPRoute", n, o.Org.UID, labels, to)
		if small.name != "" {
			r.smallProbe(o.Org, n+".live", small)
		}
	}
}

// guardrails puts the Tool's own words where an agent would read the backend's: its description in place of the server's instructions, and the
// description of each operation that has one. It's false if they're too long. agentgateway evaluates these itself, and gives an error instead of
// the backend's words if it can't.
//
// The rest of the backend's text stays: the description of an operation for which the Tool has none, titles, and what's in a schema or a result.
func guardrails(t drivers.Tool) (map[string]any, bool) {
	var all []any
	answers := func(transform string, methods ...string) {
		on := map[string]any{}
		for _, m := range methods {
			on[m] = "Response"
		}
		all = append(all, map[string]any{"methods": on, "expression": map[string]any{"transform": transform}})
	}
	// Always, also without a description: the server's instructions are for a whole conversation, and nobody approved them.
	answers(`mcp.result.merge({"instructions": `+literal(t.Description)+`})`, "initialize", "server/discover")
	said := map[string]string{}
	for op, d := range t.Descriptions {
		if at, there := t.Operations[op]; there {
			said[at] = d
		}
	}
	if len(said) > 0 {
		list := `mcp.result.merge({"tools": mcp.result.tools.map(t, ` + literal(said) + `.with(d, t.name in d ? t.merge({"description": d[t.name]}) : t))})`
		if len(list) > mostExpression {
			return nil, false
		}
		answers(list, "tools/list")
	}
	return map[string]any{"processors": all}, true
}

// literal writes a string, or a map of strings, for an expression. JSON's form of both is also CEL's, and JSON sorts the keys.
func literal(v any) string {
	b, _ := json.Marshal(v) // no string can fail
	return string(b)
}

// toolTarget is where the first gateway sends a Tool's calls: to an mcp backend itself, and to the small gateway of an openapi one.
func (r *renderer) toolTarget(org drivers.Org, t drivers.Tool, what string, documents map[string][]byte) (target, small, bool) {
	if t.Backend == "openapi" && r.s.small.namespace == "" {
		r.leave(what, "NotSupported", "the provider has no setting openapi, which agentgateway's driver needs to serve a Tool with an openapi backend")
		return target{}, small{}, false
	}
	if t.Backend != "openapi" {
		to, ok := r.backendOf(org.Name, t, what)
		return to, small{}, ok
	}
	if !r.usable(t, what) {
		return target{}, small{}, false
	}
	var document []byte
	if t.API != nil {
		document = documents[t.API.Hash]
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
	case t.ActsAs != "user":
		r.leave(what, "NotSupported", "the Tool acts as the agent, and agentgateway's driver can't give the backend the agent's own identity yet")
	case t.Credential:
		r.leave(what, "NotSupported", "agentgateway's driver can't add a key for the backend yet")
	default:
		return true
	}
	return false
}

type target struct {
	host, path string
	port       int
	tls        bool
}

// backendOf is where a Tool's calls go. An Org's team wrote the address, so it's checked as the reader checks it, and the gateway gets it only
// as a host, a port and a path.
//
// It must also be a Service in the Org's own namespace. The gateway resolves the name itself, and the driver can't check what it resolves
// to: a public name could resolve to an address in the cluster, or a name of two labels be completed by the search list. And the backend
// gets the user's token for this gateway, which it could use at the gateway as that user. Until the token is exchanged for one of the
// backend's own, it may go only to the Org's own Services.
func (r *renderer) backendOf(org string, t drivers.Tool, what string) (target, bool) {
	switch {
	case t.Backend != "mcp":
		r.leave(what, "NotSupported", "agentgateway's driver serves Tools with an mcp or openapi backend only, and not %s", t.Backend)
	case !r.usable(t, what):
	case checks.AddressError(t.URL, org) != "":
		r.leave(what, "HostNotAllowed", "%s", checks.AddressError(t.URL, org))
	default:
		u, err := url.Parse(t.URL)
		if err == nil && !inCluster(u.Hostname()) {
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
