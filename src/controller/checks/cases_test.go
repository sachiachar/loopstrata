package checks

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"loopstrata.org/controller/catalogue"
)

// The cases that the checks in Python share with these: docs/CONTROLLER.md#one-set-of-rules-in-two-languages.
const casesFolder = "../../../tests/fixtures/cases"

// sharedCase is what a case changes in base.json, and what must be found then.
type sharedCase struct {
	Name           string            `json:"name"`
	Put            []map[string]any  `json:"put"`
	Remove         []map[string]any  `json:"remove"` // kind, namespace and name
	WithoutFeature map[string]string `json:"withoutFeature,omitempty"`
	Findings       []Finding         `json:"findings"`
}

func readCase(t testing.TB, file string, into any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(casesFolder, file))
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}

// sharedBase is base.json: the resources that every case changes, and the drivers that only tests have (test_model.py says why).
type sharedBase struct {
	Resources []Resource                  `json:"resources"`
	Drivers   map[string]catalogue.Driver `json:"drivers"`
}

func readBase(t testing.TB) []Resource {
	t.Helper()
	var base sharedBase
	readCase(t, "base.json", &base)
	return base.Resources
}

// drivers is the catalogue with the drivers that only tests have.
func drivers(t testing.TB) *catalogue.Catalogue {
	t.Helper()
	var base sharedBase
	readCase(t, "base.json", &base)
	cat := *catalogue.Drivers()
	cat.Drivers = maps.Clone(cat.Drivers)
	for name, d := range base.Drivers {
		if _, there := cat.Drivers[name]; there {
			t.Fatalf("base.json: %s is a driver of the program", name)
		}
		cat.Drivers[name] = d
	}
	return &cat
}

// in is the resources that a case has.
func (c sharedCase) in(base []Resource) []Resource {
	docs := slices.Clone(base)
	for _, d := range c.Put {
		if i := slices.IndexFunc(docs, func(o Resource) bool { return idOf(o) == idOf(d) }); i >= 0 {
			docs[i] = d
		} else {
			docs = append(docs, d)
		}
	}
	return slices.DeleteFunc(docs, func(d Resource) bool {
		return slices.ContainsFunc(c.Remove, func(r map[string]any) bool {
			return idOf(d) == resourceID{text(r["kind"]), text(r["namespace"]), text(r["name"])}
		})
	})
}

func (c sharedCase) catalogue(t testing.TB) *catalogue.Catalogue {
	t.Helper()
	cat := drivers(t)
	if c.WithoutFeature != nil {
		var err error
		if cat, err = cat.Without(c.WithoutFeature["driver"], c.WithoutFeature["feature"]); err != nil {
			t.Fatal(err)
		}
	}
	return cat
}

// compared is findings as the two languages compare them: in any order, and without the words of a schema library.
func compared(t testing.TB, found []Finding) []string {
	var out []string
	for _, f := range found {
		if f.Reason == "ConfigInvalid" {
			f.Message = ""
		}
		out = append(out, encode(t, f))
	}
	slices.Sort(out)
	return out
}

// A driver that has org-issuers, as agentgateway does, can serve Orgs of any issuer. So with it, nothing else is said of them.
//
// Rule: docs/DRIVERS.md#an-issuer-for-each-org
func TestWhatTakesEveryOrgsIssuerCanBeShared(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(casesFolder, "*.json"))
	base, tried := readBase(t), 0
	refused := func(f Finding) bool { return f.Reason == "TokensNotAccepted" }
	for _, file := range files {
		file = filepath.Base(file)
		if file == "base.json" || file == "hashes.json" {
			continue
		}
		var c sharedCase
		if readCase(t, file, &c); !slices.ContainsFunc(c.Findings, refused) {
			continue
		}
		tried++
		cat := *drivers(t)
		for name, d := range cat.Drivers {
			if slices.ContainsFunc(d.Parts, func(p string) bool { return slices.Contains([]string{"models", "tools", "code"}, p) }) {
				d.Features = append(slices.Clone(d.Features), "org-issuers")
				cat.Drivers[name] = d
			}
		}
		want := compared(t, slices.DeleteFunc(c.Findings, refused))
		if got := compared(t, References(c.in(base), &cat)); !slices.Equal(got, want) {
			t.Errorf("%s\ngives: %s\nnot:   %s", c.Name, strings.Join(got, "\n       "), strings.Join(want, "\n       "))
		}
	}
	if tried < 6 {
		t.Errorf("only %d cases", tried)
	}
}

