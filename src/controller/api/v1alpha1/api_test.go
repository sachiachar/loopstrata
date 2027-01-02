package v1alpha1

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kjson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const root = "../../../.."

func kindNamed(t testing.TB, name string) Kind {
	t.Helper()
	i := slices.IndexFunc(Kinds, func(k Kind) bool { return reflect.TypeOf(k.Object).Elem().Name() == name })
	if i < 0 {
		t.Fatalf("no Go type for the kind %s", name)
	}
	return Kinds[i]
}

// resources is every example, every resource of the tests and every one in the shared cases, as JSON.
func resources(t testing.TB) map[string]json.RawMessage {
	t.Helper()
	found := map[string]json.RawMessage{}
	for _, pattern := range []string{"examples/*/*.yaml", "tests/fixtures/*.yaml", "tests/fixtures/smallest/*.yaml"} {
		files, _ := filepath.Glob(filepath.Join(root, pattern))
		if len(files) == 0 {
			t.Fatalf("nothing in %s", pattern)
		}
		for _, file := range files {
			f, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			for i, d := 0, yaml.NewYAMLOrJSONDecoder(f, 4096); ; i++ {
				var raw json.RawMessage
				if err := d.Decode(&raw); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %v", file, err)
				}
				if len(raw) > 0 && string(raw) != "null" {
					found[fmt.Sprintf("%s %d", file, i)] = raw
				}
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(root, "tests/fixtures/cases/*.json"))
	if len(files) < 100 {
		t.Fatalf("%d shared cases", len(files))
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(file) == "hashes.json" { // Agents' specs, with the hardest settings
			var hashes []struct{ Spec json.RawMessage }
			if err := json.Unmarshal(b, &hashes); err != nil {
				t.Fatal(err)
			}
			for i, h := range hashes {
				found[fmt.Sprintf("%s %d", file, i)] = fmt.Appendf(nil, `{"kind": "Agent", "apiVersion": "loopstrata.org/v1alpha1", "spec": %s}`, h.Spec)
			}
			continue
		}
		var c struct{ Resources, Put []json.RawMessage }
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for i, r := range append(c.Resources, c.Put...) {
			found[fmt.Sprintf("%s %d", file, i)] = r
		}
	}
	return found
}

// asRead is JSON as the API server gives it back: 5.0 is 5, and a whole number of more than 64 bits is the nearest double.
// engine/api_test.go asks a real one.
func asRead(t testing.TB, raw []byte) string {
	t.Helper()
	v := map[string]any{}
	if err := kjson.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(encoded(t, v), "-0,", "0,") // the same number, and Go keeps the sign only sometimes
}

func encoded(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every example goes through its Go type and comes out the same, also in the form that the checks get. Each kind has an example.
func TestAResourceGoesThroughItsTypeWithoutALoss(t *testing.T) {
	seen := map[string]bool{}
	for where, raw := range resources(t) {
		var head metav1.TypeMeta
		if err := json.Unmarshal(raw, &head); err != nil {
			t.Fatal(err)
		}
		seen[head.Kind] = true
		o := kindNamed(t, head.Kind).Object.DeepCopyObject()
		want := asRead(t, raw)
		if err := kjson.Unmarshal([]byte(want), o); err != nil {
			t.Errorf("%s: %v", where, err)
			continue
		}
		if got := asRead(t, []byte(encoded(t, o))); got != want {
			t.Errorf("%s:\n%s\nbecame\n%s", where, want, got)
		}
		// The checks get the resources this way.
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
		if err != nil {
			t.Errorf("%s: %v", where, err)
		} else if got := encoded(t, m); got != want {
			t.Errorf("%s, for the checks:\n%s\nbecame\n%s", where, want, got)
		}
		if c := o.DeepCopyObject(); !reflect.DeepEqual(c, o) {
			t.Errorf("%s: its copy differs", where)
		}
	}
	if len(seen) != len(Kinds) {
		t.Errorf("only these kinds have an example: %v", seen)
	}
}

// An empty value isn't the same as none, wherever the schema takes both.
func TestAnEmptyValueStays(t *testing.T) {
	for kind, raw := range map[string]string{
		"Org":           `{"spec":{"defaultEgress":[],"limits":{"agents":0},"roles":["a"],"use":{}}}`,
		"EgressProfile": `{"spec":{"internal":false,"rules":[{"credential":{"header":"A","prefix":"","secret":{"key":"k","name":"n"}},"https":{"hosts":["a"]}}]}}`,
		"Agent":         `{"spec":{"image":"i","needs":{"models":[],"tools":[]},"resources":{"cpu":2,"memory":4294967296},"settings":{"a":null,"b":[],"c":{}}}}`,
		"AccessPolicy":  `{"spec":{"agents":{"a":{}},"roles":{},"sets":{"s":{"tools":[]}}}}`,
		"Model":         `{"spec":{"price":{"cachedInput":0,"input":0,"output":0},"provider":"p"},"status":{"observedGeneration":1}}`,
		"Knowledge":     `{"spec":{"description":"d","sources":[{"bucket":{"credential":{"name":"n"},"prefix":"","url":"u"}}]},"status":{"documents":0}}`,
	} {
		o := kindNamed(t, kind).Object.DeepCopyObject()
		if err := kjson.Unmarshal([]byte(raw), o); err != nil {
			t.Fatal(err)
		}
		if got := asRead(t, []byte(encoded(t, o))); got != asRead(t, []byte(raw)) {
			t.Errorf("%s: %s became %s", kind, raw, got)
		}
	}
}

// A change of a resource's copy never changes the original, however deep the value is. The loops share the original in memory.
func TestACopyHasNothingOfTheOriginal(t *testing.T) {
	now := metav1.NewTime(time.Now())
	a := &Agent{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"x": "y"}, DeletionTimestamp: &now},
		Spec: AgentSpec{Settings: map[string]any{"list": []any{map[string]any{"deep": int64(1)}}}, Needs: &AgentNeeds{Models: []string{"m"}}}}
	c := a.DeepCopyObject().(*Agent)
	if !reflect.DeepEqual(a, c) {
		t.Fatalf("%v isn't %v", c, a)
	}
	c.Labels["x"], c.Spec.Needs.Models[0] = "changed", "changed"
	c.Spec.Settings["list"].([]any)[0].(map[string]any)["deep"] = int64(2)
	*c.DeletionTimestamp = metav1.Time{}
	if a.Labels["x"] != "y" || a.Spec.Needs.Models[0] != "m" || a.DeletionTimestamp.IsZero() ||
		a.Spec.Settings["list"].([]any)[0].(map[string]any)["deep"] != int64(1) {
		t.Errorf("a change of the copy changed the original: %v", a)
	}
}

