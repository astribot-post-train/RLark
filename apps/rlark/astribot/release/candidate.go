package release

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"sigs.k8s.io/yaml"
)

// Candidate is the release of a tree: base with what the tree pins and the images built from it (component ->
// image), the tree's Addon versions and the commits it is built from. It is written beside base, and is refused here
// when LoadRelease would refuse it.
func Candidate(base Release, tree Tree, name, fleet string, built map[string]string) (Release, error) {
	candidate := base
	candidate.Name, candidate.Source.RLark, candidate.Source.Fleet = name, tree.Commit, fleet
	candidate.Addons = candidateAddons(base, tree)
	for addon, brought := range candidate.Addons {
		version, found := tree.AddonVersions[addon]
		if !found {
			return Release{}, fmt.Errorf("Addon %s of release %s is not in the catalog of %s", addon, candidate.Name, tree.Commit)
		}
		brought.Version = version
		candidate.Addons[addon] = brought
	}
	candidate.Images = maps.Clone(base.Images)
	maps.Copy(candidate.Images, tree.Pinned.Images)
	maps.Copy(candidate.Images, built)
	// An image of the base nothing names any more (of what the tree dropped) is not carried on.
	named := candidateImageNames(tree, candidate.Addons, built)
	maps.DeleteFunc(candidate.Images, func(component, _ string) bool { return !named[component] })
	if err := candidate.check(); err != nil {
		return Release{}, fmt.Errorf("release %s: %w", name, err)
	}
	return candidate, nil
}

// candidateAddons are the base's Addons and the tree's pinned ones; a value pinned is the tree's.
func candidateAddons(base Release, tree Tree) map[string]AddonState {
	addons := map[string]AddonState{}
	for addon, brought := range base.Addons {
		brought.Values = maps.Clone(brought.Values)
		addons[addon] = brought
	}
	for addon, pinned := range tree.Pinned.Addons {
		brought := addons[addon]
		if brought.Values == nil {
			brought.Values = map[string]string{}
		}
		maps.Copy(brought.Values, pinned.Values)
		if len(pinned.After) > 0 {
			brought.After = pinned.After
		}
		addons[addon] = brought
	}
	return addons
}

// candidateImageNames are the images a candidate has: the components, what the tree pins and was built of it, the
// installers of the tree's environments (installer-<environment>), and what its Addons' values name.
func candidateImageNames(tree Tree, addons map[string]AddonState, built map[string]string) map[string]bool {
	named := map[string]bool{}
	for _, component := range slices.Concat(Components, slices.Collect(maps.Keys(tree.Pinned.Images)), slices.Collect(maps.Keys(built))) {
		named[component] = true
	}
	for _, environment := range tree.Environments {
		named["installer-"+environment] = true
	}
	for _, addon := range addons {
		for _, value := range addon.Values {
			for _, match := range reference.FindAllStringSubmatch(value, -1) {
				named[match[1]] = true
			}
		}
	}
	return named
}

// Write writes the release as YAML into the directory of the release it was made from.
func (r Release) Write() (string, error) {
	data, err := yaml.Marshal(r)
	if err != nil {
		return "", err
	}
	path := filepath.Join(r.dir, r.Name+".yaml")
	return path, os.WriteFile(path, data, 0o644)
}
