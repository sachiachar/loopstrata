package checks

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"loopstrata.org/controller/catalogue"
)

// This file is references.py, function by function and in the same order. Change both together: the cases in tests/fixtures/cases/ fail if
// they differ. The addresses that an Org's team may write are in address.go.

// findings collects what the checks find.
type findings []Finding

// say adds a finding about one resource. An empty condition makes nothing False.
type say func(condition, reason, format string, args ...any)

func (f *findings) about(d Resource) say {
	return func(condition, reason, format string, args ...any) {
		*f = append(*f, Finding{d.Kind(), d.Org(), d.Name(), condition, reason, fmt.Sprintf(format, args...)})
	}
}

// Audience is the audience of the tokens that a provider accepts as a gateway of a part, models or tools. `given` is its `audience`, if it has
// one. The part is always in it, so a token for one gateway doesn't work at the other.
func Audience(provider, given, part string) string { return cmp.Or(given, provider) + "-" + part }

// Audiences is each audience that a provider with the driver d accepts: one for each part as a gateway, and its own if it's a code sandbox
// that's reached directly.
func Audiences(provider, given string, d catalogue.Driver) []string {
	var out []string
	for _, part := range []string{"models", "tools"} {
		if slices.Contains(d.Parts, part) {
			out = append(out, Audience(provider, given, part))
		}
	}
	if slices.Contains(d.Features, "direct") {
		out = append(out, cmp.Or(given, provider))
	}
	return out
}

// Platform gives the Platform's `DriversFound` and `ConfigValid`.
func Platform(platform Resource, cat *catalogue.Catalogue) []Finding {
	var f findings
	ps, say := platform.Spec(), f.about(platform)
	for n, p := range inOrder(dict(ps["providers"])) {
		checkProvider(say, "DriversFound", "ConfigValid", "provider "+n, dict(p), cat)
	}
	first := map[string]string{}
	for n, p := range inOrder(dict(ps["providers"])) {
		for _, audience := range Audiences(n, text(at(dict(p), "audience")), cat.Drivers[text(at(dict(p), "driver"))]) {
			if other, there := first[audience]; there {
				say("ConfigValid", "SameAudience", "providers %s and %s both get the audience %s, so a token for one works at the other: give one another `audience`", other, n, audience)
			} else {
				first[audience] = n
			}
		}
	}
	checkUse(say, "DriversFound", ps["use"], dict(ps["providers"]), cat)
	return f
}

// checkProvider says whether there's a driver for a provider, under the condition `exists`, and whether its settings are complete, under `right`.
func checkProvider(say say, exists, right, what string, p map[string]any, cat *catalogue.Catalogue) {
	driver := text(p["driver"])
	d, ok := cat.Drivers[driver]
	if !ok {
		say(exists, "DriverNotFound", "%s: no driver named %s", what, driver)
		return
	}
	if d.URL && !has(p, "url") {
		say(right, "UrlMissing", "%s: driver %s needs a url", what, driver)
	}
	wrong := Config(d.Config, config(p), what+": config")
	for _, w := range wrong {
		say(right, "ConfigInvalid", "%s", w)
	}
	if len(wrong) > 0 || has(p, "credential") {
		return
	}
	if keys, err := cat.KeysOf(p); err != nil {
		say(right, "ConfigInvalid", "%s: %v", what, err)
	} else if len(keys) > 0 {
		var sets []string
		for _, s := range keys {
			sets = append(sets, strings.Join(s, " + "))
		}
		say(right, "CredentialMissing", "%s: needs a credential, a Secret with %s", what, strings.Join(sets, " or "))
	}
}

func checkUse(say say, condition string, use any, providers map[string]any, cat *catalogue.Catalogue) {
	for part, n := range inOrder(dict(use)) {
		n := text(n)
		driver := text(at(providers, n, "driver"))
		if !has(providers, n) {
			say(condition, "NotFound", "use.%s: %s is not one of the Platform's providers", part, n)
		} else if d, ok := cat.Drivers[driver]; ok && !slices.Contains(d.Parts, part) {
			say(condition, "WrongPart", "use.%s: %s's driver, %s, can't be used for %s", part, n, driver, part)
		}
	}
}

// config is the settings of a provider or a resource: none is the same as empty.
func config(of map[string]any) any {
	if has(of, "config") {
		return of["config"]
	}
	return map[string]any{}
}

var step = regexp.MustCompile(`([0-9]+)([smh])`)

// seconds in a duration. One that's absurdly long is infinite, and not an overflow that looks short.
func seconds(duration string) float64 {
	total := 0.0
	for _, m := range step.FindAllStringSubmatch(duration, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		total += n * map[string]float64{"s": 1, "m": 60, "h": 3600}[m[2]]
	}
	return total
}

// OperationID is an operation of an Org: `<tool>.<operation>`.
type OperationID struct{ Org, Name string }

// Operation is whose identity an operation acts as, and its effect.
type Operation struct{ ActsAs, Effect string }

// publishes is the kinds whose Tool the controller makes, and what its name starts with.
var publishes = map[string]string{"Knowledge": "knowledge-", "Memory": "memory-"}

