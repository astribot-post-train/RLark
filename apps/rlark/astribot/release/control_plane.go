package release

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/controlplane"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
)

// planeDesired is the desired state with the control plane's definitions: the hash of each service's definition by
// the stated compose file and values (the machine's own where none are stated) and the service's stated image.
func (r *Run) planeDesired(ctx context.Context, current State) (State, error) {
	desired := r.Desired
	hashes, err := r.Site.Plane.Hashes(ctx, *cmp.Or(desired.Compose, current.Compose), desired.ControlPlane)
	if err != nil {
		return State{}, err
	}
	desired.ControlPlaneConfig = hashes
	return desired, nil
}

// composeChanges are the compose file and values, which the gateway's stage writes whichever service of it a run
// starts first.
func (r *Run) composeChanges(_ context.Context, current State) ([]Change, error) {
	if r.Desired.Compose == nil {
		return nil, nil
	}
	var changes []Change
	changed("gateway", "control plane compose file", registry.Digest([]byte(current.Compose.File)), registry.Digest([]byte(r.Desired.Compose.File)), &changes)
	variables := maps.Clone(current.Compose.Variables)
	maps.Copy(variables, r.Desired.Compose.Variables)
	for _, key := range slices.Sorted(maps.Keys(variables)) {
		changed("gateway", "control plane "+key, current.Compose.Variables[key], r.Desired.Compose.Variables[key], &changes)
	}
	return changes, nil
}

// serviceChanges are those of services whose image or definition is not as stated.
func (r *Run) serviceChanges(ctx context.Context, stage string, current State, services []string) ([]Change, error) {
	desired, err := r.planeDesired(ctx, current)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, service := range services {
		changedService(stage, service, current, desired, &changes)
	}
	return changes, nil
}

// changedService is a control plane service's image, and its definition where the image is the same.
func changedService(stage, service string, current, desired State, out *[]Change) {
	if from, to := current.ControlPlane[service], desired.ControlPlane[service]; !samePlaneImage(from, to) {
		*out = append(*out, Change{Stage: stage, What: service, From: from, To: to})
	} else if want := desired.ControlPlaneConfig[service]; want != "" {
		changed(stage, service+" definition", current.ControlPlaneConfig[service], want, out)
	}
}

// setPlane writes the stated compose file and values where the machine's differ (whichever of the control plane's
// stages a run comes to first: the gateway's going forward, the console's going back) and starts each
// of services anew whose image or definition is not as stated.
func (r *Run) setPlane(ctx context.Context, current State, services ...string) error {
	desired, err := r.planeDesired(ctx, current)
	if err != nil {
		return err
	}
	want, has := desired.Compose, current.Compose
	if want != nil && (want.File != has.File || !maps.Equal(want.Variables, has.Variables)) {
		if err := r.Site.Plane.Write(ctx, *want); err != nil {
			return err
		}
		r.log.printf("control plane: compose file and values written")
	}
	for _, service := range services {
		sameDefinition := current.ControlPlaneConfig[service] == desired.ControlPlaneConfig[service]
		if sameDefinition && samePlaneImage(current.ControlPlane[service], desired.ControlPlane[service]) {
			continue
		}
		if err := r.Site.Plane.Set(ctx, service, desired.ControlPlane[service]); err != nil {
			return err
		}
	}
	return nil
}

// prewarm pulls the control plane's images onto its machine, by the names it pulls them by: one that is not there
// stops the run before anything changes.
func (r *Run) prewarm(ctx context.Context, current State) error {
	for _, service := range slices.Sorted(maps.Keys(r.Desired.ControlPlane)) {
		if image := r.Desired.ControlPlane[service]; !samePlaneImage(current.ControlPlane[service], image) {
			if err := r.Site.Plane.Pull(ctx, image); err != nil {
				return fmt.Errorf("%s: %w (the image is to be where the control plane's machine pulls it, environment controlPlane.images)", service, err)
			}
			r.log.printf("prewarm: %s pulled onto the control plane's machine", short(image))
		}
	}
	return nil
}

// operatorPreflight verifies, before the console starts with a station operator signing key, that every member
// authorizes the station operator.
func (r *Run) operatorPreflight(ctx context.Context, current State) error {
	if cmp.Or(r.Desired.Compose, current.Compose).Variables["STATION_OPERATOR_SIGNING_KEY"] == "" {
		return nil
	}
	if err := r.Site.VerifyStationOperator(ctx); err != nil {
		return fmt.Errorf("station operator authorization preflight: %w", err)
	}
	return nil
}

// layInstaller lays down the installer before Station API starts: it, and its controller after it, start with the one
// their definition names.
func (r *Run) layInstaller(ctx context.Context, current State) error {
	installer := cmp.Or(r.Desired.Compose, current.Compose).Variables[controlplane.InstallerVariable]
	var err error
	if r.progress.installerSum, err = r.Site.Station.Put(ctx, installer); err != nil {
		return fmt.Errorf("lay down the installer %s: %w", short(installer), err)
	}
	r.log.printf("station-api: installer %s, SHA-256 %s", short(installer), r.progress.installerSum)
	return nil
}

// stationAPIReady is what keeps Station API from being ready and from serving the installer laid down.
func (r *Run) stationAPIReady(ctx context.Context, _ observe.Snapshot) ([]string, error) {
	if err := r.Site.Station.Ready(ctx, controlplane.StationAPI); err != nil {
		return []string{controlplane.StationAPI + ": " + err.Error()}, nil
	}
	served, err := r.Site.Station.Served(ctx)
	if err != nil {
		return []string{"Station API: " + err.Error()}, nil
	}
	if served != r.progress.installerSum {
		return []string{fmt.Sprintf("Station API serves an installer of SHA-256 %s, not %s", served[:12], r.progress.installerSum[:12])}, nil
	}
	return nil, nil
}

// controllerReady is what keeps Station's controller from being ready.
func (r *Run) controllerReady(ctx context.Context, _ observe.Snapshot) ([]string, error) {
	if err := r.Site.Station.Ready(ctx, controlplane.StationController); err != nil {
		return []string{controlplane.StationController + ": " + err.Error()}, nil
	}
	return nil, nil
}
