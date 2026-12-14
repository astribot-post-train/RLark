package release

import (
	"context"
	"fmt"
	"maps"
	"slices"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func (r *Run) putAddons(ctx context.Context, current State) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		for _, name := range addonOrder(r.Desired.Clusters[cluster].Addons, r.Desired) {
			was, installed := current.Clusters[cluster].Addons[name]
			want := Merged(was, r.Desired.Clusters[cluster].Addons[name])
			if installed && was.Version == want.Version && maps.Equal(was.Values, want.Values) {
				continue
			}
			if err := r.retryWrite(ctx, func() error {
				if err := r.checkMemberLease(ctx, cluster); err != nil {
					return err
				}
				return r.Site.PutAddon(ctx, cluster, name, want, !installed)
			}); err != nil {
				return err
			}
			if was.Version != want.Version {
				if r.addonVersions == nil {
					r.addonVersions = map[string]string{}
				}
				r.addonVersions[cluster+"/"+name] = want.Version
			}
			// An Addon others pull through (a site's cache) is ready before the next is written.
			if err := r.wait(ctx, "addons: "+cluster+"/"+name, r.Timeout, func() (string, error) { return r.addonSettled(ctx, cluster, name) }); err != nil {
				return fmt.Errorf("%s/%s: %w", cluster, name, err)
			}
		}
	}
	return nil
}

// addonOrder is the order Addons are written in: one a release says comes
// after another is written after it.
func addonOrder(installed map[string]AddonState, desired State) []string {
	names := slices.Sorted(maps.Keys(installed))
	var ordered []string
	placed := map[string]bool{}
	for len(ordered) < len(names) {
		for _, name := range names {
			if placed[name] || slices.ContainsFunc(desired.AddonsAfter[name], func(before string) bool { _, has := installed[before]; return has && !placed[before] }) {
				continue
			}
			placed[name] = true
			ordered = append(ordered, name)
		}
	}
	return ordered
}

// addonsLeft are the stated Addons not yet ready at their version; one that was not Ready before the run (some sit in
// Installing on a good day) is not waited for.
func (r *Run) addonsLeft(ctx context.Context, baseline Snapshot) ([]string, error) {
	var left []string
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters[cluster].Addons)) {
			if was, found := baseline.Addons[cluster+"/"+name]; found && was.Phase != "Ready" {
				continue
			}
			reading, err := r.addonSettled(ctx, cluster, name)
			if err != nil {
				return nil, err
			}
			if reading != "" {
				left = append(left, cluster+"/"+name+": "+reading)
			}
		}
	}
	return left, nil
}

func (r *Run) addonSettled(ctx context.Context, cluster, name string) (string, error) {
	managed, err := readCluster(ctx, r.Site.Management, cluster)
	if err != nil {
		return "", err
	}
	object, err := r.Site.Management.Resource(addonGVR).Namespace(managed.Spec.AgentNamespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	var addon rlark.Addon
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &addon); err != nil {
		return "", err
	}
	switch {
	case addon.Status.ObservedGeneration < addon.Generation:
		return fmt.Sprintf("generation %d not yet observed (%d)", addon.Generation, addon.Status.ObservedGeneration), nil
	case addon.Status.Phase != rlark.AddonPhaseReady:
		return fmt.Sprintf("%s %s", addon.Status.Phase, addon.Status.Message), nil
	}
	return "", nil
}