// Operations is every operation there is. A Knowledge and a Memory publish theirs.
//
// A Tool that has the name of theirs counts for nothing, wherever it stands: otherwise it could make `forget` a read, or any other effect.
// checkTools reports it.
func Operations(docs []Resource) map[OperationID]Operation {
	about, made := map[OperationID]Operation{}, map[resourceID]bool{}
	for _, d := range docs {
		if start, ok := publishes[d.Kind()]; ok {
			made[resourceID{"Tool", d.Org(), start + d.Name()}] = true
		}
	}
	for _, d := range docs {
		switch org, n := d.Org(), d.Name(); d.Kind() {
		case "Tool":
			if made[idOf(d)] {
				continue
			}
			actsAs := text(d.Spec()["actsAs"])
			if actsAs == "" {
				actsAs = "user"
			}
			for op, o := range dict(d.Spec()["operations"]) {
				about[OperationID{org, n + "." + op}] = Operation{actsAs, text(at(o, "effect"))}
			}
		case "Knowledge":
			about[OperationID{org, publishes["Knowledge"] + n + ".search"}] = Operation{"agent", "read"}
		case "Memory":
			for op, effect := range catalogue.TheModel().MemoryOperations {
				about[OperationID{org, publishes["Memory"] + n + "." + op}] = Operation{"user", effect}
			}
		}
	}
	return about
}

// Rights is what an AccessPolicy gives an agent, in full.
type Rights struct {
	Tools, Models, Egress []string
	Grant                 map[string]any // the rest of what the policy says of the agent, such as its budget and roles; nil if it names it nowhere
}

// RightsOf is an agent's rights, from an AccessPolicy's spec: its own, and its sets' except what's irreversible.
func RightsOf(policy map[string]any, agent string, effectOf func(operation string) string) Rights {
	g := dict(at(policy, "agents", agent))
	r := Rights{Tools: texts(g["tools"]), Models: texts(g["models"]), Egress: texts(g["egress"]), Grant: g}
	for _, set := range texts(g["sets"]) {
		held := dict(at(policy, "sets", set))
		r.Tools = add(r.Tools, slices.DeleteFunc(texts(held["tools"]), func(op string) bool { return effectOf(op) == "irreversible" }))
		r.Models = add(r.Models, texts(held["models"]))
		r.Egress = add(r.Egress, texts(held["egress"]))
	}
	return r
}

// Withheld is what an AccessPolicy's sets name and don't grant: each set, and the operation that's irreversible.
func Withheld(policy map[string]any, effectOf func(operation string) string) [][2]string {
	var found [][2]string
	for name, held := range inOrder(dict(policy["sets"])) {
		for _, op := range texts(at(held, "tools")) {
			if effectOf(op) == "irreversible" {
				found = append(found, [2]string{name, op})
			}
		}
	}
	return found
}

// add appends the names that aren't there yet.
func add(to, names []string) []string {
	for _, n := range names {
		if !slices.Contains(to, n) {
			to = append(to, n)
		}
	}
	return to
}

// Outside is the hosts of an `internal` EgressProfile that an Org's agents may not reach, and why: in the cluster, only its own Services.
func Outside(profile Resource, org string) []string {
	if internal, _ := profile.Spec()["internal"].(bool); !internal {
		return nil // the schema keeps the others out of the cluster
	}
	var found []string
	for _, rule := range list(profile.Spec()["rules"]) {
		for _, scheme := range []string{"https", "http"} {
			for _, h := range texts(at(rule, scheme, "hosts")) {
				// A wildcard is checked as one name that it matches.
				if wrong := AddressError(scheme+"://"+strings.ReplaceAll(h, "*", "any"), org); wrong != "" {
					found = append(found, scheme+"://"+h+" "+wrong)
				}
			}
		}
	}
	return found
}

// checkSources checks the addresses of git repositories and buckets.
func checkSources(say say, condition, org string, sources []any) {
	for _, s := range sources {
		for _, k := range []string{"git", "bucket"} {
			if !has(dict(s), k) {
				continue
			}
			address := cmp.Or(text(at(s, k, "repo")), text(at(s, k, "url")))
			if wrong := AddressError(address, org); wrong != "" {
				say(condition, "HostNotAllowed", "%s %s %s", k, shown(address), wrong)
			}
		}
	}
}

// given is the resources to check, with what several checks ask of them.
type given struct {
	findings
	cat      *catalogue.Catalogue
	by       map[string][]Resource // each kind's, in their order
	named    map[resourceID]Resource
	platform map[string]any // its spec
	orgs     map[string]Resource
	policies map[string]Resource       // by Org
	ops      map[OperationID]Operation // the Orgs' only
}

type resourceID struct{ kind, org, name string }

func idOf(d Resource) resourceID { return resourceID{d.Kind(), d.Org(), d.Name()} }

func newGiven(docs []Resource, platform Resource, cat *catalogue.Catalogue) *given {
	g := &given{cat: cat, platform: platform.Spec(), by: map[string][]Resource{}, named: map[resourceID]Resource{}, orgs: map[string]Resource{},
		policies: map[string]Resource{}, ops: Operations(docs)}
	for _, d := range docs {
		// The last of two with the same name counts.
		id := idOf(d)
		if _, twice := g.named[id]; twice {
			g.by[id.kind] = slices.DeleteFunc(g.by[id.kind], func(o Resource) bool { return idOf(o) == id })
		}
		g.named[id] = d
		g.by[id.kind] = append(g.by[id.kind], d)
	}
	for _, o := range g.by["Org"] {
		g.orgs[o.Name()] = o
	}
	for _, p := range g.by["AccessPolicy"] {
		g.policies[p.Org()] = p
	}
	for id := range g.ops {
		if !g.isOrg(id.Org) {
			delete(g.ops, id)
		}
	}
	return g
}

