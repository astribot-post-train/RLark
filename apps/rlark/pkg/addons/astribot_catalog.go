package addons

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	utilversion "k8s.io/apimachinery/pkg/util/version"
)

//go:embed catalog/*/bootstrap
var publishedFS embed.FS

//go:embed astribot_shared
var sharedFS embed.FS

// Published returns a file a built-in item publishes for machines that are
// not nodes yet (its bootstrap directory; a NodeClass's uplink.setup names
// one), named relative to the item, and whether the item is built in. What
// an item of the catalog directory publishes is read there by its reader.
func Published(item, name string) (data []byte, builtIn bool, err error) {
	if _, builtIn = Catalog.builtIn[item]; !builtIn {
		return nil, false, nil
	}
	if !fs.ValidPath(name) || !strings.HasPrefix(name, "bootstrap/") {
		return nil, true, fmt.Errorf("%s of %s is not a file the item publishes", name, item)
	}
	data, err = publishedFS.ReadFile(path.Join("catalog", item, name))
	return data, true, err
}

// sharedLine is a manifest line that stands for a file more than one item uses. The names of the build's own are in
// astribot_shared; an item of the catalog directory brings the ones it uses beside its addon.yaml.
var sharedLine = regexp.MustCompile(`(?m)^( *)@shared (\S+)$`)

// withShared puts the files a manifest shares in the place of its @shared lines, at their indentation. This is done
// when the item is read, so its Package holds the whole text and is rendered without them.
func withShared(manifest []byte, shared fs.FS) ([]byte, error) {
	var failed error
	whole := sharedLine.ReplaceAllFunc(manifest, func(line []byte) []byte {
		match := sharedLine.FindSubmatch(line)
		indentation := string(match[1])
		text, err := fs.ReadFile(shared, string(match[2]))
		if err != nil {
			failed = err
		}
		return []byte(indentation + strings.ReplaceAll(strings.TrimSuffix(string(text), "\n"), "\n", "\n"+indentation))
	})
	return whole, failed
}

// CatalogDirEnv names a directory of catalog items that are not compiled in: each a subdirectory holding addon.yaml
// and its manifest templates, in manifests/ or beside addon.yaml (a mounted ConfigMap's keys cannot hold a slash).
// It is reread every few seconds, so an added item is offered without a restart. It may hold further versions of
// a built-in item, but not other content for a built-in name and version.
const CatalogDirEnv = "RLARK_ADDON_CATALOG_DIR"

// readTemplates reads an item's manifest templates (the .yaml files of dir in files, other than addon.yaml), with what
// they share from shared in them.
func readTemplates(files fs.FS, dir string, shared fs.FS) ([]manifestTemplate, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, fmt.Errorf("read manifests dir %s: %w", dir, err)
	}
	var templates []manifestTemplate
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == packageMetaFile || strings.HasPrefix(name, "..") || path.Ext(name) != ".yaml" {
			continue
		}
		raw, err := fs.ReadFile(files, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", path.Join(dir, name), err)
		}
		if raw, err = withShared(raw, shared); err != nil {
			return nil, fmt.Errorf("manifest %s: shared text: %w", path.Join(dir, name), err)
		}
		templates = append(templates, manifestTemplate{name: name, raw: raw})
	}
	sortTemplates(templates)
	return templates, nil
}

func sortTemplates(templates []manifestTemplate) {
	sort.Slice(templates, func(i, j int) bool { return templates[i].name < templates[j].name })
}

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

// SetDirectory points the catalog at a directory of items that are not compiled in, as CatalogDirEnv does,
// for a program given it otherwise than by its environment (rlarkctl release: the environment file's).
func (r *catalog) SetDirectory(dir string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dir, r.readAt = dir, time.Time{}
}

// fromDir reads the items of the catalog directory, at most every five seconds.
func (r *catalog) fromDir() []*Item {
	if r.dir == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.readAt) < 5*time.Second {
		return r.external
	}
	r.readAt = time.Now()
	var found []*Item
	var problems []string
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		problems = append(problems, err.Error())
	}
	for _, entry := range entries {
		// A mounted ConfigMap keeps its revisions in entries that start with "..".
		if strings.HasPrefix(entry.Name(), "..") {
			continue
		}
		files := os.DirFS(path.Join(r.dir, entry.Name()))
		metaRaw, err := fs.ReadFile(files, packageMetaFile)
		if err != nil {
			continue
		}
		item, err := r.readItem(entry.Name(), metaRaw, files)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		found = append(found, item)
	}
	if problem := strings.Join(problems, "; "); problem != r.problem {
		r.problem = problem
		if problem != "" {
			log.Printf("addon catalog directory %s: %s", r.dir, problem)
		}
	}
	r.external = found
	return found
}

// readItem reads the item of the catalog directory's entry name: its addon.yaml (metaRaw) and its files.
func (r *catalog) readItem(name string, metaRaw []byte, files fs.FS) (*Item, error) {
	meta, err := parseMeta(metaRaw)
	if err != nil || meta.Name == "" {
		return nil, fmt.Errorf("%s/addon.yaml is not a catalog item: %v", name, err)
	}
	if builtIn, is := r.builtIn[meta.Name]; is && builtIn.meta.Version == meta.Version {
		return nil, fmt.Errorf("%s: %s %s is built in and is not replaced", name, meta.Name, meta.Version)
	}
	manifestsDir := "manifests"
	if _, err := fs.ReadDir(files, manifestsDir); err != nil {
		manifestsDir = "."
	}
	templates, err := readTemplates(files, manifestsDir, files)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &Item{meta: meta, metaRaw: metaRaw, templates: templates}, nil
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
