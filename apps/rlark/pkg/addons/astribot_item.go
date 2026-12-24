package addons

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"text/template"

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
// The official embeddedAddon renders only what is compiled in, from the files of the build; an Item carries its own.
type Item struct {
	meta ItemMeta
	// metaRaw is addon.yaml as written, templates the manifest templates in
	// the order of their names: together, the item's Package.
	metaRaw   []byte
	templates []manifestTemplate
}

type manifestTemplate struct {
	name string
	raw  []byte
}

// Meta returns the item's addon.yaml.
func (a *Item) Meta() ItemMeta {
	return a.meta
}

// Render renders the item's manifests as the official embeddedAddon.Render does its own, and checks that a value
// with fixed options is one of them and a node selector is label=value. The official one reads only the files of
// the build, so the two cannot share code: TestItemsRenderAsTheOfficialRegistryDoes holds this one to it.
func (a *Item) Render(values map[string]string, namespace string, addonName string, addonUID string) ([]Manifest, error) {
	resolved := a.meta.withDefaults(values)
	renderValues := make(map[string]interface{}, len(resolved))
	for _, p := range a.meta.Parameters {
		if err := p.check(resolved[p.Name]); err != nil {
			return nil, err
		}
		renderValues[p.Name] = resolved[p.Name]
	}
	data := struct {
		Values      map[string]interface{}
		Namespace   string
		AddonName   string
		AddonUID    string
		AddonLabels map[string]string
	}{
		Values:      renderValues,
		Namespace:   namespace,
		AddonName:   addonName,
		AddonUID:    addonUID,
		AddonLabels: map[string]string{LabelAddonName: addonName, LabelAddonUID: addonUID},
	}
	var result []Manifest
	for _, manifest := range a.templates {
		tmpl, err := template.New(manifest.name).Funcs(templateFunctions).Parse(string(manifest.raw))
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", manifest.name, err)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			return nil, fmt.Errorf("execute template %s: %w", manifest.name, err)
		}
		result = append(result, Manifest{Raw: buf.Bytes()})
	}
	return result, nil
}

var templateFunctions = template.FuncMap{
	"splitList": func(sep, s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, sep)
	},
	"indent": func(n int, s string) string {
		prefix := strings.Repeat(" ", n)
		return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
	},
}

// withDefaults are the item's parameters: each as given, or its default where it is not given.
func (m ItemMeta) withDefaults(given map[string]string) map[string]string {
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
	if value != "" && strings.HasSuffix(strings.ToLower(p.Name), "nodeselector") && !isLabelSelector(value) {
		return fmt.Errorf("parameter %s must be a valid label=value selector", p.Name)
	}
	return nil
}

func isLabelSelector(value string) bool {
	key, label, _ := strings.Cut(value, "=")
	return strings.Count(value, "=") == 1 && len(validation.IsQualifiedName(key)) == 0 && len(validation.IsValidLabelValue(label)) == 0
}