func (g *given) isOrg(org string) bool { _, ok := g.orgs[org]; return ok }

// has says whether there's a resource of that name. org is empty for a cluster-wide kind.
func (g *given) has(kind, name, org string) bool { return g.get(kind, name, org) != nil }

func (g *given) get(kind, name, org string) Resource { return g.named[resourceID{kind, org, name}] }

// published says whether a Tool, Knowledge or Memory of the Org has the operation.
func (g *given) published(org, op string) bool { _, ok := g.ops[OperationID{org, op}]; return ok }

func (g *given) effectIn(org string) func(op string) string {
	return func(op string) string { return g.ops[OperationID{org, op}].Effect }
}

// providerFor is the provider an Org uses for a part, its own or the Platform's. Empty if there's none.
func (g *given) providerFor(part, org string) string {
	if own := text(at(g.orgs[org].Spec(), "use", part)); own != "" {
		return own
	}
	return text(at(g.platform, "use", part))
}

// traces is an Org's own trace store; nil if it has none.
func (g *given) traces(org string) map[string]any { return dict(at(g.orgs[org].Spec(), "traces")) }

// settingsFor is what the Platform says of the provider that an Org uses for a part. For traces, the Org says it.
func (g *given) settingsFor(part, org string) map[string]any {
	if part == "traces" {
		return g.traces(org)
	}
	return dict(at(g.platform, "providers", g.providerFor(part, org)))
}

// driverFor is the description of the driver an Org uses for a part; nil if it uses none, or one we don't know.
func (g *given) driverFor(part, org string) *catalogue.Driver {
	driver := text(g.settingsFor(part, org)["driver"])
	if part == "sandboxes" && g.providerFor(part, org) == "" {
		driver = "substrate"
	}
	if d, ok := g.cat.Drivers[driver]; ok && slices.Contains(d.Parts, part) {
		return &d
	}
	return nil // checkUse and checkOrgs report one that doesn't fit
}

func (g *given) uses(part, org string) bool {
	return part == "sandboxes" || g.providerFor(part, org) != ""
}

// lacks says whether a driver the Org uses can't do it. Where the Org uses none for the part, that's reported instead.
func (g *given) lacks(feature, org string) bool {
	lacks, _ := g.lacking(feature, org)
	return lacks
}

// lacking is lacks, with the setting that's missing if the driver could do it with one.
func (g *given) lacking(feature, org string) (lacks bool, setting string) {
	f, ok := g.cat.Features[feature]
	if !ok {
		panic("checks: no feature named " + feature)
	}
	for _, part := range f.Parts {
		d := g.driverFor(part, org)
		if d == nil {
			continue
		}
		can, missing := d.Enforces(feature, dict(g.settingsFor(part, org)["config"]))
		lacks = lacks || !can
		if setting == "" {
			setting = missing
		}
	}
	return lacks, setting
}

// issuer is who issues the tokens of an Org's users and agents: a provider, for all that use it or for one Org alone.
type issuer struct{ provider, org string }

func (g *given) issuer(org string) issuer {
	i := issuer{provider: g.providerFor("identity", org)}
	if d := g.driverFor("identity", org); d != nil && d.IssuerPerOrg {
		i.org = org
	}
	return i
}

// oneIssuerOnly says whether an Org shares a gateway or a code sandbox that accepts only one issuer, and not its own. The Platform's accepts the
// Platform's, whoever else names it.
func (g *given) oneIssuerOnly(part, org string) bool {
	d, name, mine := g.driverFor(part, org), g.providerFor(part, org), g.issuer(org)
	if d == nil || slices.Contains(d.Features, "org-issuers") {
		return false
	}
	if name == text(at(g.platform, "use", part)) {
		return mine != issuer{provider: text(at(g.platform, "use", "identity"))}
	}
	return slices.ContainsFunc(g.by["Org"], func(x Resource) bool { return g.providerFor(part, x.Name()) == name && g.issuer(x.Name()) != mine })
}

// unattended checks what a run nobody asked for can't do: act as a user, or do the irreversible without an approver.
func (g *given) unattended(say say, org string, needed []string, who string) {
	approvals := dict(at(g.policies[org].Spec(), "approvals"))
	for _, op := range needed {
		if about := g.ops[OperationID{org, op}]; about.ActsAs == "user" {
			say("Granted", "NeedsUser", "%snobody asks in its runs, so it can't use %s, which acts as the user", who, op)
		} else if about.Effect == "irreversible" && !has(approvals, op) {
			say("Granted", "NoApprover", "%s%s is irreversible, and the AccessPolicy's approvals don't say who approves it", who, op)
		}
	}
}

