package declared

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Difference is one place a JSON value is not what another states, and what each has there ("" for nothing).
type Difference struct{ Path, From, To string }

// Differences are where actual is not what desired states: a field by its name, an item of a list of named items
// (containers, env, volumes, mounts, a CRD's versions) by its name, of another list by its place. With exact a field
// only actual has is one too; without, actual may hold more than desired states (what an API server fills in).
func Differences(actual, desired any, exact bool) []Difference {
	var out []Difference
	differ("", jsonValue(actual), jsonValue(desired), exact, &out)
	return out
}

// Lacks are the fields of a definition's content that current, the object a plane holds of it, does not have as declared.
func Lacks(current, definition *unstructured.Unstructured) []Difference {
	return Differences(current.Object, Content(definition), false)
}

func differ(path string, actual, desired any, exact bool, into *[]Difference) {
	switch desired := desired.(type) {
	case map[string]any:
		if actual, both := actual.(map[string]any); both {
			keys := maps.Clone(desired)
			if exact {
				maps.Copy(keys, actual)
			}
			for _, key := range slices.Sorted(maps.Keys(keys)) {
				differ(strings.TrimPrefix(path+"."+key, "."), actual[key], desired[key], exact, into)
			}
			return
		}
	case []any:
		actual, both := actual.([]any)
		has, want := namedItems(actual), namedItems(desired)
		switch {
		case both && has.items != nil && want.items != nil:
			differNamed(path, has, want, exact, into)
			return
		case both && len(actual) == len(desired):
			for i := range desired {
				differ(fmt.Sprintf("%s[%d]", path, i), actual[i], desired[i], exact, into)
			}
			return
		}
	}
	if !reflect.DeepEqual(actual, desired) {
		*into = append(*into, Difference{path, jsonLine(actual), jsonLine(desired)})
	}
}

// differNamed compares lists of named items: item by item, then, where both hold the same ones, their order, which
// counts too (a container's env refers to the ones before it).
func differNamed(path string, has, want namedList, exact bool, into *[]Difference) {
	for _, name := range has.names {
		differ(path+"["+name+"]", has.items[name], want.items[name], exact, into)
	}
	added := slices.DeleteFunc(slices.Clone(want.names), func(name string) bool { return slices.Contains(has.names, name) })
	for _, name := range added {
		differ(path+"["+name+"]", nil, want.items[name], exact, into)
	}
	kept := slices.DeleteFunc(slices.Clone(has.names), func(name string) bool { return !slices.Contains(want.names, name) })
	if len(added) == 0 && !slices.Equal(kept, want.names) {
		*into = append(*into, Difference{path + " order", strings.Join(has.names, ","), strings.Join(want.names, ",")})
	}
}

// namedList is a list's items by their names, and the names in the list's order.
type namedList struct {
	names []string
	items map[string]any
}

// namedItems is the list by its items' names; nothing where an item has none or two have one.
func namedItems(list []any) namedList {
	named := namedList{items: map[string]any{}}
	for _, item := range list {
		fields, _ := item.(map[string]any)
		name, has := fields["name"].(string)
		if _, twice := named.items[name]; !has || twice {
			return namedList{}
		}
		named.names, named.items[name] = append(named.names, name), item
	}
	return named
}

func jsonLine(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	}
	data, _ := json.Marshal(value)
	return string(data)
}

// jsonValue is v as encoding/json reads it back: maps of any, slices of any, float64.
func jsonValue(v any) any {
	data, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(data, &out)
	return out
}
