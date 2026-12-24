package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/go-logr/logr"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A cluster is made, and a machine joined, in stages (astribot/docs/install-join.md). Each stage does its work, reads
// back what it did and writes both, with the facts it found, into the object's status before the next starts; a
// stage that fails stops the run there, and a retry goes on from it. Every stage can be done again: it first looks
// at what the machine and the objects already are.

// stagedRecord is the object a staged run records its stages in: a ClusterProvision (provisionRun) or a NodeJoin
// (nodeJoinRun).
type stagedRecord interface {
	// writeStatus changes the object's status as it is now. withFacts also writes the facts the stage that ran last
	// found.
	writeStatus(ctx context.Context, withFacts bool, change func(*rlarkv1alpha1.StagedRunStatus)) error
	// read reads the object for the stage that runs next.
	read(ctx context.Context) error
	// runStage does the stage's work on the object read; it answers what it read back.
	runStage(ctx context.Context, stage string) (string, error)
	// login is how the object's machine is logged in to, without a password; dial logs in with the password given.
	login() provisioning.Login
	dial(ctx context.Context) (provisioning.Machine, error)
	// audit records each state a stage reaches in the admissions' audit trail.
	audit(ctx context.Context, stage string, state rlarkv1alpha1.ClusterProvisionStageState)
}

// StoppedRunRequest retries a run from the stage it stopped at, or clears it. User, when given, is the account to log in
// to the machine with from now on; MachineGone (clear) says the machine is not there to be put back.
type StoppedRunRequest struct {
	Password string `json:"password"`
	// SudoPassword is a join's alone.
	SudoPassword string `json:"sudo_password"`
	User         string `json:"user"`
	MachineGone  bool   `json:"machine_gone"`
}

// retryRefusal is why a run, which what names, does not go on from the stage it stopped at, if it does not.
func retryRefusal(what string, status rlarkv1alpha1.StagedRunStatus, stages []string) error {
	if status.Phase != rlarkv1alpha1.ClusterProvisionFailed {
		return refuse.Conflict(what + " is " + string(status.Phase) + ": only a stopped one is retried")
	}
	// A run from a stage this Gateway does not know would end it.
	if !slices.Contains(stages, status.Stage) {
		return refuse.Conflict("the recorded stage of " + what + " is invalid")
	}
	return nil
}

// skipped is a stage that had nothing to do, and why.
type skipped string

func (s skipped) Error() string { return string(s) }

// stagedRun is one making of a cluster or one join of a machine, from the stage it starts at to the last or to the
// one that fails. The passwords are held here only, and cleared when the run ends.
type stagedRun struct {
	g            *Service
	kind         string // the run's key in the logs: clusterProvision or nodeJoin
	name         string
	stages       []string
	runs         *stagedRuns
	password     []byte
	sudoPassword []byte
	machine      provisioning.Machine
	// keyAuthorized: the password login of this run has put RLark's login key on the machine.
	keyAuthorized bool
	progressSent  time.Time
	record        stagedRecord
}

// start runs the stages in the background from stage on; false when the object's run already runs, and this one is then
// discarded.
func (r *stagedRun) start(ctx context.Context, stage string) bool {
	if !r.runs.start(r.name) {
		r.discard()
		return false
	}
	go r.run(context.WithoutCancel(ctx), stage)
	return true
}

// end lets go of the object, once the run or the clear that held it is over.
func (r *stagedRun) end() {
	r.discard()
	r.runs.end(r.name)
}

// discard ends the run's session on the machine and clears its passwords.
func (r *stagedRun) discard() {
	if r.machine != nil {
		_ = r.machine.Close()
	}
	clear(r.sudoPassword)
	clear(r.password)
}

func (r *stagedRun) run(ctx context.Context, from string) {
	logger := log.FromContext(ctx).WithValues(r.kind, r.name)
	defer r.end()
	for _, stage := range r.stages[slices.Index(r.stages, from):] {
		if !r.step(ctx, logger, stage) {
			return
		}
	}
}

// step does one stage and records its start and its end; false stops the run: the stage failed, or the object is
// gone or being cleared.
func (r *stagedRun) step(ctx context.Context, logger logr.Logger, stage string) bool {
	if !r.beginStage(ctx, logger, stage) {
		return false
	}
	readback, err := r.record.runStage(ctx, stage)
	ended := outcomeOf(stage, readback, err)
	if !r.endStage(ctx, logger, ended) {
		return false
	}
	if ended.State == rlarkv1alpha1.ClusterProvisionStageFailed {
		logger.Info("staged run stopped", "stage", stage, "reason", ended.Message)
		return false
	}
	logger.Info("stage done", "stage", stage, "readback", ended.Readback)
	return true
}