// No driver has org-projects yet. With one that has it, Orgs can share a trace store.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestATraceStoreThatKeepsOrgsApartCanBeShared(t *testing.T) {
	var c sharedCase
	readCase(t, "orgs-dont-share-a-langfuse.json", &c)
	cat := *drivers(t)
	store := cat.Drivers["langfuse"]
	store.Features = append(slices.Clone(store.Features), "org-projects")
	cat.Drivers["langfuse"] = store
	if found := References(c.in(readBase(t)), &cat); len(found) > 0 || len(c.Findings) == 0 {
		t.Errorf("%+v", found)
	}
}

// For each shared case, the checks in Go find the same as those in Python. The order of the resources makes no difference, and the check
// changes none of them.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
func TestSharedCases(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(casesFolder, "*.json"))
	if err != nil || len(files) < 100 {
		t.Fatalf("%d cases, %v", len(files), err)
	}
	base := readBase(t)
	for _, file := range files {
		file = filepath.Base(file)
		if file == "base.json" || file == "hashes.json" {
			continue
		}
		t.Run(strings.TrimSuffix(file, ".json"), func(t *testing.T) {
			var c sharedCase
			readCase(t, file, &c)
			docs := c.in(base)
			before := encode(t, docs)
			found := References(docs, c.catalogue(t))
			if got, want := compared(t, found), compared(t, c.Findings); !slices.Equal(got, want) {
				t.Errorf("%s\ngives: %s\nnot:   %s", c.Name, strings.Join(got, "\n       "), strings.Join(want, "\n       "))
			}
			for _, f := range found {
				if f.Condition != "" && !slices.Contains(catalogue.TheModel().Conditions[f.Kind], f.Condition) {
					t.Errorf("%s isn't a condition of %s", f.Condition, f.Kind)
				}
			}
			if encode(t, docs) != before {
				t.Error("the check changed the resources, which loops share")
			}
			if !slices.Equal(found, References(docs, c.catalogue(t))) {
				t.Error("the second time, the findings are in another order")
			}
			// A cache lists the resources in no fixed order.
			slices.Reverse(docs)
			if got, want := compared(t, References(docs, c.catalogue(t))), compared(t, found); !slices.Equal(got, want) {
				t.Errorf("in the other order, the resources give other findings: %s", strings.Join(got, "\n"))
			}
		})
	}
}

var (
	changes = flag.Int("changes", 300, "how many changed sets of resources to compare with the checks in Python")
	seed    = flag.Uint64("seed", 5, "another seed makes other changes")
)

// node is an object or a list somewhere in the resources, with the field it's in.
type node struct {
	kind, field string
	value       any
}

// nodesIn finds the objects and lists in a value, itself too.
func nodesIn(kind, field string, v any) []node {
	var out []node
	switch v := v.(type) {
	case map[string]any:
		out = append(out, node{kind, field, v})
		for n, x := range inOrder(v) {
			out = append(out, nodesIn(kind, n, x)...)
		}
	case []any:
		out = append(out, node{kind, field, v})
		for _, x := range v {
			out = append(out, nodesIn(kind, field+"[]", x)...)
		}
	}
	return out
}

// changer makes changed resources from what's in the shared cases: each has something that a check refuses.
type changer struct {
	r     *rand.Rand
	base  []Resource
	cases []sharedCase
	parts map[string][]any // by kind and field: what stands there somewhere
	words []string         // names that one resource may use for another
}

func newChanger(t *testing.T, r *rand.Rand) *changer {
	c := &changer{r: r, base: readBase(t), parts: map[string][]any{}}
	all := slices.Clone(c.base)
	files, _ := filepath.Glob(filepath.Join(casesFolder, "*.json"))
	for _, file := range files {
		if name := filepath.Base(file); name != "base.json" && name != "hashes.json" {
			var s sharedCase
			readCase(t, name, &s)
			c.cases = append(c.cases, s)
			for _, d := range s.Put {
				all = append(all, d)
			}
		}
	}
	words := map[string]bool{"nothing": true}
	seen := map[string]bool{}
	for _, d := range all {
		words[d.Name()] = true
		for _, n := range nodesIn(d.Kind(), "spec", d["spec"]) {
			switch v := n.value.(type) {
			case map[string]any:
				for f, x := range inOrder(v) {
					if id := n.kind + " " + n.field + " " + f + encode(t, x); !seen[id] {
						seen[id] = true
						c.parts[n.kind+" "+f] = append(c.parts[n.kind+" "+f], x)
					}
				}
			case []any:
				for _, s := range texts(v) {
					words[s] = len(s) < 64
				}
			}
		}
	}
	for op := range Operations(c.base) {
		words[op.Name] = true
	}
	c.words = slices.Sorted(maps.Keys(words))
	return c
}

