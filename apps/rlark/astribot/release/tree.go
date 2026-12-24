package release

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/gitarchive"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// definitionFiles are the files of the tree whose objects are the
// management plane's definitions: the CRDs and Station's management RBAC.
var definitionFiles = []string{
	"api/config/crd/bases/*.yaml",
	"astribot/station/config/crd/bases/*.yaml",
	"astribot/station/deploy/management-rbac.yaml",
}

// memberDefinitionFiles are the files of the tree whose objects every member
// cluster holds: what Station API and Station's node operations may do there
// (each cluster runs Station), and what the release itself may.
var memberDefinitionFiles = []string{
	"astribot/station/deploy/member-rbac.yaml",
	"astribot/station/deploy/node-operation-member-rbac.yaml",
	releaseMemberRBAC,
}

// releaseMemberRBAC is what the release may do in a member cluster (IssueMemberCredential).
const releaseMemberRBAC = "astribot/release/member-rbac.yaml"

// recordedFiles are the tree's files the record of the release a site runs carries as they are (CurrentRelease), by
// the key they have there: what a cluster made after the release is given (the Gateway's image has no tree).
var recordedFiles = map[string]string{
	"astribot/release/station-operator/management-rbac.yaml":      "station-operator-management",
	"astribot/release/station-operator/member-rbac.yaml":          "station-operator-member",
	"astribot/release/station-operator/member-writer-policy.yaml": "station-operator-admission",
	"astribot/release/station-operator/member-writer-role.yaml":   "station-operator-writer",

	"astribot/station/deploy/member-rbac.yaml":                "member-rbac.yaml",
	"astribot/station/deploy/node-operation-member-rbac.yaml": "node-operation-member-rbac.yaml",
	"astribot/station/deploy/station-agent.yaml":              "station-agent.yaml",
	releaseMemberRBAC: "release-member-rbac.yaml",
}

const stationDeployDirectory = "astribot/station/deploy/"

// StationAgentParts are the files beside station-agent.yaml that hold what both its DaemonSets have, each with the
// line that stands for it there.
var StationAgentParts = map[string]string{
	"station-agent-container.yaml": "      - REPLACE_STATION_AGENT_CONTAINER\n",
	"station-agent-volumes.yaml":   "      - REPLACE_STATION_AGENT_VOLUMES\n",
}

// StationAgentManifest is the tree's station-agent.yaml with StationAgentParts, whose content is in files, in their
// places.
func StationAgentManifest(manifest string, files map[string]string) string {
	for file, line := range StationAgentParts {
		manifest = strings.ReplaceAll(manifest, line, files[file])
	}
	return manifest
}

// Tree is the source of a release as `git archive <commit>` writes it: the commit is in the archive's own header, so
// the files are known to be the release's and nobody else's.
type Tree struct {
	Commit      string
	Definitions []*unstructured.Unstructured
	// MemberDefinitions are written into every member cluster.
	MemberDefinitions []*unstructured.Unstructured
	// AddonVersions is the version of every Addon of the tree's catalog.
	AddonVersions map[string]string
	// Files are the recordedFiles, by their key in the record.
	Files map[string]string
	// Pinned is what a release of the tree brings besides its built images (astribot/release/pinned.yaml).
	Pinned Pinned
	// Compose is the control plane's compose file (astribot/release/control-plane/rlark.compose.yaml).
	Compose string
	// Environments are the names of the tree's environments (astribot/release/environments/<name>.yaml).
	Environments      []string
	stationAgentParts map[string]string
}

// Pinned are images no build of a tree makes (component -> image by digest) and values of the catalog's Addons that
// are the same in every cluster; a release of the tree states them (Candidate).
type Pinned struct {
	Images map[string]string     `json:"images"`
	Addons map[string]AddonState `json:"addons"`
	// Installer are the components (of Images) whose images every node has from its installer, by their names.
	Installer []string `json:"installer"`
}

