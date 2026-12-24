package addons

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"strings"
	"time"
)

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
	found, problem := r.readDirectory()
	if problem != "" && problem != r.problem {
		log.Printf("addon catalog directory %s: %s", r.dir, problem)
	}
	r.external, r.problem = found, problem
	return found
}

// readDirectory reads the items of the catalog directory and says what is wrong with the entries it leaves out. An
// entry without an addon.yaml is not an item.
func (r *catalog) readDirectory() (items []*Item, problem string) {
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
		items = append(items, item)
	}
	return items, strings.Join(problems, "; ")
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
