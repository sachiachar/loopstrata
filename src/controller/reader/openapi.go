package reader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"

	"loopstrata.org/controller/checks"
)

// document is what the reader needs of an OpenAPI document: the servers, the operations, and the components that they reference. The reader
// follows a reference ($ref) only inside the document, to its components.
type document struct {
	OpenAPI    string
	Info       json.RawMessage
	Servers    []server
	Paths      map[string]map[string]json.RawMessage
	Components map[string]json.RawMessage
}

type server struct {
	URL       string
	Variables map[string]variable
}

type variable struct {
	Default string
	Enum    []string
}

type operation struct {
	OperationID string
	Servers     []server
}

// These read each key by its exact name. encoding/json would also take `operationid` for `operationId`, and the last of the two wins. A gateway
// takes only the exact one. So an operation could have one name for the reader, and another at the gateway.

func (d *document) UnmarshalJSON(b []byte) error {
	return exactly(b, map[string]any{"openapi": &d.OpenAPI, "info": &d.Info, "servers": &d.Servers, "paths": &d.Paths, "components": &d.Components})
}

func (s *server) UnmarshalJSON(b []byte) error {
	return exactly(b, map[string]any{"url": &s.URL, "variables": &s.Variables})
}

func (v *variable) UnmarshalJSON(b []byte) error {
	return exactly(b, map[string]any{"default": &v.Default, "enum": &v.Enum})
}

func (o *operation) UnmarshalJSON(b []byte) error {
	return exactly(b, map[string]any{"operationId": &o.OperationID, "servers": &o.Servers})
}

// exactly reads the keys of a JSON object that are named here, and no others.
func exactly(b []byte, into map[string]any) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	for key, to := range into {
		if raw, ok := all[key]; ok {
			if err := json.Unmarshal(raw, to); err != nil {
				return err
			}
		}
	}
	return nil
}

// methods are the fields of a path item that are operations.
var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// mostServers is the most addresses of servers that one document may have. Each is looked up, within the reader's 10 seconds.
const mostServers = 64

// mostCopy is the most bytes that the trimmed copy may have: 960 KiB. A ConfigMap holds 1 MiB at most, with its names and labels. 64 KiB is
// left for those.
const mostCopy = 1<<20 - 64<<10

// errTooMany is a document with more than mostServers addresses of servers, with each value of their variables.
var errTooMany = errors.New("too many servers")

// spec is a document as parse read it.
type spec struct {
	version, title, release string // release is info.version
	servers                 []server
	items                   []item // sorted by path
	components              map[string]json.RawMessage
	pathRef                 bool // a path item is a $ref
}

type item struct {
	path       string
	servers    []server
	parameters json.RawMessage
	ops        []op
}

type op struct {
	method, id string
	servers    []server
	raw        json.RawMessage
}

// has says whether an operation of the document has this id.
func (s *spec) has(id string) bool {
	for _, it := range s.items {
		if slices.ContainsFunc(it.ops, func(o op) bool { return o.id == id }) {
			return true
		}
	}
	return false
}

// parse reads an OpenAPI document of version 3, in JSON or YAML. It gives what it read, and the address of each server that the document names,
// relative to `at`, with every value that a variable may take. It stops when ctx ends: an Org's document mustn't keep one of the reader's slots.
//
// A server whose address can't be read, or names a variable that the server doesn't define, is a refusal of the server's name, and not a
// document that couldn't be read: the document was read, and reading it again changes nothing.
func parse(ctx context.Context, b []byte, at *url.URL) (*spec, []string, error) {
	asJSON, err := yaml.YAMLToJSON(b) // JSON is YAML too
	if err != nil {
		return nil, nil, err
	}
	return parseJSON(ctx, asJSON, at)
}

