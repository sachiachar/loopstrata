package follow

import (
	"errors"
	"fmt"
	"strconv"

	"k8s.io/apimachinery/pkg/types"
)

// version is a resourceVersion. Within one kind, the API server's versions can be compared: a larger one is newer.
type version uint64

func versionOf(s string) (version, error) {
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("%q isn't a resourceVersion", s)
	}
	return version(v), nil
}

// table is the newest that's known of each object of a kind, from a watch and from lists. They can arrive in any order, and the table never
// goes back: what's older than what it has changes nothing.
type table[T any] struct {
	list    version // of the newest list that was applied. 0 for none
	entries map[types.NamespacedName]entry[T]
}

// entry is an object as it was at a version. It's nil if it was deleted then, or if nobody can read it.
type entry[T any] struct {
	version version
	object  *T
}

func (t *table[T]) get(key types.NamespacedName) *T { return t.entries[key].object }

// event applies a change of one object. The object is nil if it was deleted. It says whether that was news.
func (t *table[T]) event(key types.NamespacedName, v version, object *T) bool {
	if v <= t.list || v <= t.entries[key].version {
		return false
	}
	if t.entries == nil {
		t.entries = map[types.NamespacedName]entry[T]{}
	}
	t.entries[key] = entry[T]{v, object} // a deletion stays until a newer list comes. Otherwise a list that's under way would undo it
	return true
}

var errWentBack = errors.New("the API server's list is older than the one before")

// unread is what a list has and the table doesn't. A list of metadata names it, and the objects must then be read.
func (t *table[T]) unread(items map[types.NamespacedName]entry[T]) []types.NamespacedName {
	var out []types.NamespacedName
	for key, item := range items {
		if item.object == nil && t.entries[key].version < item.version {
			out = append(out, key)
		}
	}
	return out
}

// apply applies a whole list of the version v. What changed after v stays as it is. What a list of metadata names must have been read before:
// what wasn't counts as gone.
func (t *table[T]) apply(v version, items map[types.NamespacedName]entry[T]) error {
	if v < t.list {
		return errWentBack
	}
	next := make(map[types.NamespacedName]entry[T], len(items))
	for key, item := range items {
		if has := t.entries[key]; has.version >= item.version {
			item = has
		}
		next[key] = item
	}
	for key, has := range t.entries {
		if _, listed := items[key]; !listed && has.version > v {
			next[key] = has
		}
	}
	t.list, t.entries = v, next
	return nil
}