// outcomeOf is how the stage of that name ended, which read readback back and stopped with err, if it did.
func outcomeOf(name, readback string, err error) rlarkv1alpha1.ClusterProvisionStage {
	ended := rlarkv1alpha1.ClusterProvisionStage{Name: name, State: rlarkv1alpha1.ClusterProvisionStageDone, Readback: readback}
	var reason skipped
	if errors.As(err, &reason) {
		ended.State, ended.Readback = rlarkv1alpha1.ClusterProvisionStageSkipped, string(reason)
	} else if err != nil {
		ended.State, ended.Message = rlarkv1alpha1.ClusterProvisionStageFailed, err.Error()
	}
	return ended
}

// beginStage records that the stage runs, and reads the object for it; false when there is no object to go on with.
func (r *stagedRun) beginStage(ctx context.Context, logger logr.Logger, stage string) bool {
	written := r.g.untilAnswered(logger, "write the start of stage "+stage, func() error {
		return r.record.writeStatus(ctx, false, func(status *rlarkv1alpha1.StagedRunStatus) {
			status.Phase = rlarkv1alpha1.ClusterProvisionRunning
			setStage(status, stage, rlarkv1alpha1.ClusterProvisionStageRunning, "", "")
		})
	})
	if !written {
		return false
	}
	if !r.g.untilAnswered(logger, "read the object for stage "+stage, func() error { return r.record.read(ctx) }) {
		return false
	}
	r.record.audit(ctx, stage, rlarkv1alpha1.ClusterProvisionStageRunning)
	r.progressSent = time.Time{}
	return true
}

// endStage records how the stage ended, and with the last one the run; false when there is no object to record it in.
func (r *stagedRun) endStage(ctx context.Context, logger logr.Logger, ended rlarkv1alpha1.ClusterProvisionStage) bool {
	written := r.g.untilAnswered(logger, "write the end of stage "+ended.Name, func() error {
		return r.record.writeStatus(ctx, true, func(status *rlarkv1alpha1.StagedRunStatus) {
			if ended.State == rlarkv1alpha1.ClusterProvisionStageFailed {
				status.Phase = rlarkv1alpha1.ClusterProvisionFailed
			} else if ended.Name == r.stages[len(r.stages)-1] {
				status.Phase = rlarkv1alpha1.ClusterProvisionSucceeded
			}
			setStage(status, ended.Name, ended.State, ended.Readback, ended.Message)
		})
	})
	if written {
		r.record.audit(ctx, ended.Name, ended.State)
	}
	return written
}

// saveFacts writes the facts of the stage that runs, before its end.
func (r *stagedRun) saveFacts(ctx context.Context) error {
	return r.record.writeStatus(ctx, true, func(*rlarkv1alpha1.StagedRunStatus) {})
}

// untilAnswered repeats a read or write of the run's object while the management API is away: a run that gave up there
// would leave its object Running with nothing running, which neither a retry nor a clear takes. It answers false when
// the object is gone or being cleared.
func (g *Service) untilAnswered(logger logr.Logger, what string, call func() error) bool {
	for ; ; time.Sleep(g.waitStep) {
		err := call()
		if err == nil {
			return true
		}
		logger.Error(err, what)
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return false
		}
	}
}

// await looks every waitStep until look is done, for within at most. A look that failed is no end: the management API
// is away for a moment when it restarts. When the time is up the error says late, and why the last look failed.
func (g *Service) await(within time.Duration, late func() string, look func() (done bool, err error)) error {
	for deadline := time.Now().Add(within); ; time.Sleep(g.waitStep) {
		done, err := look()
		switch {
		case done:
			return err
		case time.Now().After(deadline) && err != nil:
			return fmt.Errorf("%s; the last look failed: %w", late(), err)
		case time.Now().After(deadline):
			return errors.New(late())
		}
	}
}

// line takes one line of a long stage's progress; the latest is written into the stage's message at most every
// five seconds.
func (r *stagedRun) line(ctx context.Context, stage, text string) {
	if time.Since(r.progressSent) < 5*time.Second {
		return
	}
	r.progressSent = time.Now()
	_ = r.record.writeStatus(ctx, false, func(status *rlarkv1alpha1.StagedRunStatus) {
		stageOf(status.Stages, stage).Message = text
	})
}

