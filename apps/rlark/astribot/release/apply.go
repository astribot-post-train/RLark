package release

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Run is one convergence of a site to a desired state.
type Run struct {
	Site    *Site
	Desired State
	// Tree is the release's source; nil when the run goes back, which leaves
	// the definitions as they are (they only ever add optional fields).
	Tree *Tree
	// Back walks the stages in reverse: the Server before the agents.
	Back   bool
	DryRun bool
	// Name is what the run is called in its records and its lease.
	Name string
	// Timeout is how long a stage may take to settle; Poll how often it is read.
	Timeout, Poll time.Duration
	// RollbackCommand is printed with the record of the state before the run.
	RollbackCommand func(before string) string
	Out             io.Writer

	log logTo
	// Images are the images the images stage copies into the site's registry (Environment.SiteImages: the release's
	// but the installer, and the installer's base); none for a run that goes back to a recorded state.
	Images []string

	// installerSum is the SHA-256 of the installer this run laid down, which the station-api stage reads back.
	installerSum string
	// addonVersions are the Addons ("<cluster>/<addon>") whose version this run has written, and the version: the
	// checks of every later stage, which compare with the baseline taken before the run, take an Addon at that
	// version as the run made it (going back, addons is the first stage, and the agents' stages come after it).
	addonVersions map[string]string
	// notReadyAddons are the Addons ("<cluster>/<addon>") that were not Ready before the run, or before the one that
	// stopped and this one goes on from: some sit in Installing on a good day, and none of them is waited for. Going
	// back adds those not Ready before this run, until it writes one: what it takes back must come up.
	notReadyAddons []string
	// notReadyBefore are those of a run going back that were not Ready before the run it takes back.
	notReadyBefore []string
	memberGuards   map[string]*clusterupgrade.Guard
	stockDeferred  map[string]string
}

// StageError is a run stopped at a stage, with what it read there.
type StageError struct {
	Stage   string
	Reading string
	Before  string
}

func (e *StageError) Error() string {
	return fmt.Sprintf("stopped at stage %s: %s", e.Stage, e.Reading)
}

// Stages are the stages of a run in the order it walks them.
func (r *Run) Stages() ([]Stage, error) {
	stages, err := LoadStages(StagesYAML)
	if err != nil {
		return nil, err
	}
	if !r.Back {
		return stages, nil
	}
	back := slices.DeleteFunc(slices.Clone(stages), func(stage Stage) bool { return !stage.Back })
	slices.Reverse(back)
	return back, nil
}

// Plan is every change of every stage, in order.
func (r *Run) Plan(ctx context.Context, current State) ([]Change, error) {
	stages, err := r.Stages()
	if err != nil {
		return nil, err
	}
	// A record given with --to can name a cluster removed since the run that wrote it.
	for name := range r.Desired.Clusters {
		if _, found := current.Clusters[name]; !found {
			return nil, fmt.Errorf("the desired state names cluster %s, which the site does not have", name)
		}
	}
	var all []Change
	for _, stage := range stages {
		changes, err := r.changes(ctx, stage.Name, current)
		if err != nil {
			return nil, err
		}
		all = append(all, changes...)
	}
	return all, nil
}

// changes are what the stage changes: read from the site, or the difference of the state with the desired one.
func (r *Run) changes(ctx context.Context, stage string, current State) ([]Change, error) {
	kind := stageKinds[stage]
	if kind.changes != nil {
		return kind.changes(r, ctx, current)
	}
	desired := r.Desired
	if len(kind.services) > 0 {
		var err error
		if desired, err = r.planeDesired(ctx, current); err != nil {
			return nil, err
		}
	}
	return Changes(stage, current, desired), nil
}

// imageChanges are the run's images the site's registry lacks.
func (r *Run) imageChanges(ctx context.Context, _ State) ([]Change, error) {
	missing, err := r.missingImages(ctx)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, image := range missing {
		changes = append(changes, Change{Stage: "images", What: "site registry " + image.repository, To: image.digest})
	}
	return changes, nil
}

