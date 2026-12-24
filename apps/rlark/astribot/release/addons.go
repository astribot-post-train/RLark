package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// putAddons writes the Addons that are not as stated, and waits for each before the next: one others pull through (a
// site's cache) is ready before they are written.
func (r *Run) putAddons(ctx context.Context, current State) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		for _, name := range addonOrder(r.Desired.Clusters[cluster].Addons, r.Desired) {
			id := cluster + "/" + name
			was, installed := current.Clusters[cluster].Addons[name]
			want := r.Desired.Clusters[cluster].Addons[name]
			if installed && was.Version == want.Version && maps.Equal(was.Values, Merged(was, want).Values) {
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
				r.progress.addonVersions[id] = want.Version
			}
			if r.Back && !slices.Contains(r.progress.notReadyBefore, id) {
				r.progress.notReadyAddons = slices.DeleteFunc(r.progress.notReadyAddons, func(other string) bool { return other == id })
			}
			if slices.Contains(r.progress.notReadyAddons, id) {
				continue
			}
			if err := r.wait(ctx, "addons: "+id, r.Timeout, func() (string, error) { return r.addonSettled(ctx, cluster, name) }); err != nil {
				return fmt.Errorf("%s: %w", id, err)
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
			waits := slices.ContainsFunc(desired.AddonsAfter[name], func(before string) bool {
				_, has := installed[before]
				return has && !placed[before]
			})
			if placed[name] || waits {
				continue
			}
			placed[name] = true
			ordered = append(ordered, name)
		}
	}
	return ordered
}

// keepNotReadyAddons sets the Addons the run does not wait for, those not Ready before it (some sit in Installing on a
// good day), and keeps them in the file at path until a run is done. A run that goes on from one that stopped takes
// that one's instead: it still waits for what the other wrote, which its own baseline shows not Ready.
//
// A run back adds what is not Ready before it: an Addon the new agents broke comes up only once they are taken back,
// stages after the Addons' own. One it writes itself it waits for (putAddons).
func (r *Run) keepNotReadyAddons(path string, baseline Snapshot) error {
	before, goesOn, err := r.readNotReadyAddons(path)
	if err != nil {
		return err
	}
	r.progress.notReadyAddons = before
	if goesOn && !r.Back {
		return nil
	}
	r.progress.notReadyBefore = slices.Clone(before)
	for _, id := range slices.Sorted(maps.Keys(baseline.Addons)) {
		if baseline.Addons[id].Phase != "Ready" && !slices.Contains(before, id) {
			r.progress.notReadyAddons = append(r.progress.notReadyAddons, id)
		}
	}
	r.log.printf("Addons not Ready before this run, which it does not wait for: %v", r.progress.notReadyAddons)
	if goesOn {
		return nil
	}
	data, err := json.Marshal(r.progress.notReadyAddons)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// readNotReadyAddons reads the list a run that stopped left at path; goesOn is false where none did.
func (r *Run) readNotReadyAddons(path string) (before []string, goesOn bool, err error) {
	kept, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	r.log.printf("a run before this one was not done; not Ready before it: %s (%s)", kept, path)
	err = json.Unmarshal(kept, &before)
	return before, true, err
}

// addonsLeft are the stated Addons not yet ready at their version, but notReadyAddons.
func (r *Run) addonsLeft(ctx context.Context, _ Snapshot) ([]string, error) {
	var left []string
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters[cluster].Addons)) {
			id := cluster + "/" + name
			if slices.Contains(r.progress.notReadyAddons, id) {
				continue
			}
			reading, err := r.addonSettled(ctx, cluster, name)
			if err != nil {
				return nil, err
			}
			if reading != "" {
				left = append(left, id+": "+reading)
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
	addon, err := get[rlark.Addon](ctx, r.Site.Management.Resource(addonGVR).Namespace(managed.Spec.AgentNamespace), name)
	if err != nil {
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