// needMachine logs in to the machine, once in a run: with the password given, which then puts RLark's login key on
// the machine for root, or without one, with that key.
func (r *stagedRun) needMachine(ctx context.Context) (provisioning.Machine, error) {
	key, err := r.g.loginKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("read RLark's login key: %w", err)
	}
	if r.machine == nil && len(r.password) == 0 {
		if r.machine, err = r.g.keyDial(ctx, r.record.login(), key); err != nil {
			return nil, fmt.Errorf("log in with RLark's login key, which a password login puts on the machine (retry with the SSH password): %w", err)
		}
	}
	if r.machine == nil {
		if r.machine, err = r.record.dial(ctx); err != nil {
			return nil, err
		}
	}
	if len(r.password) > 0 && !r.keyAuthorized {
		if err := provisioning.AuthorizeLoginKey(ctx, r.machine, key); err != nil {
			return nil, fmt.Errorf("authorize RLark's login key on the machine: %w", err)
		}
		r.keyAuthorized = true
	}
	return r.machine, nil
}

// sendInstaller is the work of the bundle stage: the machine gets Station API's installer for the release's registry.
// known is what the record says the machine holds; it is answered as it is when the machine was not reached.
func (r *stagedRun) sendInstaller(
	ctx context.Context, known provisioning.InstalledBundle,
) (provisioning.InstalledBundle, string, error) {
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return known, "", err
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return known, "", err
	}
	return provisioning.SendInstaller(ctx, r.g.stationBootstrap, machine, release.Registry, known.SHA256,
		func(line string) { r.line(ctx, stageBundle, line) })
}

// interruptedStage is what a stage that was running when the Gateway stopped is: stopped where it was, and retried
// from there.
func interruptedStage(status *rlarkv1alpha1.StagedRunStatus) {
	status.Phase = rlarkv1alpha1.ClusterProvisionFailed
	setStage(status, status.Stage, rlarkv1alpha1.ClusterProvisionStageFailed, "",
		"the Gateway restarted during this stage; retry goes on from it")
}

// stageOf is the record's stage of that name. A record holds every stage from its first status on; one that was never
// given a status has begun none.
func stageOf(stages []rlarkv1alpha1.ClusterProvisionStage, name string) *rlarkv1alpha1.ClusterProvisionStage {
	for i := range stages {
		if stages[i].Name == name {
			return &stages[i]
		}
	}
	return &rlarkv1alpha1.ClusterProvisionStage{Name: name, State: rlarkv1alpha1.ClusterProvisionStagePending}
}

// stageBegun is whether the stage has started its work, however that ended.
func stageBegun(stages []rlarkv1alpha1.ClusterProvisionStage, name string) bool {
	state := stageOf(stages, name).State
	return state != rlarkv1alpha1.ClusterProvisionStagePending && state != rlarkv1alpha1.ClusterProvisionStageSkipped
}

// setStage records where one stage stands, and makes it the current one.
func setStage(
	status *rlarkv1alpha1.StagedRunStatus, name string, state rlarkv1alpha1.ClusterProvisionStageState, readback, message string,
) {
	now := metav1.Now()
	stage := stageOf(status.Stages, name)
	stage.State, stage.Message = state, message
	switch state {
	case rlarkv1alpha1.ClusterProvisionStageRunning:
		stage.StartedAt, stage.FinishedAt, stage.Readback = &now, nil, ""
	case rlarkv1alpha1.ClusterProvisionStageDone, rlarkv1alpha1.ClusterProvisionStageSkipped, rlarkv1alpha1.ClusterProvisionStageFailed:
		stage.FinishedAt, stage.Readback = &now, readback
	}
	status.Stage = name
}

// newStagedRunStatus is the status of a run that has not started: every stage pending.
func newStagedRunStatus(names []string) rlarkv1alpha1.StagedRunStatus {
	stages := make([]rlarkv1alpha1.ClusterProvisionStage, 0, len(names))
	for _, name := range names {
		stages = append(stages, rlarkv1alpha1.ClusterProvisionStage{Name: name, State: rlarkv1alpha1.ClusterProvisionStagePending})
	}
	return rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionRunning, Stage: names[0], Stages: stages}
}

// stagedRuns are the makings of clusters, or the joins of machines, in progress, by name: one at a time for each.
type stagedRuns struct{ names sync.Map }

func (r *stagedRuns) start(name string) bool {
	_, running := r.names.LoadOrStore(name, true)
	return !running
}

func (r *stagedRuns) end(name string) { r.names.Delete(name) }