// catalogFiles are the Addon catalog's items: official RLark's and ours.
var catalogFiles = []string{
	"apps/rlark/pkg/addons/catalog/*/addon.yaml",
	"apps/rlark/astribot/addoncatalog/catalog/*/addon.yaml",
}

const (
	pinnedFile       = "astribot/release/pinned.yaml"
	composeFile      = "astribot/release/control-plane/rlark.compose.yaml"
	environmentFiles = "astribot/release/environments/*.yaml"
)

// ReadTree reads what a release takes of its tree out of an archive of it.
func ReadTree(file string) (Tree, error) {
	f, err := os.Open(file)
	if err != nil {
		return Tree{}, err
	}
	defer func() { _ = f.Close() }()
	tree := Tree{AddonVersions: map[string]string{}, Files: map[string]string{}, stationAgentParts: map[string]string{}}
	tree.Commit, err = gitarchive.Read(f, func(header *tar.Header, content io.Reader) error {
		if matched(environmentFiles, header.Name) {
			tree.Environments = append(tree.Environments, strings.TrimSuffix(path.Base(header.Name), ".yaml"))
			return nil
		}
		return tree.read(header.Name, content)
	})
	if err != nil {
		return Tree{}, fmt.Errorf("%s: %w", file, err)
	}
	// A tree from before the parts had files of their own states them in the manifest.
	if len(tree.stationAgentParts) > 0 {
		tree.Files["station-agent.yaml"] = StationAgentManifest(tree.Files["station-agent.yaml"], tree.stationAgentParts)
	}
	tree.Definitions = append(tree.Definitions, identityDefinitions()...)
	return tree, nil
}

func matched(pattern, name string) bool { ok, _ := path.Match(pattern, name); return ok }

// read takes what the tree's file name is to the release: its catalog item, pinned images, compose file, the
// parts of station-agent.yaml, definitions, or a recorded file as it is; other files are skipped.
func (tree *Tree) read(name string, file io.Reader) error {
	matches := func(pattern string) bool { return matched(pattern, name) }
	recorded, isRecorded := recordedFiles[name]
	agentPart := strings.TrimPrefix(name, stationDeployDirectory)
	_, isAgentPart := StationAgentParts[agentPart]
	take := func(string, []byte) error { return nil }
	switch {
	case name == composeFile:
		take = func(_ string, data []byte) error { tree.Compose = string(data); return nil }
	case name == pinnedFile:
		take = tree.readPinned
	case isAgentPart:
		take = func(_ string, data []byte) error { tree.stationAgentParts[agentPart] = string(data); return nil }
	case slices.ContainsFunc(catalogFiles, matches):
		take = tree.readCatalogItem
	case slices.ContainsFunc(definitionFiles, matches):
		take = readDefinitions(&tree.Definitions)
	case slices.ContainsFunc(memberDefinitionFiles, matches):
		take = readDefinitions(&tree.MemberDefinitions)
	case !isRecorded:
		return nil
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	if isRecorded {
		tree.Files[recorded] = string(data)
	}
	return take(name, data)
}

// readDefinitions reads a file of definitions into the ones there are.
func readDefinitions(into *[]*unstructured.Unstructured) func(name string, data []byte) error {
	return func(name string, data []byte) error {
		parsed, err := declared.Definitions(name, data)
		*into = append(*into, parsed...)
		return err
	}
}

func (tree *Tree) readCatalogItem(name string, data []byte) error {
	var item struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := yaml.Unmarshal(data, &item); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, exists := tree.AddonVersions[item.Name]; exists {
		return fmt.Errorf("%s: duplicate addon %q", name, item.Name)
	}
	tree.AddonVersions[item.Name] = item.Version
	return nil
}

func (tree *Tree) readPinned(name string, data []byte) error {
	if err := yaml.UnmarshalStrict(data, &tree.Pinned); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for component, image := range tree.Pinned.Images {
		if !strings.Contains(image, "@sha256:") {
			return fmt.Errorf("%s: image %s is not named by its digest", name, component)
		}
	}
	return nil
}
