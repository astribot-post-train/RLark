package release

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DesireRecorded takes the run to the state in a file, which a run recorded before it changed anything.
func (r *Run) DesireRecorded(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	r.Name = "to-" + strings.TrimSuffix(filepath.Base(file), ".json")
	if err := json.Unmarshal(data, &r.Desired); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// DesireRelease takes the run to the release over what is installed with, going forward, the definitions of the
// release's RLark tree (treePath).
func (r *Run) DesireRelease(ctx context.Context, rel Release, treePath string) error {
	installed, err := r.Site.Installed(ctx)
	if err != nil {
		return err
	}
	environment := r.Site.Environment
	r.Desired = environment.Desired(rel, installed)
	r.Images = environment.SiteImages(rel)
	r.Name = rel.Name
	if r.Back {
		return nil
	}
	tree, err := ReadTree(treePath)
	if err != nil {
		return err
	}
	if tree.Commit != rel.Source.RLark {
		return fmt.Errorf("%s is the tree of %s; release %s is built from %s", treePath, tree.Commit, rel.Name, rel.Source.RLark)
	}
	r.Tree = &tree
	r.Desired.Compose = environment.Compose(tree, rel)
	r.Desired.Record, err = CurrentRelease(environment, rel, tree)
	return err
}