// treeDefinitionChanges are the tree's definitions the management plane and each member cluster do not hold as stated.
func (r *Run) treeDefinitionChanges(ctx context.Context, _ State) ([]Change, error) {
	if r.Tree == nil {
		return nil, nil
	}
	changes, err := definitionChanges(ctx, r.Site.Management, r.Tree.Definitions, "", r.Tree.Commit)
	if err != nil {
		return nil, err
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		member, err := definitionChanges(ctx, r.Site.MemberDefinitions[cluster], r.Tree.MemberDefinitions, cluster, r.Tree.Commit)
		if err != nil {
			return nil, err
		}
		changes = append(changes, member...)
	}
	return changes, nil
}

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
	if want := desired.Compose; want != nil && (want.File != current.Compose.File || !maps.Equal(want.Variables, current.Compose.Variables)) {
		if err := r.Site.Plane.Write(ctx, *want); err != nil {
			return err
		}
		r.log.printf("control plane: compose file and values written")
	}
	for _, service := range services {
		if samePlaneImage(current.ControlPlane[service], desired.ControlPlane[service]) && current.ControlPlaneConfig[service] == desired.ControlPlaneConfig[service] {
			continue
		}
		if err := r.Site.Plane.Set(ctx, service, desired.ControlPlane[service]); err != nil {
			return err
		}
	}
	return nil
}

// Apply walks the stages. It prints the plan; on a dry run it stops there.
// Otherwise it records the state before, holds the site's release lease and
// does each stage: what differs, then the reading back of what it changed
// and the stage's checks against the baseline until they hold or the stage
// times out. It stops at the first stage that does not settle.
func (r *Run) Apply(ctx context.Context) error {
	r.log = logTo{out: r.Out}
	current, err := r.Site.Read(ctx)
	if err != nil {
		return err
	}
	plan, err := r.Plan(ctx, current)
	if err != nil {
		return err
	}
	direction := "forward"
	if r.Back {
		direction = "back"
	}
	r.log.printf("release %s, %s, environment %s: %d changes, delisted and left out: %v", r.Name, direction, r.Site.Environment.Name, len(plan), r.Site.Delisted)
	for _, change := range plan {
		r.log.printf("  %s", change)
	}
	if err := r.printOutOfService(ctx); err != nil {
		return err
	}
	if r.DryRun {
		return nil
	}
	ctx, release, err := r.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	ctx, releaseMembers, err := r.holdMembers(ctx)
	if err != nil {
		return err
	}
	defer releaseMembers()
	// Use the lease-scoped context for every subsequent read and write. An empty plan is walked too: a run that
	// stopped may have written everything and left it not settled.
	return r.applyLocked(ctx)
}

func (r *Run) applyLocked(ctx context.Context) error {
	r.stockDeferred = map[string]string{}
	defer func() { r.stockDeferred = nil }()
	current, err := r.Site.Read(ctx)
	if err != nil {
		return err
	}

	before, record, err := r.recordBefore(current)
	if err != nil {
		return err
	}
	defer func() { _ = record.Close() }()

	baseline, err := Read(ctx, r.Site.Management, time.Now())
	if err != nil {
		return err
	}
	notReady := filepath.Join(r.Site.Environment.State, "not-ready-addons.json")
	if err := r.keepNotReadyAddons(notReady, baseline); err != nil {
		return err
	}
	stages, err := r.Stages()
	if err != nil {
		return err
	}
	for _, stage := range stages {
		if err := r.stage(ctx, stage, baseline); err != nil {
			// A lease lost cancels the work: the cause says which, and who holds it.
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				err = context.Cause(ctx)
			}
			// Whatever stopped it, the site may be between two states: where, and the way back.
			var stopped *StageError
			if !errors.As(err, &stopped) {
				stopped = &StageError{Stage: stage.Name, Reading: err.Error()}
			}
			stopped.Before = before
			r.log.printf("STOPPED at %s: %s", stopped.Stage, stopped.Reading)
			r.log.printf("to take the site back to how it was: %s", r.RollbackCommand(before))
			r.log.printf("to go on from here: the same command again (a stage that is as the release states is passed)")
			return stopped
		}
	}
	if err := os.Remove(notReady); err != nil {
		return err
	}
	if len(r.stockDeferred) > 0 {
		r.log.printf("release %s: stock upgrade configuration deferred on %d member(s)", r.Name, len(r.stockDeferred))
		for _, name := range slices.Sorted(maps.Keys(r.stockDeferred)) {
			r.log.printf("  %s: %s", name, r.stockDeferred[name])
		}
	} else {
		r.log.printf("release %s: every stage done, delisted and left out: %v", r.Name, r.Site.Delisted)
	}
	return r.record(ctx, current)
}