func copied(t *testing.T, v any) any { return decode(t, encode(t, v)) }

// change changes one thing in a resource, which may not fit the schema any more.
func (c *changer) change(t *testing.T, d Resource) {
	nodes := nodesIn(d.Kind(), "spec", d["spec"])
	n := nodes[c.r.IntN(len(nodes))]
	switch v := n.value.(type) {
	case []any:
		if len(v) == 0 {
			return
		}
		i := c.r.IntN(len(v))
		if _, isText := v[i].(string); isText {
			v[i] = pick(c.r, c.words...)
		} else {
			v[i] = copied(t, v[c.r.IntN(len(v))])
		}
	case map[string]any:
		names := slices.Sorted(maps.Keys(v))
		if len(names) == 0 || c.r.IntN(4) == 0 {
			// A field that an object of this kind has in this place somewhere else.
			others := c.parts[n.kind+" "+n.field]
			if n.field == "spec" {
				others = nil
				for _, o := range c.base {
					if o.Kind() == n.kind {
						others = append(others, o.Spec())
					}
				}
			}
			if len(others) > 0 {
				from := dict(pick(c.r, others...))
				if fields := slices.Sorted(maps.Keys(from)); len(fields) > 0 {
					f := pick(c.r, fields...)
					v[f] = copied(t, from[f])
				}
			}
			return
		}
		name := pick(c.r, names...)
		switch c.r.IntN(6) {
		case 0:
			delete(v, name)
		case 1:
			old := v[name] // as an agent or an operation that a policy names
			delete(v, name)
			v[pick(c.r, c.words...)] = old
		case 2:
			if _, isText := v[name].(string); isText {
				v[name] = any(pick(c.r, c.words...))
				if c.r.IntN(5) == 0 {
					v[name] = json.Number("5") // only a driver's settings may have another type than the kind's schema says
				}
			} else if _, _, err := number(v[name]); err == nil {
				v[name] = json.Number(pick(c.r, "0", "1", "2", "3.0", "999", "1001", "1e12", "0.5"))
			}
		default:
			if values := c.parts[n.kind+" "+name]; len(values) > 0 { // none under a name that a change before this one gave
				v[name] = copied(t, pick(c.r, values...))
			}
		}
	}
}

