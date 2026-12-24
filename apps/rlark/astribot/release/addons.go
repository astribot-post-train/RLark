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
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// addonChanges are the Addons to install, and the versions and values that differ in those installed. Values the
// release does not state stay as whoever installed the Addon set them.
func (r *Run) addonChanges(_ context.Context, current State) ([]Change, error) {
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		now := current.Clusters[name].Addons
		for _, addon := range slices.Sorted(maps.Keys(r.Desired.Clusters[name].Addons)) {
			want := r.Desired.Clusters[name].Addons[addon]
			was, installed := now[addon]
			if !installed {
				changes = append(changes, Change{What: name + "/" + addon, To: "install " + want.Version})
				continue
			}
			changed(name+"/"+addon+" version", was.Version, want.Version, &changes)
			for _, key := range slices.Sorted(maps.Keys(want.Values)) {
				changed(name+"/"+addon+" "+key, was.Values[key], want.Values[key], &changes)
			}
		}
	}
	return changes, nil
}

// Merged is the Addon as it is to be written: its values as they are, with those stated taking their stated value.
func Merged(current, stated AddonState) AddonState {
	values := maps.Clone(current.Values)
	if values == nil {
		values = map[string]string{}
	}
	maps.Copy(values, stated.Values)
	return AddonState{Version: stated.Version, Values: values}
}

// putAddons writes the Addons that are not as stated, and waits for each before the next: one others pull through (a
// site's cache) is ready before they are written.
func (r *Run) putAddons(ctx context.Context, current State) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		leaseHeld := r.memberLease(cluster)
		for _, name := range addonOrder(r.Desired.Clusters[cluster].Addons, r.Desired) {
			id := cluster + "/" + name
			was, installed := current.Clusters[cluster].Addons[name]
			want := r.Desired.Clusters[cluster].Addons[name]
			asStated := was.Version == want.Version && maps.Equal(was.Values, Merged(was, want).Values)
			if installed && asStated {
				continue
			}
			if err := r.retryWrite(ctx, func() error {
				if err := leaseHeld(ctx); err != nil {
					return err
				}
				return r.Site.PutAddon(ctx, cluster, name, want, !installed)
			}); err != nil {
				return err
			}
			if was.Version != want.Version {
				r.progress.addonVersions[id] = want.Version
			}
			delete(r.progress.notAwaitedUntilWritten, id)
			if !r.progress.awaits(id) {
				continue
			}
			if err := r.wait(ctx, "addons: "+id, r.Timeout, func() (string, error) { return r.addonSettled(ctx, cluster, name) }); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		}
	}
	return nil
}

// PutAddon writes an Addon at the version and values stated, over the values it has now. As when the Gateway writes
// one, its Package is published first and its required values must be there.
func (s *Site) PutAddon(ctx context.Context, cluster, name string, stated AddonState, install bool) error {
	managed, err := observe.ReadCluster(ctx, s.Management, cluster)
	if err != nil {
		return err
	}
	namespace := managed.Spec.AgentNamespace
	client := s.Management.Resource(stationresource.RLarkAddonGVR).Namespace(namespace)
	object := rlark.Addon{TypeMeta: metav1.TypeMeta{APIVersion: stationresource.RLarkAddonGVR.GroupVersion().String(), Kind: "Addon"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}, Spec: rlark.AddonSpec{AddonName: name}}
	if !install {
		if object, err = typedobject.Get[rlark.Addon](ctx, client, name); err != nil {
			return err
		}
	}
	meta, err := addons.Publish(ctx, s.Core.CoreV1().ConfigMaps(namespace), namespace, object.Spec.AddonName, stated.Version)
	if errors.Is(err, addons.ErrNotInCatalog) || errors.Is(err, addons.ErrPublishedOtherwise) {
		return fmt.Errorf("%s/%s: %w: %w", cluster, name, ErrRefused, err)
	}
	if err != nil {
		return err
	}
	values := Merged(AddonState{Values: object.Spec.Values}, stated).Values
	if missing := addons.MissingRequired(meta, values); len(missing) > 0 {
		return fmt.Errorf("%s/%s: %w: required parameters are missing: %v", cluster, name, ErrRefused, missing)
	}
	object.Spec.Version, object.Spec.Values = meta.Version, values
	write := typedobject.Update[rlark.Addon]
	if install {
		write = typedobject.Create[rlark.Addon]
	}
	_, err = write(ctx, client, &object)
	return err
}

// addonOrder is the order Addons are written in, each after those the release names in AddonsAfter.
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

// keepNotReadyAddons sets the Addons the run does not wait for: those not Ready before it. They are kept in the file at
// path until a run is done, and a run after one that stopped reads them there, because an Addon the stopped run wrote
// must be waited for though it is not Ready now.
//
// A run back also skips what is not Ready now, until it writes it: an Addon the new agents broke recovers only once
// the agents are taken back, which is a later stage.
func (r *Run) keepNotReadyAddons(path string, baseline observe.Snapshot) error {
	kept, err := r.keptByStoppedRun(path)
	if err != nil {
		return err
	}
	goesOn := kept != nil
	if goesOn && !r.Back {
		r.progress.notAwaited = kept
		return nil
	}
	notReady := []string{}
	for _, id := range slices.Sorted(maps.Keys(baseline.Addons)) {
		if baseline.Addons[id].Phase != "Ready" && !slices.Contains(kept, id) {
			notReady = append(notReady, id)
		}
	}
	r.log.printf("Addons not Ready before this run, which it does not wait for: %v", slices.Concat(kept, notReady))
	if r.Back {
		r.progress.notAwaited = kept
		for _, id := range notReady {
			r.progress.notAwaitedUntilWritten[id] = true
		}
	} else {
		r.progress.notAwaited = notReady
	}
	if goesOn {
		return nil
	}
	data, err := json.Marshal(notReady)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// keptByStoppedRun is the list the run before kept at path, nil where that run was done.
func (r *Run) keptByStoppedRun(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.log.printf("a run before this one was not done; not Ready before it: %s (%s)", data, path)
	var kept []string
	err = json.Unmarshal(data, &kept)
	return kept, err
}

// addonsLeft are the stated Addons the run waits for that are not yet ready at their version.
func (r *Run) addonsLeft(ctx context.Context, _ observe.Snapshot) ([]string, error) {
	var left []string
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters[cluster].Addons)) {
			id := cluster + "/" + name
			if !r.progress.awaits(id) {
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
	managed, err := observe.ReadCluster(ctx, r.Site.Management, cluster)
	if err != nil {
		return "", err
	}
	addon, err := typedobject.Get[rlark.Addon](ctx, r.Site.Management.Resource(stationresource.RLarkAddonGVR).Namespace(managed.Spec.AgentNamespace), name)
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
