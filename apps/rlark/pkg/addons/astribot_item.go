package addons

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ItemParameter is a parameter of a catalog item: the official description and what our catalog adds to it.
type ItemParameter struct {
	AddonParameter `yaml:",inline"`
	// RequiredWith names the parameter whose value makes this one required.
	RequiredWith string `yaml:"requiredWith,omitempty" json:"requiredWith,omitempty"`
}

// ItemMeta is an item's addon.yaml: the official AddonMeta, and its parameters again as ours (the ones the JSON
// shows and Render reads).
type ItemMeta struct {
	AddonMeta
	Parameters []ItemParameter `json:"parameters,omitempty"`
}

func parseMeta(raw []byte) (ItemMeta, error) {
	var meta ItemMeta
	if err := yaml.Unmarshal(raw, &meta.AddonMeta); err != nil {
		return meta, err
	}
	err := yaml.Unmarshal(raw, &struct{ Parameters *[]ItemParameter }{&meta.Parameters})
	return meta, err
}

// Item is a catalog item at one version, built in, of the catalog directory or read back from a published Package.
type Item struct {
	meta ItemMeta
	// metaRaw is addon.yaml as written, templates the manifest templates by
	// file name: together, the item's Package.
	metaRaw   []byte
	templates map[string][]byte
}

// Meta returns the item's addon.yaml.
func (a *Item) Meta() ItemMeta {
	return a.meta
}

// Render checks the values as our catalog declares them and renders the item's own templates, in the order of their
// names, with the official Render.
func (a *Item) Render(values map[string]string, namespace string, addonName string, addonUID string) ([]Manifest, error) {
	resolved := a.meta.WithDefaults(values)
	for _, p := range a.meta.Parameters {
		if err := p.check(resolved[p.Name]); err != nil {
			return nil, err
		}
	}
	official := embeddedAddon{
		meta:          a.meta.AddonMeta,
		manifestFiles: slices.Sorted(maps.Keys(a.templates)),
		readFile:      func(name string) ([]byte, error) { return a.templates[path.Base(name)], nil },
	}
	return official.Render(resolved, namespace, addonName, addonUID)
}

// WithDefaults are the item's parameters: each as given, or its default where it is not given.
func (m ItemMeta) WithDefaults(given map[string]string) map[string]string {
	values := make(map[string]string, len(m.Parameters))
	for _, parameter := range m.Parameters {
		value, isGiven := given[parameter.Name]
		if !isGiven {
			value = parameter.Default
		}
		values[parameter.Name] = value
	}
	return values
}

func (p ItemParameter) check(value string) error {
	if value == "" && p.Required {
		return fmt.Errorf("parameter %s is required", p.Name)
	}
	if len(p.Options) > 0 && !slices.Contains(p.Options, value) {
		return fmt.Errorf("parameter %s must be one of %v", p.Name, p.Options)
	}
	namesNodes := strings.HasSuffix(strings.ToLower(p.Name), "nodeselector")
	if namesNodes && value != "" && !isLabelSelector(value) {
		return fmt.Errorf("parameter %s must be a valid label=value selector", p.Name)
	}
	return nil
}

func isLabelSelector(value string) bool {
	key, label, _ := strings.Cut(value, "=")
	return strings.Count(value, "=") == 1 && len(validation.IsQualifiedName(key)) == 0 && len(validation.IsValidLabelValue(label)) == 0
}
