package follow

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"k8s.io/apimachinery/pkg/types"
)

// Versions of objects are compared as numbers, so 10 is newer than 9. One that isn't a number above 0 is refused.
func TestVersionsAreCompared(t *testing.T) {
	for _, s := range []string{"", "0", "-1", "a", "1.5", "99999999999999999999999"} {
		if v, err := versionOf(s); err == nil {
			t.Errorf("%q is the version %d", s, v)
		}
	}
	nine, _ := versionOf("9")
	ten, _ := versionOf("10")
	if nine >= ten {
		t.Error("the version 10 isn't newer than 9")
	}
}

// A made-up API server changes a few objects. A watch brings each change late, or never, and lists take a while. Whatever the order is, the
// table never goes back to an older state of an object. After a last list, it's the same as the API server.
//
// Rule: docs/AGENT-PROXY.md#its-view-of-the-cluster
func TestTheTableNeverGoesBack(t *testing.T) {
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 0))
		type change struct {
			key    types.NamespacedName
			v      version
			object *version
		}
		type list struct {
			v     version
			items map[types.NamespacedName]entry[version]
		}
		var (
			table   table[version]
			server  = map[types.NamespacedName]version{}
			now     version
			history = map[types.NamespacedName][]change{} // each object's changes
			events  []change                              // that the watch hasn't brought yet
			slow    []list                                // that aren't applied yet
			seen    = map[types.NamespacedName]version{}  // the newest change that the table has shown
		)
		take := func() list {
			l := list{now, map[types.NamespacedName]entry[version]{}}
			for key, v := range server {
				l.items[key] = entry[version]{v, &v}
			}
			return l
		}
		// at is the version of the change that the table shows of an object: the newest one up to what it has.
		check := func(what string) {
			for key, changes := range history {
				has, shows := table.get(key), version(0)
				for _, c := range changes {
					if c.object == nil && has == nil && (c.v <= table.list || c.v <= table.entries[key].version) || c.object != nil && has != nil && *has == c.v {
						shows = c.v
					}
				}
				if shows < seen[key] {
					t.Fatalf("seed %d: after %s, %s went back from %d to %d", seed, what, key.Name, seen[key], shows)
				}
				seen[key] = shows
			}
		}
		for range 60 {
			switch r.IntN(6) {
			case 0, 1: // somebody changes, makes or deletes an object
				now++
				key := types.NamespacedName{Name: fmt.Sprint(r.IntN(3))}
				c := change{key: key, v: now}
				if _, there := server[key]; there && r.IntN(2) == 0 {
					delete(server, key)
				} else {
					server[key], c.object = now, &c.v
				}
				history[key] = append(history[key], c)
				if r.IntN(4) > 0 {
					events = append(events, c)
				}
			case 2, 3: // the watch brings one
				if len(events) > 0 {
					i := r.IntN(len(events))
					c := events[i]
					events = append(events[:i:i], events[i+1:]...)
					table.event(c.key, c.v, c.object)
					check("an event")
				}
			case 4: // a list begins
				if now > 0 {
					slow = append(slow, take())
				}
			case 5: // the first list ends
				if len(slow) > 0 {
					if err := table.apply(slow[0].v, slow[0].items); err != nil {
						t.Fatal(err)
					}
					slow = slow[1:]
					check("a list")
				}
			}
		}
		now++
		last := take()
		if err := table.apply(last.v, last.items); err != nil {
			t.Fatal(err)
		}
		check("the last list")
		for _, c := range events {
			if table.event(c.key, c.v, c.object) {
				t.Fatalf("seed %d: an event of %d was news after a list of %d", seed, c.v, now)
			}
		}
		if len(table.entries) != len(server) {
			t.Fatalf("seed %d: the table has %d objects, and the API server %d", seed, len(table.entries), len(server))
		}
		for key, v := range server {
			if has := table.get(key); has == nil || *has != v {
				t.Fatalf("seed %d: %s isn't as at the API server", seed, key.Name)
			}
		}
	}
}

// A list that's older than the one before is refused. So `agent-proxy` and the broker never go back to an old state.
//
// Rule: docs/AGENT-PROXY.md#its-view-of-the-cluster
func TestAListThatIsOlderThanTheOneBeforeIsRefused(t *testing.T) {
	var table table[version]
	if err := table.apply(7, nil); err != nil {
		t.Fatal(err)
	}
	if err := table.apply(6, nil); err != errWentBack {
		t.Errorf("the answer is %v", err)
	}
}