// parseJSON is parse for what is JSON already. It leaves each number as it is.
func parseJSON(ctx context.Context, asJSON []byte, at *url.URL) (*spec, []string, error) {
	var d document
	if err := json.Unmarshal(asJSON, &d); err != nil {
		return nil, nil, err
	}
	if !strings.HasPrefix(d.OpenAPI, "3.") {
		return nil, nil, errors.New("not OpenAPI 3")
	}
	s := &spec{version: d.OpenAPI, servers: d.Servers, components: d.Components}
	if v, err := decode(d.Info); err == nil {
		info, _ := v.(map[string]any)
		s.title, s.release = asText(info["title"]), asText(info["version"])
	}
	all := d.Servers
	for _, path := range sortedKeys(d.Paths) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		raw := d.Paths[path]
		if _, ok := raw["$ref"]; ok {
			s.pathRef = true
		}
		it := item{path: path, parameters: raw["parameters"]}
		if r, ok := raw["servers"]; ok {
			if err := json.Unmarshal(r, &it.servers); err != nil {
				return nil, nil, err
			}
		}
		all = append(all, it.servers...)
		for _, m := range methods {
			r, ok := raw[m]
			if !ok {
				continue
			}
			var o operation
			if err := json.Unmarshal(r, &o); err != nil {
				return nil, nil, err
			}
			it.ops = append(it.ops, op{method: m, id: o.OperationID, servers: o.Servers, raw: r})
			all = append(all, o.Servers...)
		}
		s.items = append(s.items, it)
	}
	seen := map[string]bool{}
	var servers []string
	for _, sv := range all {
		addresses, err := sv.addresses(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, address := range addresses {
			if address, err = resolve(at, address); err != nil {
				return nil, nil, err
			}
			if !seen[address] {
				seen[address] = true
				servers = append(servers, address)
			}
		}
		if len(servers) > mostServers {
			return nil, nil, errTooMany
		}
	}
	return s, servers, nil
}

// asText is a string, or a number as text: YAML reads `version: 2` as a number.
func asText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

// resolve is a server's address, relative to the document's. It takes no query or fragment from there: the document's address can have a token in
// its query, and the copy is kept.
func resolve(at *url.URL, address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || strings.ContainsAny(address, "{}") {
		return "", refusal{which: "server", why: "name"}
	}
	base := *at
	base.RawQuery, base.ForceQuery, base.Fragment, base.RawFragment = "", false, "", ""
	return base.ResolveReference(u).String(), nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// addresses is a server's address with each value of its variables: the default and those of `enum`. The first has the defaults only. It stops
// as soon as there are more than mostServers, before it makes them.
func (s server) addresses(ctx context.Context) ([]string, error) {
	out := []string{s.URL}
	for _, name := range sortedKeys(s.Variables) {
		v := s.Variables[name]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(v.Enum) > mostServers {
			return nil, errTooMany
		}
		values := append([]string{v.Default}, v.Enum...)
		var next []string
		seen := map[string]bool{}
		for _, address := range out {
			for _, value := range values {
				if with := strings.ReplaceAll(address, "{"+name+"}", value); !seen[with] {
					if len(next) == mostServers {
						return nil, errTooMany
					}
					seen[with] = true
					next = append(next, with)
				}
			}
		}
		out = next
	}
	return out, nil
}

// trimmed is the copy of a document that the reader gives back. The reader wrote it again: it isn't the bytes that it read.
type trimmed struct {
	document []byte
	hash     string // sha256 of document, in hex
	server   string
}

// unsafeDocument is a refusal of the document itself: no gateway can serve it safely. It names only an operation that the Tool named, and a
// header of the list below or x-forwarded-*.
func unsafeDocument(why, operation, header string) refusal {
	return refusal{which: "document", why: why, operation: operation, header: header}
}

// forbidden are the header parameters that a model may not set: they say who calls or where the call goes, or they are for one hop only. They
// are compared in lower case. Each header that starts with x-forwarded- is forbidden too.
var forbidden = []string{
	"authorization", "cookie", "host", "forwarded",
	"connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade",
}

// forwarded is the name that a refusal gives each header that starts with x-forwarded-. A refusal never repeats a name of the document's.
const forwarded = "x-forwarded-*"

// forbiddenHeader is the name of the list that a header of this name matches, or "" if a model may set it.
func forbiddenHeader(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case slices.Contains(forbidden, n):
		return n
	case strings.HasPrefix(n, "x-forwarded-"):
		return forwarded
	}
	return ""
}