// checkTraces checks an Org's own trace store. The Platform's status says nothing of it, so all that's wrong is under the Org's `TracesReady`.
func checkTraces(g *given, say say, org string) {
	store := g.traces(org)
	if len(store) == 0 {
		return
	}
	checkProvider(say, "TracesReady", "TracesReady", "traces", store, g.cat)
	driver := text(store["driver"])
	if d, ok := g.cat.Drivers[driver]; ok && !slices.Contains(d.Parts, "traces") {
		say("TracesReady", "WrongPart", "traces: its driver, %s, can't be used for traces", driver)
	}
	// The others aren't named: who looks after one Org may not know of them.
	if g.lacks("org-projects", org) && slices.ContainsFunc(g.by["Org"], func(x Resource) bool {
		other := g.traces(x.Name())
		return x.Name() != org && len(other) > 0 && sameStore(store, other)
	}) {
		say("TracesReady", "SharedProvider", "shares its trace store with another Org, and its driver can't keep their traces apart: give each Org a key of its own")
	}
}

// sameStore says whether two Orgs' trace stores are one: they have the same key, or the same address if one of them has none.
func sameStore(a, b map[string]any) bool {
	if has(a, "credential") && has(b, "credential") {
		return text(at(a, "credential", "name")) == text(at(b, "credential", "name"))
	}
	return strings.TrimRight(text(a["url"]), "/") == strings.TrimRight(text(b["url"]), "/")
}

// checkOrgs checks what an Org uses, its egress, and what sharing a provider with another needs.
func checkOrgs(g *given) {
	for _, o := range g.by["Org"] {
		n, say, own := o.Name(), g.about(o), dict(o.Spec()["use"])
		checkUse(say, "Ready", own, dict(g.platform["providers"]), g.cat)
		for _, e := range texts(o.Spec()["defaultEgress"]) {
			if !g.has("EgressProfile", e, "") {
				say("Ready", "NotFound", "defaultEgress %s is not an EgressProfile", e)
			}
		}
		checkTraces(g, say, n)
		if has(o.Spec(), "audit") {
			if audit := g.providerFor("audit", n); audit == "" {
				say("AuditReady", "NoProvider", "the Platform uses no provider for audit, to keep its record in")
			} else if audit == g.providerFor("history", n) {
				say("AuditReady", "SharedProvider", "%s keeps the history too, and whoever reads that could read the audit record", audit)
			}
		}
		for _, part := range []string{"models", "tools"} {
			if g.oneIssuerOnly(part, n) {
				say("IdentityReady", "TokensNotAccepted", "its tokens have an issuer of their own, and the shared %s gateway accepts only one: give the Org its own in use.%s", part, part)
			}
		}
	}
}

// checkLimits finds the Agents over an Org's `limits.agents`: the newest. Only the API server knows which those are, so files in git give one
// finding, about the Org.
func checkLimits(g *given) {
	for _, o := range g.by["Org"] {
		limits, agents := dict(o.Spec()["limits"]), []Resource{}
		made := func(a Resource) string { return text(at(a["metadata"], "creationTimestamp")) }
		for _, a := range g.by["Agent"] {
			if a.Org() == o.Name() {
				agents = append(agents, a)
			}
		}
		most := integer(limits["agents"], 0)
		if !has(limits, "agents") || len(agents) <= most {
			continue
		}
		if slices.ContainsFunc(agents, func(a Resource) bool { return made(a) == "" }) {
			g.about(o)("", "OverLimit", "has %d Agents, and its limits.agents is %d: the newest won't be Granted", len(agents), most)
			continue
		}
		// Those made in the same second are in the order of their names, so that every run refuses the same ones.
		slices.SortFunc(agents, func(a, b Resource) int { return cmp.Or(cmp.Compare(made(a), made(b)), cmp.Compare(a.Name(), b.Name())) })
		for _, a := range agents[most:] {
			g.about(a)("Granted", "OverLimit", "Org %s has more Agents than its limits.agents, %d, and this is one of the newest", o.Name(), most)
		}
	}
}

// checkModels checks a Model's provider, and whether each Org's gateway can sign in to it.
func checkModels(g *given) {
	for _, m := range g.by["Model"] {
		provider, say := text(m.Spec()["provider"]), g.about(m)
		p := dict(at(g.platform, "providers", provider))
		d, known := g.cat.Drivers[text(p["driver"])]
		if len(p) == 0 {
			say("Available", "NotFound", "provider %s is not one of the Platform's providers", provider)
		} else if known && !slices.Contains(d.Parts, "model-api") {
			say("Available", "WrongPart", "provider %s doesn't serve models", provider)
		} else {
			auth := g.cat.AuthOf(p)
			// Only a name that the driver knows is repeated: anything else there could be a secret.
			way := auth
			if _, named := d.KeysByAuth[auth]; !named && auth != d.Auth {
				way = "an unknown way"
			}
			cannot := 0
			for _, o := range g.by["Org"] {
				if gw := g.driverFor("models", o.Name()); gw != nil && auth != "" && auth != "none" && !slices.Contains(gw.Signs, auth) {
					cannot++
				}
			}
			// How many, and not which: everyone sees a Model.
			if cannot == 1 {
				say("Available", "CannotSignIn", "the model gateway's driver of 1 Org can't sign in to %s (%s)", provider, way)
			} else if cannot > 1 {
				say("Available", "CannotSignIn", "the model gateway's driver of %d Orgs can't sign in to %s (%s)", cannot, provider, way)
			}
		}
	}
}

