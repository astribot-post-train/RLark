package addons

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"sync"
	"time"

	utilversion "k8s.io/apimachinery/pkg/util/version"
)

// CatalogDirEnv names a directory of catalog items that are not compiled in: each a subdirectory holding addon.yaml
// and its manifest templates, in manifests/ or beside addon.yaml (a mounted ConfigMap's keys cannot hold a slash).
// It is reread every few seconds, so an added item is offered without a restart. It may hold further versions of
// a built-in item, but not other content for a built-in name and version.
const CatalogDirEnv = "RLARK_ADDON_CATALOG_DIR"

// catalog is what the control plane offers: the items compiled in (the ones the official Registry holds) and
// those of the catalog directory. The official Registry stays as it is and is not asked.
type catalog struct {
	builtIn map[string]*Item

	dir      string
	mu       sync.Mutex
	readAt   time.Time
	external []*Item
	problem  string
}

// Catalog is the catalog of this program.
var Catalog = newCatalog(os.Getenv(CatalogDirEnv))

func newCatalog(dir string) *catalog {
	builtIn, err := readBuiltIn()
	if err != nil {
		panic(fmt.Sprintf("failed to load addon catalog: %v", err))
	}
	return &catalog{builtIn: builtIn, dir: dir}
}

func readBuiltIn() (map[string]*Item, error) {
	entries, err := addonYAMLs.ReadDir("catalog")
	if err != nil {
		return nil, err
	}
	shared, err := fs.Sub(sharedFS, "astribot_shared")
	if err != nil {
		return nil, err
	}
	items := map[string]*Item{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		yamlPath := path.Join("catalog", entry.Name(), packageMetaFile)
		data, err := addonYAMLs.ReadFile(yamlPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", yamlPath, err)
		}
		meta, err := parseMeta(data)
		if err != nil {
			return nil, fmt.Errorf("unmarshal %s: %w", yamlPath, err)
		}
		templates, err := readTemplates(manifestsFS, path.Join("catalog", entry.Name(), "manifests"), shared)
		if err != nil {
			return nil, err
		}
		items[meta.Name] = &Item{meta: meta, metaRaw: data, templates: templates}
	}
	return items, nil
}

// List returns every item of the catalog, each version of a name on its own.
func (r *catalog) List() []ItemMeta {
	var result []ItemMeta
	for _, a := range r.builtIn {
		result = append(result, a.Meta())
	}
	for _, a := range r.fromDir() {
		result = append(result, a.Meta())
	}
	return result
}

// Get returns the current version of name: the built-in one, or for a name
// that is not built in the highest version the catalog directory holds.
func (r *catalog) Get(name string) (*Item, bool) {
	if a, ok := r.builtIn[name]; ok {
		return a, true
	}
	var current *Item
	for _, a := range r.fromDir() {
		if a.meta.Name == name && (current == nil || VersionLess(current.meta.Version, a.meta.Version)) {
			current = a
		}
	}
	return current, current != nil
}

// GetVersion returns name at version; an empty version is the current one.
func (r *catalog) GetVersion(name, version string) (*Item, bool) {
	if version == "" {
		return r.Get(name)
	}
	if a, ok := r.builtIn[name]; ok && a.meta.Version == version {
		return a, true
	}
	for _, a := range r.fromDir() {
		if a.meta.Name == name && a.meta.Version == version {
			return a, true
		}
	}
	return nil, false
}

// VersionLess orders versions as numbers where both read as such (v0.9.3 before v0.10.0), else as text.
func VersionLess(a, b string) bool {
	left, errLeft := utilversion.ParseGeneric(a)
	right, errRight := utilversion.ParseGeneric(b)
	if errLeft != nil || errRight != nil {
		return a < b
	}
	return left.LessThan(right)
}
