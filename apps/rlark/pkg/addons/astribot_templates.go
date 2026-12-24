package addons

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

//go:embed astribot_shared
var sharedFS embed.FS
var builtInShared, _ = fs.Sub(sharedFS, "astribot_shared")

// sharedLine is a manifest line that stands for a file: a script of one item (named after it), or a script or a part of
// a manifest several items use. The build's own are in astribot_shared; an item of the catalog directory brings the ones
// it uses beside its addon.yaml.
var sharedLine = regexp.MustCompile(`(?m)^( *)@shared (\S+)$`)

// withShared puts the files a manifest shares in the place of its @shared lines, at their indentation; a shared file may
// have such lines itself. This is done when the item is read, before it is rendered, so a part of a manifest may hold
// templates and the item's Package holds the whole text.
func withShared(manifest []byte, shared fs.FS) ([]byte, error) {
	var failed error
	whole := sharedLine.ReplaceAllFunc(manifest, func(line []byte) []byte {
		match := sharedLine.FindSubmatch(line)
		indentation := string(match[1])
		text, err := fs.ReadFile(shared, string(match[2]))
		if err == nil {
			text, err = withShared(text, shared)
		}
		if err != nil {
			failed = err
		}
		return []byte(indentation + strings.ReplaceAll(strings.TrimSuffix(string(text), "\n"), "\n", "\n"+indentation))
	})
	return whole, failed
}

// readManifest reads the manifest template name of files, with what it shares from shared in it.
func readManifest(files fs.FS, name string, shared fs.FS) ([]byte, error) {
	raw, err := fs.ReadFile(files, name)
	if err != nil {
		return nil, err
	}
	return withShared(raw, shared)
}

// readTemplates reads an item's manifest templates (the .yaml files of dir in files, other than addon.yaml), with what
// they share from shared in them.
func readTemplates(files fs.FS, dir string, shared fs.FS) (map[string][]byte, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, fmt.Errorf("read manifests dir %s: %w", dir, err)
	}
	templates := map[string][]byte{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == packageMetaFile || strings.HasPrefix(name, "..") || path.Ext(name) != ".yaml" {
			continue
		}
		raw, err := readManifest(files, path.Join(dir, name), shared)
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", path.Join(dir, name), err)
		}
		templates[name] = raw
	}
	return templates, nil
}
