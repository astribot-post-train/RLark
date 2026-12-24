package release

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The record of the release a site runs, in its management plane: what a cluster made after it is given (the
// Gateway makes a cluster with these versions and refuses to while there is none). A run writes it when it is done;
// a run back writes back the one there was before.
const (
	// RecordNamespace and RecordName are where the record is: the Gateway reads it there.
	RecordNamespace = "rlark-system"
	RecordName      = "rlark-release-current"
)

// RecordedAddon is an Addon in the record's addons.json.
type RecordedAddon struct {
	Version string            `json:"version"`
	Values  map[string]string `json:"values,omitempty"`
}

// CurrentRelease is the record of release r built from tree, as environment e runs it: its name and commit, its
// images (component -> image), the registry its images are named by, every Addon of the tree's catalog with its
// version there and the values the release gives it (rendered), and the tree's recordedFiles as they are.
func CurrentRelease(e Environment, r Release, tree Tree) (map[string]string, error) {
	images, err := json.Marshal(r.Images)
	if err != nil {
		return nil, err
	}
	catalog := map[string]RecordedAddon{}
	for name, version := range tree.AddonVersions {
		values, err := r.render(r.Addons[name].Values)
		if err != nil {
			return nil, fmt.Errorf("Addon %s: %w", name, err)
		}
		catalog[name] = RecordedAddon{Version: version, Values: values}
	}
	addonVersions, err := json.Marshal(catalog)
	if err != nil {
		return nil, err
	}
	record := map[string]string{"release": r.Name, "commit": tree.Commit, "registry": e.Registry.Name, "images.json": string(images), "addons.json": string(addonVersions)}
	maps.Copy(record, tree.Files)
	return record, nil
}

func readRecord(ctx context.Context, core kubernetes.Interface) (map[string]string, error) {
	current, err := core.CoreV1().ConfigMaps(RecordNamespace).Get(ctx, RecordName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return current.Data, nil
}

func writeRecord(ctx context.Context, core kubernetes.Interface, record map[string]string) error {
	current := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: RecordNamespace, Name: RecordName}, Data: record}
	if err := identity.CreateNamespace(ctx, core, RecordNamespace); err != nil {
		return err
	}
	return identity.Upsert(ctx, core.CoreV1().ConfigMaps(RecordNamespace), current, func(current *corev1.ConfigMap) { current.Data = record })
}

// record writes the record of the release the site now runs (CurrentRelease), which a run without a tree does not
// state: it leaves the one there is.
func (r *Run) record(ctx context.Context, before State) error {
	switch {
	case r.Desired.Record == nil:
		r.log.printf("the record %s/%s is left as it is: the run has no tree", RecordNamespace, RecordName)
		return nil
	case maps.Equal(before.Record, r.Desired.Record):
		return nil
	}
	if err := writeRecord(ctx, r.Site.Core, r.Desired.Record); err != nil {
		return fmt.Errorf("the record %s/%s: %w", RecordNamespace, RecordName, err)
	}
	r.log.printf("the record %s/%s is release %s", RecordNamespace, RecordName, r.Desired.Record["release"])
	return nil
}
