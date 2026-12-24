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
		raw, err := fs.ReadFile(files, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", path.Join(dir, name), err)
		}
		if raw, err = withShared(raw, shared); err != nil {
			return nil, fmt.Errorf("manifest %s: shared text: %w", path.Join(dir, name), err)
		}
		templates[name] = raw
	}
	return templates, nil
}
