// Package v1alpha1 is our kinds as Go types. types.go is generated from src/schema/model.py: a resource goes through the types without a
// loss. What a resource doesn't have is nil, or empty where the schema doesn't take an empty value.
package v1alpha1

import (
	"reflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"loopstrata.org/controller/status"
)

var GroupVersion = schema.GroupVersion{Group: "loopstrata.org", Version: "v1alpha1"}

// Object is a resource of one of our kinds.
type Object interface {
	metav1.Object
	runtime.Object
	// Head is the part of its status that every kind has.
	Head() *StatusHead
}

type StatusHead struct {
	// The generation of the spec the status describes.
	ObservedGeneration int64 `json:"observedGeneration,omitzero"`
	// The kind's conditions; `Ready` sums them up.
	Conditions []status.Condition `json:"conditions,omitzero"`
}

// Kind is an empty resource of a kind, and an empty list. Copy them, and never fill them.
type Kind struct {
	Object Object
	List   ObjectList
}

type ObjectList interface {
	metav1.ListInterface
	runtime.Object
}

func AddToScheme(s *runtime.Scheme) error {
	for _, k := range Kinds {
		s.AddKnownTypes(GroupVersion, k.Object, k.List)
	}
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}

// deepCopy copies what a resource points to as well. Loops get copies, so that none changes what others read.
// It goes by the types, so that there's no generated code to keep.
func deepCopy[T any](v *T) *T {
	return copied(reflect.ValueOf(v)).Interface().(*T)
}

func copied(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(copied(v.Elem()))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		return copied(v.Elem())
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(copied(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for k, x := range v.Seq2() {
			out.SetMapIndex(k, copied(x))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v) // also what isn't exported, as in a time
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				out.Field(i).Set(copied(v.Field(i)))
			}
		}
		return out
	}
	return v
}