// next is none, one or two of the shared cases with a few more things changed.
func (c *changer) next(t *testing.T) sharedCase {
	out := sharedCase{Remove: []map[string]any{}}
	put := map[resourceID]Resource{}
	add := func(d Resource) { put[idOf(d)] = d }
	one := func() Resource {
		d := pick(c.r, c.base...)
		if now, there := put[idOf(d)]; there {
			return now
		}
		return copied(t, map[string]any(d)).(map[string]any)
	}
	gone := func(d Resource) {
		id := idOf(d)
		delete(put, id)
		r := map[string]any{"kind": id.kind, "namespace": nil, "name": id.name}
		if id.org != "" {
			r["namespace"] = id.org
		}
		out.Remove = append(out.Remove, r)
	}
	for range c.r.IntN(3) {
		from := pick(c.r, c.cases...)
		for _, d := range from.Put {
			add(copied(t, d).(map[string]any))
		}
		out.Remove = append(out.Remove, from.Remove...)
		if from.WithoutFeature != nil {
			out.WithoutFeature = from.WithoutFeature
		}
	}
	for range 1 + c.r.IntN(4) {
		d := one()
		meta := dict(d["metadata"])
		switch c.r.IntN(12) {
		case 0:
			gone(d)
		case 1:
			gone(d)
			meta["name"] = pick(c.r, c.words...)
			add(d)
		case 2, 3:
			// To another Org, one that isn't there, or an Org's copy.
			if d.Org() != "" {
				if c.r.IntN(2) == 0 {
					gone(d)
				}
				meta["namespace"] = pick(c.r, "acme", "globex", "nowhere")
				add(d)
			}
			if c.r.IntN(2) == 0 {
				for _, o := range c.base {
					if o.Kind() == "Org" {
						second := Resource(copied(t, map[string]any(o)).(map[string]any))
						dict(second["metadata"])["name"] = "globex"
						c.change(t, second)
						add(second)
					}
				}
			}
		case 4:
			// All Agents have their time, as on an API server.
			for _, a := range c.base {
				if a.Kind() == "Agent" {
					a := Resource(copied(t, map[string]any(a)).(map[string]any))
					dict(a["metadata"])["creationTimestamp"] = pick(c.r, "2026-12-01T10:00:00Z", "2026-12-01T10:00:01Z", "2026-11-30T23:00:00Z")
					add(a)
				}
			}
			for _, o := range c.base {
				if o.Kind() == "Org" {
					o := Resource(copied(t, map[string]any(o)).(map[string]any))
					limits, _ := o.Spec()["limits"].(map[string]any)
					if limits != nil {
						limits["agents"] = json.Number(pick(c.r, "0", "1", "2", "3.0", "5"))
					}
					add(o)
				}
			}
		default:
			c.change(t, d)
			add(d)
		}
	}
	// What's put stays, also where something of that name was removed before.
	out.Remove = slices.DeleteFunc(out.Remove, func(r map[string]any) bool {
		_, there := put[resourceID{text(r["kind"]), text(r["namespace"]), text(r["name"])}]
		return there
	})
	for _, id := range slices.SortedFunc(maps.Keys(put), func(a, b resourceID) int {
		return cmp.Compare(fmt.Sprint(a), fmt.Sprint(b))
	}) {
		out.Put = append(out.Put, put[id])
	}
	if out.WithoutFeature == nil && c.r.IntN(4) == 0 {
		drivers := catalogue.Drivers().Drivers
		name := pick(c.r, slices.Sorted(maps.Keys(drivers))...)
		if features := drivers[name].Features; len(features) > 0 {
			out.WithoutFeature = map[string]string{"driver": name, "feature": pick(c.r, features...)}
		}
	}
	return out
}

type answerOfPython struct {
	Refused  bool
	Error    string
	Put      json.RawMessage
	Findings []Finding
}

// The shared cases have one mistake each. These sets of resources have several, made at random, and Go finds the same in them as Python.
//
// After a change to a check, run more of them:
//
//	go test -count=1 ./checks -run ReferencesAsPython -changes 5000 -seed 1
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
func TestReferencesAsPython(t *testing.T) {
	c := newChanger(t, rand.New(rand.NewPCG(*seed, 5)))
	reasons, compares, findings, differ := map[string]int{}, 0, 0, 0
	for done := 0; done < *changes; {
		var questions []question
		var asked []sharedCase
		for range min(500, *changes-done) {
			made := c.next(t)
			if len(made.Put) == 0 {
				made.Put = []map[string]any{}
			}
			asked = append(asked, made)
			questions = append(questions, question{"references", []string{encode(t, made)}})
		}
		done += len(asked)
		for i, raw := range askPython(t, questions) {
			said := as[answerOfPython](t, raw)
			if said.Refused {
				continue
			}
			if said.Error != "" || said.Put == nil {
				t.Errorf("%s\nPython raises an error: %s", encode(t, asked[i]), said.Error)
				continue
			}
			asked[i].Put = nil
			for _, d := range list(decode(t, string(said.Put))) { // with their defaults
				asked[i].Put = append(asked[i].Put, dict(d))
			}
			got, want := compared(t, References(asked[i].in(c.base), asked[i].catalogue(t))), compared(t, said.Findings)
			compares++
			findings += len(want)
			for _, f := range said.Findings {
				reasons[f.Reason]++
			}
			if !slices.Equal(got, want) {
				if differ++; differ <= 5 {
					t.Errorf("%s\nonly here:      %s\nonly in Python: %s", encode(t, asked[i]), strings.Join(without(got, want), "\n"), strings.Join(without(want, got), "\n"))
				}
			}
		}
	}
	t.Logf("%d of %d changes pass the schema, with %d findings: %v", compares, *changes, findings, reasons)
	if differ > 0 {
		t.Errorf("%d differ", differ)
	}
	if compares < *changes/4 || len(reasons) < 15 {
		t.Errorf("only %d of %d changes pass the schema, with %d reasons: this tests too little", compares, *changes, len(reasons))
	}
}
