// Package release brings a site to a release. A Run walks the stages of stages.yaml; the Site is what it reads and
// writes; each stage is done once its changes read back and its checks hold, which compare a snapshot of the
// management plane (package observe) with the one taken before the run.
package release

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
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

	// Images are the images the images stage copies into the site's registry (Environment.SiteImages: the release's
	// but the installer, and the installer's base); none for a run that goes back to a recorded state.
	Images []string

	log logTo
	// memberGuards are the member leases the run holds, by cluster (holdMembers).
	memberGuards map[string]*memberlease.Guard
	progress     progress
}

// progress is what one walk over the stages has done so far that a later reading or stage goes by.
type progress struct {
	// installerSum is the SHA-256 of the installer the walk laid down, which the station-api stage reads back.
	installerSum string
	// addonVersions are the Addons ("<cluster>/<addon>") whose version the walk has written, and the version: the
	// checks of every later stage take an Addon at that version as the run made it.
	addonVersions map[string]string
	// notAwaited are the Addons ("<cluster>/<addon>") the walk does not wait for, and notAwaitedUntilWritten those it
	// waits for only once it has written them itself (keepNotReadyAddons).
	notAwaited             []string
	notAwaitedUntilWritten map[string]bool
	// stockDeferred is why each member whose stock upgrades are left for a later run is.
	stockDeferred map[string]string
}

func newProgress() progress {
	return progress{addonVersions: map[string]string{}, notAwaitedUntilWritten: map[string]bool{}, stockDeferred: map[string]string{}}
}

