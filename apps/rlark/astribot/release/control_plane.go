package release

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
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
	if err := verifyStationOperatorMembers(ctx, r.Site.Management, r.Site.Core); err != nil {
		return fmt.Errorf("station operator authorization preflight: %w", err)
	}
	return nil
}

// layInstaller lays down the installer before Station API starts: it, and its controller after it, start with the one
// their definition names.
func (r *Run) layInstaller(ctx context.Context, current State) error {
	installer := cmp.Or(r.Desired.Compose, current.Compose).Variables[installerVariable]
	var err error
	if r.progress.installerSum, err = r.Site.Station.Put(ctx, installer); err != nil {
		return fmt.Errorf("lay down the installer %s: %w", short(installer), err)
	}
	r.log.printf("station-api: installer %s, SHA-256 %s", short(installer), r.progress.installerSum)
	return nil
}

// stationAPIReady is what keeps Station API from being ready and from serving the stated installer, which a run that
// finds the service as stated has not laid down itself.
func (r *Run) stationAPIReady(ctx context.Context, _ Snapshot) ([]string, error) {
	if err := r.Site.Station.Ready(ctx, stationAPI); err != nil {
		return []string{stationAPI + ": " + err.Error()}, nil
	}
	if r.progress.installerSum == "" {
		compose, err := r.Site.Plane.Compose(ctx)
		if err != nil {
			return nil, err
		}
		if err := r.layInstaller(ctx, State{Compose: compose}); err != nil {
			return nil, err
		}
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
func (r *Run) controllerReady(ctx context.Context, _ Snapshot) ([]string, error) {
	if err := r.Site.Station.Ready(ctx, stationController); err != nil {
		return []string{stationController + ": " + err.Error()}, nil
	}
	return nil, nil
}