// checkTools checks a Tool's backend, and what its drivers can do.
func checkTools(g *given) {
	for _, t := range g.by["Tool"] {
		org, say := t.Org(), g.about(t)
		if !g.isOrg(org) {
			say("OperationsFound", "NotAnOrg", "namespace %s is not an Org", org)
			continue
		}
		backend := dict(t.Spec()["backend"])
		for kind, start := range inOrder(publishes) {
			owner, starts := strings.CutPrefix(t.Name(), start)
			// The controller's own Tool names its Knowledge or Memory as the backend.
			if starts && g.has(kind, owner, org) && text(at(backend, strings.ToLower(kind), "name")) != owner {
				say("Published", "NameTaken", "has the name of the Tool that %s %s publishes: use another name", kind, owner)
			}
		}
		direct := text(at(backend, "codeSandbox", "route")) == "direct"
		if !direct && !g.uses("tools", org) {
			say("Published", "NoProvider", "the Platform uses no provider for tools")
		}
		for _, k := range []string{"openapi", "mcp"} {
			if address := text(at(backend, k, "url")); has(backend, k) {
				if wrong := AddressError(address, org); wrong != "" {
					say("OperationsFound", "HostNotAllowed", "%s %s %s", k, shown(address), wrong)
				}
			}
		}
		if has(backend, "openapi") && g.lacks("openapi", org) {
			say("Published", "NotSupported", "the tool gateway's driver can't serve an openapi backend")
		}
		if !has(backend, "codeSandbox") {
			continue
		}
		c, d := dict(backend["codeSandbox"]), g.driverFor("code", org)
		if !g.uses("code", org) {
			say("Published", "NoProvider", "the Platform uses no provider for code")
		} else if d != nil {
			if language := text(c["language"]); !slices.Contains(d.Languages, language) {
				say("Published", "NotSupported", "the code driver doesn't run %s", language)
			}
			if seconds(text(c["timeout"])) > seconds(d.Longest) {
				say("Published", "NotSupported", "the code driver stops a run at %s", d.Longest)
			}
			if text(c["keep"]) == "session" && g.lacks("code-sessions", org) {
				say("Published", "NotSupported", "the code driver can't keep data for a session")
			}
			if direct && g.lacks("direct", org) {
				say("Published", "NotSupported", "the code driver can't check who may use it, so it can't be reached directly: route must be gateway")
			} else if direct && g.oneIssuerOnly("code", org) {
				say("Published", "TokensNotAccepted", "the tokens of Org %s have an issuer of their own, and the shared code sandbox accepts only one: give the Org its own in use.code", org)
			}
		}
	}
}

// checkKnowledge checks a Knowledge's providers, settings and embedding model.
func checkKnowledge(g *given) {
	for _, k := range g.by["Knowledge"] {
		org, say := k.Org(), g.about(k)
		if !g.isOrg(org) {
			say("DatasetReady", "NotAnOrg", "namespace %s is not an Org", org)
			continue
		}
		g.needs(say, org, "knowledge", "DatasetReady")
		g.needs(say, org, "tools", "ToolPublished")
		if d := g.driverFor("knowledge", org); d != nil {
			for _, w := range Config(d.ResourceConfig, config(k.Spec()), "config") {
				say("DatasetReady", "ConfigInvalid", "%s", w)
			}
		}
		checkSources(say, "Ingested", org, list(k.Spec()["sources"]))
		model := text(k.Spec()["embeddingModel"])
		if model == "" {
			continue
		}
		granted := texts(at(g.get("AccessPolicy", "default", org).Spec(), "services", "knowledge-base", "models"))
		if !strings.HasSuffix(text(g.get("Model", model, "").Spec()["api"]), "-embeddings") {
			say("DatasetReady", "WrongModel", "embeddingModel %s is not an embedding Model", model)
		} else if !slices.Contains(granted, model) {
			say("DatasetReady", "NotGranted", "the service knowledge-base isn't granted model %s", model)
		}
	}
}

func (g *given) needs(say say, org, part, condition string) {
	if !g.uses(part, org) {
		say(condition, "NoProvider", "the Platform uses no provider for %s", part)
	}
}

// checkMemories checks a Memory's providers, and how much its driver keeps.
func checkMemories(g *given) {
	for _, m := range g.by["Memory"] {
		org, say := m.Org(), g.about(m)
		if !g.isOrg(org) {
			say("StoreReady", "NotAnOrg", "namespace %s is not an Org", org)
			continue
		}
		g.needs(say, org, "memory", "StoreReady")
		g.needs(say, org, "tools", "ToolPublished")
		if d := g.driverFor("memory", org); d != nil && integer(m.Spec()["entries"], 0) > d.Most {
			say("StoreReady", "NotSupported", "the memory driver keeps at most %d entries for a user", d.Most)
		}
	}
}

// WithoutSetting ends a sentence about what a driver can't do, if a setting would change that.
func WithoutSetting(setting string) string {
	if setting == "" {
		return ""
	}
	return " without its setting `" + setting + "`"
}