// awaits says whether the walk waits for an Addon to be ready.
func (p *progress) awaits(addon string) bool {
	return !slices.Contains(p.notAwaited, addon) && !p.notAwaitedUntilWritten[addon]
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
func (r *Run) Stages() []Stage {
	if !r.Back {
		return shippedStages
	}
	back := slices.DeleteFunc(slices.Clone(shippedStages), func(stage Stage) bool { return !stage.Back })
	slices.Reverse(back)
	return back
}

// Plan is every change of every stage, in order.
func (r *Run) Plan(ctx context.Context, current State) ([]Change, error) {
	// A record given with --to can name a cluster removed since the run that wrote it.
	for name := range r.Desired.Clusters {
		if _, found := current.Clusters[name]; !found {
			return nil, fmt.Errorf("the desired state names cluster %s, which the site does not have", name)
		}
	}
	var all []Change
	for _, stage := range r.Stages() {
		changes, err := r.changes(ctx, stage, current)
		if err != nil {
			return nil, err
		}
		all = append(all, changes...)
	}
	return all, nil
}

// changes are what the stage changes, as act writes it: its own, then the control plane's services it starts anew.
func (r *Run) changes(ctx context.Context, stage Stage, current State) ([]Change, error) {
	var changes []Change
	if stage.kind.changes != nil {
		var err error
		if changes, err = stage.kind.changes(r, ctx, current); err != nil {
			return nil, err
		}
	}
	if len(stage.kind.services) > 0 {
		services, err := r.serviceChanges(ctx, current, stage.kind.services)
		if err != nil {
			return nil, err
		}
		changes = append(changes, services...)
	}
	for i := range changes {
		changes[i].Stage = stage.Name
	}
	return changes, nil
}

// Apply walks the stages. It prints the plan; on a dry run it stops there.
// Otherwise it records the state before, holds the site's release lease and
// does each stage: what differs, then the reading back of what it changed
// and the stage's checks against the baseline until they hold or the stage
// times out. It stops at the first stage that does not settle.
func (r *Run) Apply(ctx context.Context) error {
	r.log, r.progress = logTo{out: r.Out}, newProgress()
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

// applyLocked walks the stages while the run holds the site and its members, from a reading taken under those leases.
func (r *Run) applyLocked(ctx context.Context) error {
	r.progress = newProgress()
	current, err := r.Site.Read(ctx)
	if err != nil {
		return err
	}

	before, record, err := r.recordBefore(current)
	if err != nil {
		return err
	}
	defer func() { _ = record.Close() }()

	baseline, err := observe.Read(ctx, r.Site.Management, time.Now())
	if err != nil {
		return err
	}
	notReady := filepath.Join(r.Site.Environment.State, "not-ready-addons.json")
	if err := r.keepNotReadyAddons(notReady, baseline); err != nil {
		return err
	}
	for _, stage := range r.Stages() {
		if err := r.stage(ctx, stage, baseline); err != nil {
			return r.stopped(ctx, stage.Name, before, err)
		}
	}
	if err := os.Remove(notReady); err != nil {
		return err
	}
	if !r.reportStockDeferred() {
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
func (r *Run) stage(ctx context.Context, stage Stage, baseline observe.Snapshot) error {
	started := time.Now()
	current, err := r.Site.Read(ctx)
	if err != nil {
		return err
	}
	changes, err := r.changes(ctx, stage, current)
	if err != nil {
		return err
	}
	changes, deferred := splitDeferred(changes)
	for _, change := range deferred {
		r.log.printf("%s", change)
	}
	if !stage.kind.always && len(changes) == 0 {
		// As stated is not yet done: a run that stopped here left what it wrote, which may not have come up.
		reading, err := r.settledAsStated(ctx, stage, current, baseline)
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
	if err := r.act(ctx, stage.kind, current); err != nil {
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
func (r *Run) passGates(ctx context.Context, stage Stage, baseline observe.Snapshot) error {
	for _, gate := range stage.Gate {
		if gate.Level > 0 && r.levelWritten(ctx, stage.Name, gate) {
			continue
		}
		snapshot, err := observe.Read(ctx, r.Site.Management, time.Now())
		if err != nil {
			return err
		}
		if result := gate.Verify(baseline, snapshot, r.progress.addonVersions); !result.OK {
			return &StageError{Stage: stage.Name, Reading: "gate " + gate.String() + ": " + result.Reading}
		}
	}
	return nil
}

// levelWritten: the running controller already writes documents of the gate's level. A gate with a level is for
// documents the site does not have yet: a member that is off for long and states none holds up only the release that
// raises it.
func (r *Run) levelWritten(ctx context.Context, stage string, gate observe.Condition) bool {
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

// act changes what the stage changes, nothing else: what it prepares, its own writes, then the control plane's services
// it starts anew.
func (r *Run) act(ctx context.Context, kind stageKind, current State) error {
	if kind.prepare != nil {
		if err := kind.prepare(r, ctx, current); err != nil {
			return err
		}
	}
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

// settledAsStated reads back a stage the run finds as stated and does not act on.
func (r *Run) settledAsStated(ctx context.Context, stage Stage, current State, baseline observe.Snapshot) (string, error) {
	if prepare := stage.kind.prepare; prepare != nil {
		if err := prepare(r, ctx, current); err != nil {
			return "", err
		}
	}
	return r.settled(ctx, stage, baseline)
}

// settled reads back what the stage changed and runs its checks; it says
// what is not yet so, nothing when everything is.
func (r *Run) settled(ctx context.Context, stage Stage, baseline observe.Snapshot) (string, error) {
	var left []string
	if !stage.kind.always {
		current, err := r.Site.Read(ctx)
		if err != nil {
			return "", err
		}
		changes, err := r.changes(ctx, stage, current)
		if err != nil {
			return "", err
		}
		pending, _ := splitDeferred(changes)
		for _, change := range pending {
			left = append(left, "still "+change.String())
		}
	}
	if stage.kind.left != nil {
		readings, err := stage.kind.left(r, ctx, baseline)
		if err != nil {
			return "", err
		}
		left = append(left, readings...)
	}
	if len(left) > 0 {
		return strings.Join(left, "; "), nil
	}

	snapshot, err := observe.Read(ctx, r.Site.Management, time.Now())
	if err != nil {
		return "", err
	}
	for _, check := range stage.Check {
		if result := check.Verify(baseline, snapshot, r.progress.addonVersions); !result.OK {
			left = append(left, check.String()+": "+result.Reading)
		}
	}
	return strings.Join(left, "; "), nil
}
