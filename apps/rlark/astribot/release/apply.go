package release

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	r.addonVersions, r.stockDeferred = map[string]string{}, map[string]string{}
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
			return r.stopped(ctx, stage.Name, before, err)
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

// stopped says where err stopped the run, which may have left the site between two states, and the way back.
func (r *Run) stopped(ctx context.Context, stage, before string, err error) error {
	// A lease lost cancels the work: the cause says which, and who holds it.
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		err = context.Cause(ctx)
	}
	var stopped *StageError
	if !errors.As(err, &stopped) {
		stopped = &StageError{Stage: stage, Reading: err.Error()}
	}
	stopped.Before = before
	r.log.printf("STOPPED at %s: %s", stopped.Stage, stopped.Reading)
	r.log.printf("to take the site back to how it was: %s", r.RollbackCommand(before))
	r.log.printf("to go on from here: the same command again (a stage that is as the release states is passed)")
	return stopped
}

// stage does one stage: its changes, its gates, its writes, and the reading back until it is settled.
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
	if err := r.passGates(ctx, stage, baseline); err != nil {
		return err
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

// passGates fails with the first gate of the stage that does not hold.
func (r *Run) passGates(ctx context.Context, stage Stage, baseline Snapshot) error {
	for _, gate := range stage.Gate {
		if gate.Level > 0 && r.levelWritten(ctx, stage.Name, gate) {
			continue
		}
		snapshot, err := Read(ctx, r.Site.Management, time.Now())
		if err != nil {
			return err
		}
		if result := gate.Verify(baseline, snapshot, r.addonVersions); !result.OK {
			return &StageError{Stage: stage.Name, Reading: "gate " + gate.String() + ": " + result.Reading}
		}
	}
	return nil
}

// levelWritten: the running controller already writes documents of the gate's level. A gate with a level is for
// documents the site does not have yet: a member that is off for long and states none holds up only the release that
// raises it.
func (r *Run) levelWritten(ctx context.Context, stage string, gate Condition) bool {
	running, err := r.Site.Station.DocumentLevel(ctx)
	if err != nil {
		r.log.printf("%s: the running controller does not say its document level (%v): gate %s is read", stage, err, gate)
		return false
	}
	if running < gate.Level {
		return false
	}
	r.log.printf("%s: gate %s passed: the running controller already writes level %d", stage, gate, running)
	return true
}

// checkRecreated logs the Pods made anew since before and fails for those that took the place of another, of an owner
// the stage does not replace. What only gained Pods meanwhile, such as a Run submitted during the stage, stops nothing.
func (r *Run) checkRecreated(ctx context.Context, stage Stage, current State, before map[string]podOwner, started time.Time) error {
	after, err := r.Site.Pods(ctx)
	if err != nil {
		return err
	}
	recreates := slices.Clone(stage.Recreates)
	if of := stageKinds[stage.Name].recreates; of != nil {
		recreates = append(recreates, of(current)...)
	}
	recreated, replaced := recreatedOwners(before, after)
	var made, unexpected []string
	for _, owner := range slices.Sorted(maps.Keys(recreated)) {
		made = append(made, fmt.Sprintf("%s(%d)", owner, recreated[owner]))
		_, object, _ := strings.Cut(owner, " ")
		ofTheStage := slices.ContainsFunc(recreates, func(pattern string) bool { return matched(pattern, object) })
		if replaced[owner] && !ofTheStage {
			unexpected = append(unexpected, owner)
		}
	}
	if len(made) == 0 {
		made = []string{"none"}
	}
	r.log.printf("%s: done in %s; Pods made anew: %s", stage.Name, time.Since(started).Round(time.Second), strings.Join(made, " "))
	if len(unexpected) > 0 {
		return errors.New("Pods were made anew that this stage does not replace: " + strings.Join(unexpected, ", "))
	}
	return nil
}

// recreatedOwners are the owners with Pods made since before, with how many, and the owners that lost one or may have.
func recreatedOwners(before, after map[string]podOwner) (recreated map[string]int, replaced map[string]bool) {
	recreated, replaced = map[string]int{}, map[string]bool{}
	for uid, owner := range after {
		if _, was := before[uid]; !was {
			recreated[owner.name]++
		}
	}
	for uid, owner := range before {
		if _, stays := after[uid]; !stays || owner.surges {
			replaced[owner.name] = true
		}
	}
	return recreated, replaced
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

// retryWrite writes until the management plane takes it: a write that conflicts with another (the object
// changed meanwhile) or meets the plane busy or unreachable is asked again until the stage's time is up; one it
// refuses (ErrRefused, forbidden, invalid, absent) is not.
func (r *Run) retryWrite(ctx context.Context, write func() error) error {
	return r.wait(ctx, "a write", r.Timeout, func() (string, error) {
		err := write()
		switch {
		case err == nil:
			return "", nil
		case errors.Is(err, ErrRefused), errors.Is(err, nodeagent.ErrImageDeclarationChanged),
			apierrors.IsForbidden(err), apierrors.IsInvalid(err), apierrors.IsNotFound(err),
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