// Needs is the features of a gateway that an AccessPolicy's spec needs, with its Org's `limits`, in a fixed order. checkPolicies refuses a
// policy whose gateway lacks one, and the gateways' loop gives them to the driver.
func Needs(policy, limits map[string]any) []string {
	var grants []map[string]any
	for _, section := range []string{"agents", "services"} {
		for _, grant := range inOrder(dict(policy[section])) {
			grants = append(grants, dict(grant))
		}
	}
	asks := func(field string) bool {
		return has(limits, field) || slices.ContainsFunc(grants, func(g map[string]any) bool { return has(dict(g["budget"]), field) })
	}
	var out []string
	for _, needed := range []struct {
		feature string
		wanted  bool
	}{
		{"rate-limits", has(limits, "perUser") || slices.ContainsFunc(grants, func(g map[string]any) bool { return has(g, "perUser") || has(g, "rate") })},
		{"budgets", asks("modelTokensPerDay")},
		{"budget-switch", slices.ContainsFunc(grants, func(g map[string]any) bool { return has(dict(g["budget"]), "then") })},
		{"cost-budgets", asks("costPerMonth")},
		{"usage", asks("warnAt")},
		{"approvals", len(dict(policy["approvals"])) > 0},
	} {
		if needed.wanted {
			out = append(out, needed.feature)
		}
	}
	return out
}

// checkPolicies checks that an AccessPolicy names what exists, and that the gateways can enforce it.
func checkPolicies(g *given) {
	for _, p := range g.by["AccessPolicy"] {
		org := p.Org()
		say, sp, limits := g.about(p), p.Spec(), dict(at(g.orgs[org].Spec(), "limits"))
		effectOf := g.effectIn(org)
		// Who is granted models, and their budget.
		type user struct {
			who    string
			models []string
			budget map[string]any
		}
		var users []user
		for a, grant := range inOrder(dict(sp["agents"])) {
			users = append(users, user{"agents." + a, RightsOf(sp, a, effectOf).Models, dict(at(grant, "budget"))})
		}
		for s, grant := range inOrder(dict(sp["services"])) {
			users = append(users, user{"services." + s, texts(at(grant, "models")), dict(at(grant, "budget"))})
		}

		// What the gateways can't enforce is refused, not dropped: `Enforceable`.
		for _, feature := range Needs(sp, limits) {
			if lacks, setting := g.lacking(feature, org); lacks {
				say("Enforceable", "NotSupported", "%s, which the gateway's driver can't enforce%s", g.cat.Features[feature].Asks, WithoutSetting(setting))
			}
		}
		// A call to a Model without a price would count as free, and the budget would never be spent.
		inMoney := func(who string, models []string) {
			free := slices.DeleteFunc(slices.Clone(models), func(m string) bool {
				model := g.get("Model", m, "")
				return model == nil || has(model.Spec(), "price")
			})
			if len(free) > 0 {
				say("Enforceable", "NoPrice", "%s has a budget in money, and there's no price for %s", who, strings.Join(free, ", "))
			}
		}
		var all []string
		for _, u := range users {
			all = add(all, u.models)
			if has(u.budget, "costPerMonth") {
				inMoney(u.who, u.models)
			}
		}
		if has(limits, "costPerMonth") {
			inMoney("the Org", slices.Sorted(slices.Values(all)))
		}
		if len(dict(sp["approvals"])) > 0 && !g.uses("state", org) {
			say("Enforceable", "NoProvider", "approvals, with no provider for state to record them")
		}

		roles := texts(g.orgs[org].Spec()["roles"])
		checkRoles := func(names any, format string, about string) {
			for _, r := range texts(names) {
				if !slices.Contains(roles, r) {
					say("", "NotFound", format+" role %s, which Org %s doesn't have", about, r, org)
				}
			}
		}
		for op, names := range inOrder(dict(sp["roles"])) {
			if !g.published(org, op) {
				say("", "NotFound", "roles names %s, which no Tool, Knowledge or Memory publishes", op)
			}
			checkRoles(names, "%s names", op)
		}
		for _, w := range Withheld(sp, effectOf) {
			say("", "Withheld", "sets.%s withholds %s: it's irreversible, so list it under each agent that needs it", w[0], w[1])
		}
		for _, section := range []string{"agents", "services", "sets"} {
			for who, grant := range inOrder(dict(sp[section])) {
				if section == "agents" && !g.has("Agent", who, org) {
					say("", "NotFound", "agents.%s is not an Agent", who)
				}
				for _, op := range texts(at(grant, "tools")) {
					if !g.published(org, op) {
						say("", "NotFound", "%s.%s is granted %s, which nothing publishes", section, who, op)
					}
				}
				for _, m := range texts(at(grant, "models")) {
					if !g.has("Model", m, "") {
						say("", "NotFound", "%s.%s is granted model %s, which isn't a Model", section, who, m)
					}
				}
				for _, e := range texts(at(grant, "egress")) {
					if !g.has("EgressProfile", e, "") {
						say("", "NotFound", "%s.%s is granted egress %s, which isn't an EgressProfile", section, who, e)
					}
				}
				checkRoles(at(grant, "roles"), "%s names", section+"."+who)
			}
		}
		for op, a := range inOrder(dict(sp["approvals"])) {
			if !g.published(org, op) {
				say("", "NotFound", "approvals names %s, which nothing publishes", op)
			}
			checkRoles(at(a, "by"), "approvals of %s name", op)
		}
		for l, a := range inOrder(dict(sp["loops"])) {
			if !g.has("Loop", l, org) {
				say("", "NotFound", "loops.%s is not a Loop", l)
			}
			checkRoles(at(a, "startedBy"), "loops.%s names", l)
		}
	}
}