// The CRDs and the types have the same fields. Both are generated, so this finds a mistake in what generates the types.
func TestTheTypesHaveTheFieldsOfTheCRDs(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(root, "crds", "*.yaml"))
	if len(files) != len(Kinds) {
		t.Errorf("%d CRDs and %d types", len(files), len(Kinds))
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var crd apiextensionsv1.CustomResourceDefinition
		if err := yaml.Unmarshal(b, &crd); err != nil {
			t.Fatal(err)
		}
		if crd.Spec.Group != GroupVersion.Group || crd.Spec.Versions[0].Name != GroupVersion.Version {
			t.Errorf("%s has another group or version", file)
		}
		of := reflect.TypeOf(kindNamed(t, crd.Spec.Names.Kind).Object).Elem()
		for _, part := range []string{"Spec", "Status"} {
			f, _ := of.FieldByName(part)
			sameFields(t, crd.Spec.Names.Kind+"."+strings.ToLower(part), crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties[strings.ToLower(part)], f.Type)
		}
	}
}

func sameFields(t *testing.T, where string, s apiextensionsv1.JSONSchemaProps, g reflect.Type) {
	if g.Kind() == reflect.Pointer {
		g = g.Elem()
	}
	kinds := map[string]reflect.Kind{"string": reflect.String, "integer": reflect.Int64, "number": reflect.Float64, "boolean": reflect.Bool, "array": reflect.Slice}
	switch {
	case s.XIntOrString:
		if g.Kind() != reflect.Interface {
			t.Errorf("%s is %v", where, g)
		}
	case s.XPreserveUnknownFields != nil:
		if g != reflect.TypeFor[map[string]any]() {
			t.Errorf("%s is %v", where, g)
		}
	case s.AdditionalProperties != nil && g.Kind() == reflect.Map:
		sameFields(t, where+".<key>", *s.AdditionalProperties.Schema, g.Elem())
	case s.Type == "array" && g.Kind() == reflect.Slice:
		sameFields(t, where+"[]", *s.Items.Schema, g.Elem())
	case s.Type == "object" && s.AdditionalProperties == nil && g.Kind() == reflect.Struct:
		fields := map[string]reflect.Type{}
		for _, f := range reflect.VisibleFields(g) {
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
				fields[name] = f.Type
			}
		}
		for name, p := range s.Properties {
			if fields[name] == nil {
				t.Errorf("%s.%s isn't in %v", where, name, g)
				continue
			}
			sameFields(t, where+"."+name, p, fields[name])
			delete(fields, name)
		}
		for name := range fields {
			t.Errorf("%s.%s is in %v, and not in the CRD", where, name, g)
		}
	default:
		if want, ok := kinds[s.Type]; !ok || g.Kind() != want || s.Type == "array" {
			t.Errorf("%s is %v, and %s in the CRD", where, g, s.Type)
		}
	}
}
