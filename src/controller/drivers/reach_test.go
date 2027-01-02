package drivers

import "testing"

// An agent loses something if a host, a port or a credential that it has isn't in the new list. More hosts, or the same ones in another
// order, take nothing away.
func TestLoses(t *testing.T) {
	key := func(name string) []Added {
		return []Added{{Header: "X-Key", Prefix: "Key ", Secret: &SecretKey{"acme", name, "value"}}}
	}
	have := []Reach{{Hosts: []string{"a.example.net", "b.example.net"}, Add: key("one")}, {Hosts: []string{"files.acme.svc"}, Plain: true}, {Hosts: []string{"*.example.org"}, Ports: []int{443, 8443}}}
	same := []Reach{{Hosts: []string{"*.example.org"}, Ports: []int{8443}}, {Hosts: []string{"files.acme.svc.cluster.local", "files.acme.svc"}, Plain: true, Ports: []int{80}},
		{Hosts: []string{"B.example.net"}, Add: key("one")}, {Hosts: []string{"a.example.net"}, Ports: []int{443}, Add: key("one")}, {Hosts: []string{"*.example.org"}}}
	for what, c := range map[string]struct {
		want  []Reach
		loses bool
	}{
		"the same in another order":            {same, false},
		"one more host":                        {append([]Reach{{Hosts: []string{"new.example.net"}}}, same...), false},
		"a host of the wildcard, the same":     {append([]Reach{{Hosts: []string{"x.example.org"}}}, same...), false},
		"a host of the wildcard, with a key":   {append([]Reach{{Hosts: []string{"x.example.org"}, Add: key("two")}}, same...), true},
		"a host like the wildcard's, with one": {append([]Reach{{Hosts: []string{"example.org.example.net"}, Add: key("two")}}, same...), false},
		"nothing":                              {nil, true},
		"no port 443 for the wildcard":         {same[:4], true},
		"no Service":                           {append([]Reach{same[0]}, same[2:]...), true},
		"another Secret":                       {append([]Reach{{Hosts: []string{"a.example.net", "b.example.net"}, Add: key("two")}}, have[1:]...), true},
		"no credential any more":               {append([]Reach{{Hosts: []string{"a.example.net", "b.example.net"}}}, have[1:]...), true},
		"https and not http":                   {append([]Reach{{Hosts: []string{"files.acme.svc"}, Ports: []int{80}}}, have[0], have[2]), true},
	} {
		if got := Loses(have, c.want); got != c.loses {
			t.Errorf("%s: %t", what, got)
		}
	}
	if Loses(nil, have) || Loses(nil, nil) {
		t.Error("who has nothing loses something")
	}
}