// checkAgents checks an Agent's rights, fallback, recovery, schedule and Evals.
func checkAgents(g *given) {
	for _, a := range g.by["Agent"] {
		org, n, s, say := a.Org(), a.Name(), a.Spec(), g.about(a)
		if !g.isOrg(org) {
			say("IdentityReady", "NotAnOrg", "namespace %s is not an Org", org)
			continue
		}
		archetype, needsTools, needsModels := text(s["archetype"]), texts(at(s, "needs", "tools")), texts(at(s, "needs", "models"))
		defaults := texts(g.orgs[org].Spec()["defaultEgress"])
		egress := texts(s["egress"])
		if len(egress) == 0 {
			egress = defaults
		}
		for _, e := range egress {
			if !g.has("EgressProfile", e, "") {
				say("RevisionReady", "NotFound", "egress %s is not an EgressProfile", e)
			}
		}
		policy := g.policies[org]
		rights := RightsOf(policy.Spec(), n, g.effectIn(org))
		if then := text(at(rights.Grant, "budget", "then")); then != "" && !slices.Contains(rights.Models, then) {
			g.about(policy)("", "NotGranted", "agents.%s: its budget's fallback model %s isn't granted", n, then)
		}
		missing := append(without(needsTools, rights.Tools), without(needsModels, rights.Models)...)
		for _, e := range without(without(texts(s["egress"]), defaults), rights.Egress) {
			missing = append(missing, "egress "+e)
		}
		if len(missing) > 0 {
			say("Granted", "NotGranted", "%s", strings.Join(missing, ", "))
		}
		for _, e := range egress {
			for _, wrong := range Outside(g.get("EgressProfile", e, ""), org) {
				say("Granted", "HostNotAllowed", "egress %s: %s", e, wrong)
			}
		}
		// With a user, a role must allow the operation. Without one, the agent could call it only with its own token, where no role is checked.
		if archetype == "service" || archetype == "session" {
			for _, op := range rights.Tools {
				if g.ops[OperationID{org, op}].ActsAs == "agent" && len(texts(at(policy.Spec(), "roles", op))) == 0 {
					say("Granted", "NoRole", "%s acts as the agent, and no role may use it, so no user can ask for it", op)
				}
			}
		}
		if len(dict(s["fallback"])) > 0 && g.lacks("fallback", org) {
			say("GatewaysReady", "NotSupported", "the model gateway's driver can't fall back to another Model")
		}
		for from, to := range inOrder(dict(s["fallback"])) {
			var apis []string
			for _, m := range []string{from, text(to)} {
				if g.has("Model", m, "") {
					apis = append(apis, g.apiOf(m))
				}
			}
			if len(apis) == 2 && apis[0] != apis[1] {
				say("GatewaysReady", "WrongModel", "%s can't fall back to %s: they're called in different formats, %s", from, text(to), strings.Join(apis, " and "))
			} else if slices.ContainsFunc(apis, func(api string) bool { return strings.HasSuffix(api, "-embeddings") }) {
				say("GatewaysReady", "WrongModel", "%s is an embedding model, which has no fallback: two models' vectors can't be compared", from)
			}
		}
		if archetype == "session" && g.lacks("suspend", org) {
			say("RevisionReady", "NotSupported", "the sandboxes' driver can't suspend, which session agents need")
		}
		// `Recoverable`: what a crash would lose is recorded, and nothing is repeated that mustn't be.
		if archetype != "service" && !g.uses("history", org) {
			say("Recoverable", "NoProvider", "the Platform uses no provider for history, to record its %ss", archetype)
		}
		if integer(at(s, "task", "attempts"), 1) > 1 {
			writes := slices.DeleteFunc(slices.Clone(needsTools), func(op string) bool { return !g.published(org, op) || g.ops[OperationID{org, op}].Effect == "read" })
			if len(writes) > 0 {
				say("Recoverable", "NotRepeatable", "attempts could repeat %s, which only a read operation allows", strings.Join(writes, ", "))
			}
			if len(egress) > 0 {
				say("Recoverable", "NotRepeatable", "attempts could repeat what it does through egress %s, which nothing here can see", strings.Join(egress, ", "))
			}
		}
		if has(s, "schedule") {
			g.unattended(say, org, needsTools, "")
		}
		for _, ev := range list(s["evals"]) {
			// One that only reports holds nothing back: its result is `Errored`.
			name, gate := text(at(ev, "name")), ""
			if blocks, _ := at(ev, "blocks").(bool); blocks {
				gate = "GatePassed"
			}
			e := g.get("Eval", name, org)
			if e == nil {
				say(gate, "NotFound", "eval %s is not an Eval of Org %s", name, org)
				continue
			}
			if judge := text(at(e.Spec(), "conversations", "models", "judge")); judge != "" && slices.Contains(needsModels, judge) {
				say(gate, "SameModel", "eval %s is judged by %s, which the agent itself uses", name, judge)
			}
			for _, u := range list(e.Spec()["users"]) {
				if role := text(at(u, "role")); has(rights.Grant, "roles") && !slices.Contains(texts(rights.Grant["roles"]), role) {
					say(gate, "UserNotAllowed", "eval %s: %s's role %s may not use the agent", name, text(at(u, "name")), role)
				}
			}
		}
	}
}

// apiOf is the format that a Model is called in.
func (g *given) apiOf(model string) string {
	return cmp.Or(text(g.get("Model", model, "").Spec()["api"]), "openai-chat")
}