// recordBefore writes the state before the run, which a run back is taken to, and opens the run's log beside it.
func (r *Run) recordBefore(current State) (string, *os.File, error) {
	stamp := time.Now().UTC().Format("20060102-150405.000")
	if err := os.MkdirAll(r.Site.Environment.State, 0o700); err != nil {
		return "", nil, err
	}
	before := filepath.Join(r.Site.Environment.State, stamp+"-before.json")
	data, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(before, data, 0o600); err != nil {
		return "", nil, err
	}
	record, err := os.Create(filepath.Join(r.Site.Environment.State, stamp+"-"+r.Name+".log"))
	if err != nil {
		return "", nil, err
	}
	r.log.record = bufio.NewWriter(record)
	r.log.printf("the state before is recorded in %s", before)
	return before, record, nil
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

func (r *Run) stage(ctx context.Context, stage Stage, baseline Snapshot) error {
	started := time.Now()
	current, err := r.Site.Read(ctx)
	if err != nil {
		return err
	}
	changes, err := r.changes(ctx, stage.Name, current)
	if err != nil {
		return err
	}
	changes = slices.DeleteFunc(changes, func(change Change) bool {
		if change.DeferredReason == "" {
			return false
		}
		r.log.printf("%s", change)
		return true
	})
	if !stageKinds[stage.Name].always && len(changes) == 0 {
		// As stated is not yet done: a run that stopped here left what it wrote, which may not have come up.
		reading, err := r.settled(ctx, stage, baseline)
		if err == nil && reading == "" {
			r.log.printf("%s: as the release states, nothing to do", stage.Name)
			return nil
		}
		r.log.printf("%s: as the release states but not settled (%s): done again", stage.Name, cmp.Or(reading, fmt.Sprint(err)))
	}
	for _, gate := range stage.Gate {
		// A gate with a level is for documents of a level the site does not have yet: a member that is off for long
		// and states none holds up only the release that raises it.
		if gate.Level > 0 {
			running, err := r.Site.Station.DocumentLevel(ctx)
			if err != nil {
				r.log.printf("%s: the running controller does not say its document level (%v): gate %s is read", stage.Name, err, gate)
			} else if running >= gate.Level {
				r.log.printf("%s: gate %s passed: the running controller already writes level %d", stage.Name, gate, running)
				continue
			}
		}
		snapshot, err := Read(ctx, r.Site.Management, time.Now())
		if err != nil {
			return err
		}
		if result := gate.Verify(baseline, snapshot, r.addonVersions); !result.OK {
			return &StageError{Stage: stage.Name, Reading: "gate " + gate.String() + ": " + result.Reading}
		}
	}
	podsBefore, err := r.Site.Pods(ctx)
	if err != nil {
		return err
	}
	r.log.printf("%s: %d changes", stage.Name, len(changes))
	if err := r.act(ctx, stage.Name, current); err != nil {
		return err
	}
	// A reading that fails (a component this stage started anew is not answering yet) is read again.
	if err := r.wait(ctx, stage.Name, r.Timeout*time.Duration(max(stage.TimeoutFactor, 1)), func() (string, error) {
		reading, err := r.settled(ctx, stage, baseline)
		if err != nil {
			return err.Error(), nil
		}
		return reading, nil
	}); err != nil {
		return err
	}
	return r.checkRecreated(ctx, stage, current, podsBefore, started)
}

// checkRecreated logs the Pods made anew since before and fails for those that took the place of another, of an owner
// the stage does not replace. What only gained Pods meanwhile, such as a Run submitted during the stage, stops nothing.
func (r *Run) checkRecreated(ctx context.Context, stage Stage, current State, before map[string]podOwner, started time.Time) error {
	after, err := r.Site.Pods(ctx)
	if err != nil {
		return err
	}
	recreated := map[string]int{}
	for uid, owner := range after {
		if _, was := before[uid]; !was {
			recreated[owner.name]++
		}
	}
	replaced := map[string]bool{}
	for uid, owner := range before {
		if _, stays := after[uid]; !stays || owner.surges {
			replaced[owner.name] = true
		}
	}
	// The cluster agents' Deployments are named as each was when it was installed.
	recreates := slices.Clone(stage.Recreates)
	if stage.Name == "cluster-agents" {
		for _, cluster := range current.Clusters {
			recreates = append(recreates, agentNamespace+"/"+cluster.AgentDeployment)
		}
	}
	var made, unexpected []string
	for _, owner := range slices.Sorted(maps.Keys(recreated)) {
		made = append(made, fmt.Sprintf("%s(%d)", owner, recreated[owner]))
		_, namespaced, _ := strings.Cut(owner, " ")
		if replaced[owner] && !slices.ContainsFunc(recreates, func(pattern string) bool { matched, _ := path.Match(pattern, namespaced); return matched }) {
			unexpected = append(unexpected, owner)
		}
	}
	r.log.printf("%s: done in %s; Pods made anew: %s", stage.Name, time.Since(started).Round(time.Second), strings.Join(append(made, "none")[:max(len(made), 1)], " "))
	if len(unexpected) > 0 {
		return errors.New("Pods were made anew that this stage does not replace: " + strings.Join(unexpected, ", "))
	}
	return nil
}

// act changes what the stage changes, nothing else: its own writes, then the control plane's services it starts anew.
func (r *Run) act(ctx context.Context, stage string, current State) error {
	kind := stageKinds[stage]
	if kind.act != nil {
		if err := kind.act(r, ctx, current); err != nil {
			return err
		}
	}
	if len(kind.services) == 0 {
		return nil
	}
	return r.setPlane(ctx, current, kind.services...)
}

// operatorPreflight verifies, before the console starts with a station operator signing key, that every member
// authorizes the station operator.
func (r *Run) operatorPreflight(ctx context.Context, current State) error {
	if compose := cmp.Or(r.Desired.Compose, current.Compose); compose == nil || compose.Variables["STATION_OPERATOR_SIGNING_KEY"] == "" {
		return nil
	}
	if err := verifyStationOperatorMembers(ctx, r.Site.Management, r.Site.Core); err != nil {
		return fmt.Errorf("station operator authorization preflight: %w", err)
	}
	return nil
}

func (r *Run) copyImages(ctx context.Context, _ State) error {
	missing, err := r.missingImages(ctx)
	if err != nil {
		return err
	}
	for _, image := range missing {
		if _, err := r.Site.Registry.Copy(ctx, r.Site.SiteRegistry, image.repository, image.digest, image.repository, ""); err != nil {
			return fmt.Errorf("%s@%s: %w", image.repository, image.digest, err)
		}
		r.log.printf("images: %s@%s copied into the site's registry", image.repository, short(image.digest))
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

func (r *Run) applyTreeDefinitions(ctx context.Context, _ State) error {
	if err := applyDefinitions(ctx, r.Site.Management, r.Tree.Definitions, "", nil); err != nil {
		return err
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		if err := applyDefinitions(ctx, r.Site.MemberDefinitions[cluster], r.Tree.MemberDefinitions, cluster, r.memberLease(cluster)); err != nil {
			return err
		}
	}
	return nil
}

// layInstaller lays down the installer before Station API starts: it, and its controller after it, start with the one
// their definition names.
func (r *Run) layInstaller(ctx context.Context, current State) error {
	installer := cmp.Or(r.Desired.Compose, current.Compose).Variables[installerVariable]
	var err error
	if r.installerSum, err = r.Site.Station.Put(ctx, installer); err != nil {
		return fmt.Errorf("lay down the installer %s: %w", short(installer), err)
	}
	r.log.printf("station-api: installer %s, SHA-256 %s", short(installer), r.installerSum)
	return nil
}

// retryWrite writes until the management plane takes it: a write that conflicts with another (the object
// changed meanwhile) or meets the plane busy or unreachable is asked again until the stage's time is up; one it
// refuses (ErrRefused, forbidden, invalid, absent) is not.
func (r *Run) retryWrite(ctx context.Context, write func() error) error {
	return r.wait(ctx, "a write", r.Timeout, func() (string, error) {
		err := write()
		switch {
		case err == nil:
			return "", nil
		case errors.Is(err, ErrRefused), errors.Is(err, nodeagent.ErrImageDeclarationChanged), apierrors.IsForbidden(err), apierrors.IsInvalid(err), apierrors.IsNotFound(err),
			apierrors.IsBadRequest(err), apierrors.IsUnauthorized(err), apierrors.IsAlreadyExists(err):
			return "", err
		}
		return err.Error(), nil
	})
}

// wait reads until reading says nothing is left or the time is up, saying what it waits for (what: …) each time that
// changes: a stage that takes long says why.
func (r *Run) wait(ctx context.Context, what string, timeout time.Duration, reading func() (string, error)) error {
	deadline := time.Now().Add(timeout)
	waiting := ""
	for {
		left, err := reading()
		if err != nil {
			return err
		}
		if left == "" {
			return nil
		}
		if left != waiting {
			r.log.printf("%s: waiting (until %s): %s", what, deadline.Format(time.TimeOnly), left)
			waiting = left
		}
		if time.Now().After(deadline) {
			return errors.New(left)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(r.Poll):
		}
	}
}

// settled reads back what the stage changed and runs its checks; it says
// what is not yet so, nothing when everything is.
func (r *Run) settled(ctx context.Context, stage Stage, baseline Snapshot) (string, error) {
	kind := stageKinds[stage.Name]
	var left []string
	if !kind.always {
		current, err := r.Site.Read(ctx)
		if err != nil {
			return "", err
		}
		changes, err := r.changes(ctx, stage.Name, current)
		if err != nil {
			return "", err
		}
		for _, change := range changes {
			if change.DeferredReason == "" {
				left = append(left, "still "+change.String())
			}
		}
	}
	if kind.left != nil {
		readings, err := kind.left(r, ctx, baseline)
		if err != nil {
			return "", err
		}
		left = append(left, readings...)
	}
	if len(left) > 0 {
		return strings.Join(left, "; "), nil
	}

	snapshot, err := Read(ctx, r.Site.Management, time.Now())
	if err != nil {
		return "", err
	}
	for _, check := range stage.Check {
		if result := check.Verify(baseline, snapshot, r.addonVersions); !result.OK {
			left = append(left, check.String()+": "+result.Reading)
		}
	}
	return strings.Join(left, "; "), nil
}

// stationAPIReady is what keeps Station API from being ready and from serving the stated installer, which a run that
// finds the service as stated has not laid down itself.
func (r *Run) stationAPIReady(ctx context.Context, _ Snapshot) ([]string, error) {
	if err := r.Site.Station.Ready(ctx, stationAPI); err != nil {
		return []string{stationAPI + ": " + err.Error()}, nil
	}
	if r.installerSum == "" {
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
	if served != r.installerSum {
		return []string{fmt.Sprintf("Station API serves an installer of SHA-256 %s, not %s", served[:12], r.installerSum[:12])}, nil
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

// printOutOfService prints the nodes the run leaves out of its reading back (outOfService).
func (r *Run) printOutOfService(ctx context.Context) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		nodes, err := r.Site.Members[cluster].CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		for _, node := range nodes.Items {
			if why := outOfService(node); why != "" {
				r.log.printf("  %s/%s is %s: left out of the read-back", cluster, node.Name, why)
			}
		}
	}
	return nil
}

// siteImage is an image of the release by its repository in the registry and its digest.
type siteImage struct{ repository, digest string }

// missingImages are the run's Images, of the registry, that the site's registry does not hold. An image of another
// registry (one only the control plane's machine has, localhost:5555/…) is no business of it.
func (r *Run) missingImages(ctx context.Context) ([]siteImage, error) {
	var missing []siteImage
	for _, image := range r.Images {
		name, digest, byDigest := strings.Cut(image, "@")
		repository, ours := strings.CutPrefix(name, r.Site.Registry.Registry+"/")
		if !byDigest || !ours || slices.Contains(missing, siteImage{repository, digest}) {
			continue
		}
		held, err := r.Site.SiteRegistry.has(ctx, "/v2/"+repository+"/manifests/"+digest)
		if err != nil {
			return nil, err
		}
		if !held {
			missing = append(missing, siteImage{repository, digest})
		}
	}
	return missing, nil
}

// logTo writes every line to out with the time of day, and to the record.
type logTo struct {
	out    io.Writer
	record *bufio.Writer
}

func (l logTo) printf(format string, args ...any) {
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
	_, _ = io.WriteString(l.out, line)
	if l.record != nil {
		_, _ = l.record.WriteString(line)
		_ = l.record.Flush()
	}
}