// trim makes the copy of a document with only the operations `found`, which is sorted: their path's parameters, one server, and the components
// that they reference. It refuses what no gateway can serve safely, in this order: a path item that's a $ref, an operation id that two
// operations have, more than one server, a $ref out of the document's components or to nothing, a header that a model may not set, and a copy
// too large for a ConfigMap. The same document gives the same bytes.
func trim(ctx context.Context, s *spec, at *url.URL, found []string) (trimmed, error) {
	none := trimmed{}
	if s.pathRef { // it could hide an operation, which then isn't checked
		return none, unsafeDocument("path", "", "")
	}
	type use struct {
		it *item
		op op
	}
	var uses []use
	count := map[string]int{}
	for i := range s.items {
		for _, o := range s.items[i].ops {
			if slices.Contains(found, o.id) {
				uses = append(uses, use{&s.items[i], o})
				count[o.id]++
			}
		}
	}
	for _, id := range found {
		if count[id] > 1 {
			return none, unsafeDocument("duplicate", id, "")
		}
	}

	// The one server. An operation has its own servers, or else its path's, or else the document's, or else "/". Each value of a variable counts
	// for the host, and the defaults for the address.
	origins, defaults := map[string]bool{}, map[string]bool{}
	applies := func(servers []server) error {
		if len(servers) == 0 {
			servers = []server{{URL: "/"}}
		}
		for _, sv := range servers {
			addresses, err := sv.addresses(ctx)
			if err != nil {
				return err
			}
			for i, address := range addresses {
				address, err := resolve(at, address)
				if err != nil {
					return err
				}
				u, err := url.Parse(address)
				if err != nil {
					return refusal{which: "server", why: "name"}
				}
				origins[strings.ToLower(u.Scheme+"://"+u.Host)] = true
				if i == 0 {
					defaults[address] = true
				}
			}
		}
		return nil
	}
	for _, u := range uses {
		if err := applies(firstOf(u.op.servers, u.it.servers, s.servers)); err != nil {
			return none, err
		}
	}
	if len(uses) == 0 {
		if err := applies(s.servers); err != nil {
			return none, err
		}
	}
	if len(origins) > 1 || len(defaults) > 1 {
		return none, unsafeDocument("hosts", "", "")
	}
	var server string
	for d := range defaults {
		server = d
	}

	// The paths, with only the operations found.
	c := copier{ctx: ctx, s: s, components: map[string]map[string]any{}, done: map[key]bool{}, fine: map[key]bool{}, ends: map[string]any{}}
	paths := map[string]map[string]any{}
	for _, u := range uses {
		p := paths[u.it.path]
		if p == nil {
			p = map[string]any{}
			if len(u.it.parameters) > 0 {
				v, err := decode(u.it.parameters)
				if err != nil {
					return none, err
				}
				if err := c.follow(v, u.op.id); err != nil {
					return none, err
				}
				p["parameters"] = v
			}
			paths[u.it.path] = p
		}
		v, err := decode(u.op.raw)
		if err != nil {
			return none, err
		}
		if m, ok := v.(map[string]any); ok {
			// The gateway sets the server and the credential itself, and calls back nobody.
			delete(m, "servers")
			delete(m, "security")
			delete(m, "callbacks")
		}
		if err := c.follow(v, u.op.id); err != nil {
			return none, err
		}
		p[u.op.method] = v
	}

	// The headers that a model may not set, also through a $ref, and also beside one.
	for _, u := range uses {
		p := paths[u.it.path]
		o, _ := p[u.op.method].(map[string]any)
		for _, from := range []any{p["parameters"], o["parameters"]} {
			if from == nil {
				continue
			}
			list, ok := from.([]any)
			if !ok { // such as a $ref to a list, which OpenAPI doesn't have
				return none, unsafeDocument("ref", u.op.id, "")
			}
			for _, param := range list {
				if err := c.parameter(param, u.op.id); err != nil {
					return none, err
				}
			}
		}
	}

	out := map[string]any{
		"openapi": s.version,
		"info":    map[string]any{"title": s.title, "version": s.release},
		"servers": []any{map[string]any{"url": server}},
		"paths":   paths,
	}
	if len(c.components) > 0 {
		out["components"] = c.components
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(out); err != nil { // a map's keys are written in order: the same document gives the same bytes
		return none, err
	}
	document := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	if len(document) > mostCopy {
		return none, unsafeDocument("size", "", "")
	}
	sum := sha256.Sum256(document)
	return trimmed{document: document, hash: hex.EncodeToString(sum[:]), server: server}, nil
}

// recheck says whether a trimmed copy is one that trim makes for these operations, with this server. The controller asks it of each copy that
// the reader gives, because the reader opens what an Org's team wrote: if somebody takes it over, it can answer anything. trim of a copy is the
// copy itself. So the same rules are applied again, and must give the same bytes: what trim would refuse, change or leave out isn't a copy.
//
// It can't say that the document at the Org's address has these operations so: only the reader saw that. And it checks the server by its name
// only, as CI does.
func recheck(ctx context.Context, document []byte, server, org string, found []string) bool {
	at, err := url.Parse(server)
	if err != nil || len(document) > mostCopy || checks.AddressError(server, org) != "" {
		return false
	}
	s, _, err := parseJSON(ctx, document, at)
	if err != nil {
		return false
	}
	for _, id := range found {
		if !s.has(id) {
			return false
		}
	}
	again, err := trim(ctx, s, at, found)
	return err == nil && again.server == server && bytes.Equal(again.document, document)
}

// firstOf is the first list that has a server.
func firstOf(lists ...[]server) []server {
	for _, l := range lists {
		if len(l) > 0 {
			return l
		}
	}
	return nil
}

// decode reads JSON, and keeps each number as the JSON has it. YAMLToJSON, in parse, wrote the numbers again already: 1.50 is 1.5 there.
func decode(raw json.RawMessage) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

// key is a component: its section, such as schemas, and its name.
type key struct{ section, name string }

// copier copies the components that the copy references, and each that those reference.
type copier struct {
	ctx        context.Context
	s          *spec
	sections   map[string]map[string]json.RawMessage // what's read of the document's components
	components map[string]map[string]any             // what's copied
	done       map[key]bool
	next       []any          // components copied, whose own references aren't followed yet
	fine       map[key]bool   // parameters that parameter found nothing wrong with, to their end
	ends       map[string]any // where target found that a $ref leads
}

// follow copies each component that v references, each that those reference, and so on. It refuses a $ref out of the document's components, or
// to nothing. `operation` is where v is, for the refusal.
func (c *copier) follow(v any, operation string) error {
	if err := c.walk(v, operation); err != nil {
		return err
	}
	for len(c.next) > 0 { // a list, not a recursion: a long chain of references mustn't make a deep stack
		v := c.next[0]
		c.next = c.next[1:]
		if err := c.walk(v, operation); err != nil {
			return err
		}
	}
	return nil
}

// walk checks and copies each reference in v, but not in the components that it copies: those go to c.next.
func (c *copier) walk(v any, operation string) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	switch v := v.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			if _, err := c.target(ref, operation); err != nil {
				return err
			}
		}
		// A discriminator's mapping is references too: the name of a schema, or a $ref.
		if d, ok := v["discriminator"].(map[string]any); ok {
			mapping, _ := d["mapping"].(map[string]any)
			for _, k := range sortedKeys(mapping) {
				to, ok := mapping[k].(string)
				if !ok {
					continue
				}
				if _, there := c.entry("schemas", to); there {
					c.copy(key{"schemas", to})
				} else if _, err := c.target(to, operation); err != nil {
					return err
				}
			}
		}
		for _, k := range sortedKeys(v) {
			if err := c.walk(v[k], operation); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range v {
			if err := c.walk(e, operation); err != nil {
				return err
			}
		}
	}
	return nil
}