// checkEvals checks an Eval's users, framework, traces and models.
func checkEvals(g *given) {
	for _, e := range g.by["Eval"] {
		org, say := e.Org(), g.about(e)
		if !g.isOrg(org) {
			say("SourceReady", "NotAnOrg", "namespace %s is not an Org", org)
			continue
		}
		for _, u := range list(e.Spec()["users"]) {
			if role := text(at(u, "role")); !slices.Contains(texts(g.orgs[org].Spec()["roles"]), role) {
				say("Granted", "NotFound", "user %s has role %s, which Org %s doesn't have", text(at(u, "name")), role, org)
			}
		}
		talk := dict(e.Spec()["conversations"])
		if len(talk) == 0 {
			continue
		}
		checkSources(say, "SourceReady", org, []any{talk["specification"]})
		driver := cmp.Or(text(talk["driver"]), "metis")
		framework := g.cat.Drivers[driver]
		if !slices.Contains(framework.Parts, "evals") {
			say("Ready", "DriverNotFound", "no eval driver named %s", driver)
		}
		if len(g.traces(org)) == 0 {
			say("Ready", "NoProvider", "the Org has no `traces`, which conversations are graded from")
		}
		if store := g.driverFor("traces", org); store != nil && len(framework.Reads) > 0 && !slices.Contains(framework.Reads, store.ReadAPI) {
			say("Ready", "NotSupported", "its driver, %s, can't read traces from %s: it reads %s", driver, text(g.traces(org)["driver"]), strings.Join(framework.Reads, ", "))
		}
		granted, speaks := texts(at(g.policies[org].Spec(), "services", "eval-runner", "models")), framework.ModelAPI // empty if there's no such driver, which is reported
		for part, m := range inOrder(dict(talk["models"])) {
			if m := text(m); !g.has("Model", m, "") {
				say("Granted", "NotFound", "%s model %s isn't a Model", part, m)
			} else if speaks != "" && g.apiOf(m) != speaks {
				say("Granted", "WrongModel", "%s model %s isn't called as %s, the only format its driver speaks", part, m, speaks)
			} else if !slices.Contains(granted, m) {
				say("Granted", "NotGranted", "the service eval-runner isn't granted model %s", m)
			}
		}
	}
}

// checkLoops checks a Loop's stages, targets, escalation, and who starts it.
func checkLoops(g *given) {
	for _, l := range g.by["Loop"] {
		org, s, say := l.Org(), l.Spec(), g.about(l)
		if !g.isOrg(org) {
			say("StateReady", "NotAnOrg", "namespace %s is not an Org", org)
			continue
		}
		if !g.uses("state", org) {
			say("StateReady", "NoProvider", "the Platform uses no provider for state, to record its runs in")
		}
		policy := g.policies[org].Spec()
		for _, st := range list(s["stages"]) {
			stage, agent := text(at(st, "name")), text(at(st, "agent"))
			a := g.get("Agent", agent, org).Spec()
			if text(a["archetype"]) != "task" || has(a, "schedule") {
				say("AgentsReady", "WrongAgent", "stage %s: %s is not a task Agent of Org %s without a schedule", stage, agent, org)
				continue
			}
			g.unattended(say, org, texts(at(a, "needs", "tools")), "stage "+stage+": ")
			for i, d := range inOrder(dict(at(a, "task", "input"))) {
				if text(at(s, "input", i, "type")) != text(at(d, "type")) {
					say("AgentsReady", "InputMissing", "stage %s: %s takes input %s, which the Loop doesn't give it", stage, agent, i)
				}
			}
		}
		runner := texts(at(policy, "services", "loop-runner", "tools"))
		for _, t := range list(s["targets"]) {
			name, op := text(at(t, "name")), text(at(t, "operation"))
			if g.ops[OperationID{org, op}] != (Operation{"agent", "read"}) {
				say("Granted", "WrongOperation", "target %s: %s isn't a read operation that acts as the agent", name, op)
			} else if !slices.Contains(runner, op) {
				say("Granted", "NotGranted", "target %s: the service loop-runner isn't granted %s", name, op)
			}
		}
		for _, r := range texts(at(s, "escalate", "to")) {
			if !slices.Contains(texts(g.orgs[org].Spec()["roles"]), r) {
				say("Granted", "NotFound", "escalates to role %s, which Org %s doesn't have", r, org)
			}
		}
		if person, _ := at(s, "trigger", "person").(bool); person && !has(dict(policy["loops"]), l.Name()) {
			say("Granted", "NoStarter", "people start it, and the AccessPolicy's loops don't say who may")
		}
	}
}

var everyCheck = []func(*given){checkOrgs, checkLimits, checkModels, checkTools, checkKnowledge, checkMemories, checkPolicies, checkAgents, checkEvals, checkLoops}

// References is everything wrong between these resources. Each must have passed the schema, which the API server sees to.
//
// The same resources in the same order give the same findings in the same order.
func References(docs []Resource, cat *catalogue.Catalogue) []Finding {
	var platform Resource
	for _, d := range docs {
		if idOf(d) == (resourceID{"Platform", "", "default"}) {
			platform = d
		}
	}
	if platform == nil {
		return []Finding{{Kind: "Platform", Name: "default", Reason: "NoPlatform", Message: "no Platform named default"}}
	}
	g := newGiven(docs, platform, cat)
	g.findings = Platform(platform, cat)
	for _, check := range everyCheck {
		check(g)
	}
	return g.findings
}
