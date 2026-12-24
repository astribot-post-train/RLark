package addons

import (
	"fmt"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A Package is one catalog item at one version, as files: addon.yaml and its manifest templates. The control plane
// publishes it to the Addon's cluster as an immutable ConfigMap, and the agent renders the Addon from it, so
// replacing the agent or the control plane changes no Addon. A name at a version has one content for ever.
type Package struct {
	Name    string
	Version string
	Files   map[string]string
}

const (
	packageMetaFile = "addon.yaml"
	// LabelPackage marks a published Package and names its item.
	LabelPackage = "rlark.io/addon-package"
)

var notNameCharacters = regexp.MustCompile(`[^a-z0-9.-]+`)

// PackageName names the ConfigMap that holds name at version.
func PackageName(name, version string) string {
	return "addon-package-" + name + "-" + strings.Trim(notNameCharacters.ReplaceAllString(strings.ToLower(version), "-"), "-.")
}

// PackageOf returns the Package of a catalog item.
func PackageOf(item *Item) Package {
	files := map[string]string{packageMetaFile: string(item.metaRaw)}
	for name, template := range item.templates {
		files[name] = string(template)
	}
	return Package{Name: item.meta.Name, Version: item.meta.Version, Files: files}
}

// ConfigMap is the Package as it is published to a cluster's management namespace.
func (p Package) ConfigMap(namespace string) *corev1.ConfigMap {
	immutable := true
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: PackageName(p.Name, p.Version), Namespace: namespace, Labels: map[string]string{LabelPackage: p.Name}},
		Immutable:  &immutable,
		Data:       p.Files,
	}
}

// FromPackage returns the item a published Package holds, to be rendered.
func FromPackage(files map[string]string) (*Item, error) {
	raw, found := files[packageMetaFile]
	if !found {
		return nil, fmt.Errorf("the package has no %s", packageMetaFile)
	}
	meta, err := parseMeta([]byte(raw))
	if err != nil || meta.Name == "" {
		return nil, fmt.Errorf("the package's %s is not a catalog item: %v", packageMetaFile, err)
	}
	templates := map[string][]byte{}
	for name, content := range files {
		if name != packageMetaFile {
			templates[name] = []byte(content)
		}
	}
	return &Item{meta: meta, metaRaw: []byte(raw), templates: templates}, nil
}

// MissingRequired names the parameters of the item that are required, or
// required with another that has a value, and that values and the defaults
// leave empty.
func MissingRequired(meta ItemMeta, values map[string]string) []string {
	value := meta.WithDefaults(values)
	var missing []string
	for _, parameter := range meta.Parameters {
		requiredWithOther := parameter.RequiredWith != "" && value[parameter.RequiredWith] != ""
		if value[parameter.Name] == "" && (parameter.Required || requiredWithOther) {
			missing = append(missing, parameter.Name)
		}
	}
	return missing
}