// target is what a $ref leads to, at the end of the JSON pointer and after each $ref that it leads to in turn. It copies each component on the
// way. A $ref out of the document's components, to a part that isn't there, or in a loop, leads to nothing: that's a refusal.
// Many can lead to one long chain, so it follows each once.
func (c *copier) target(ref, operation string) (any, error) {
	nothing := unsafeDocument("ref", operation, "")
	seen := map[string]bool{}
	end := func(v any) (any, error) {
		for r := range seen {
			c.ends[r] = v
		}
		return v, nil
	}
	for {
		if err := c.ctx.Err(); err != nil {
			return nil, err
		}
		if v, known := c.ends[ref]; known {
			return end(v)
		}
		if seen[ref] {
			return nil, nothing
		}
		seen[ref] = true
		k, deeper, ok := component(ref)
		if !ok {
			return nil, nothing
		}
		v, ok := c.copy(k)
		if !ok {
			return nil, nothing
		}
		for _, part := range deeper {
			switch n := v.(type) {
			case map[string]any:
				if v, ok = n[part]; !ok {
					return nil, nothing
				}
			case []any:
				i, err := strconv.Atoi(part)
				if err != nil || i < 0 || i >= len(n) || strconv.Itoa(i) != part {
					return nil, nothing
				}
				v = n[i]
			default:
				return nil, nothing
			}
		}
		m, _ := v.(map[string]any)
		next, more := m["$ref"].(string)
		if !more {
			return end(v)
		}
		ref = next
	}
}

// copy copies a component, if the document has it, and gives the copy. Its own references go to c.next.
func (c *copier) copy(k key) (any, bool) {
	if c.done[k] {
		v, ok := c.components[k.section][k.name]
		return v, ok
	}
	c.done[k] = true
	raw, ok := c.entry(k.section, k.name)
	if !ok {
		return nil, false
	}
	v, err := decode(raw)
	if err != nil {
		return nil, false
	}
	if c.components[k.section] == nil {
		c.components[k.section] = map[string]any{}
	}
	c.components[k.section][k.name] = v
	c.next = append(c.next, v)
	return v, true
}

// entry is one of the document's components.
func (c *copier) entry(section, name string) (json.RawMessage, bool) {
	if c.sections == nil {
		c.sections = map[string]map[string]json.RawMessage{}
	}
	entries, ok := c.sections[section]
	if !ok {
		raw, there := c.s.components[section]
		if !there || json.Unmarshal(raw, &entries) != nil {
			entries = nil
		}
		c.sections[section] = entries
	}
	raw, ok := entries[name]
	return raw, ok
}

// parameter refuses a parameter that's a header a model may not set. It checks the parameter as it's written and each that it references in turn,
// with the keys beside each $ref: OpenAPI says to ignore those, but a gateway might not. Where a parameter goes, a $ref must be to a parameter of
// the components, such as #/components/parameters/Page, and to no part of one: then each parameter that a gateway can reach is checked here.
// follow copied them all already.
func (c *copier) parameter(p any, operation string) error {
	m, _ := p.(map[string]any)
	seen := map[key]bool{}
	for m != nil {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		in, _ := m["in"].(string)
		name, _ := m["name"].(string)
		if strings.EqualFold(strings.TrimSpace(in), "header") {
			if h := forbiddenHeader(name); h != "" {
				return unsafeDocument("header", operation, h)
			}
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			break
		}
		k, deeper, ok := component(ref)
		if !ok || k.section != "parameters" || len(deeper) > 0 || seen[k] {
			return unsafeDocument("ref", operation, "")
		}
		if c.fine[k] {
			break
		}
		seen[k] = true
		v, ok := c.copy(k)
		if !ok {
			return unsafeDocument("ref", operation, "")
		}
		m, _ = v.(map[string]any)
	}
	for k := range seen { // many parameters can lead to one long chain: it's followed once
		c.fine[k] = true
	}
	return nil
}

// component reads a $ref to the document's components, such as #/components/schemas/Order/properties/id: the component, and the parts of the
// JSON pointer deeper in it. The whole component is copied.
func component(ref string) (k key, deeper []string, ok bool) {
	rest, local := strings.CutPrefix(ref, "#/components/")
	if !local {
		return key{}, nil, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return key{}, nil, false
	}
	for i := range parts {
		parts[i] = pointer(parts[i])
	}
	k = key{parts[0], parts[1]}
	return k, parts[2:], k.section != "" && k.name != ""
}

// pointer is a part of a JSON pointer in a URI's fragment, as it's meant.
func pointer(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		s = u
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
}
