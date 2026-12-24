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
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"golang.org/x/crypto/ssh"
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
	stages() []string
	// writeStatus changes the object's status as it is now; change gets its stage bookkeeping. withFacts also
	// writes the facts the stage that ran last found.
	writeStatus(ctx context.Context, withFacts bool, change func(stageBook)) error
	// read reads the object for the stage that runs next.
	read(ctx context.Context) error
	// runStage does the stage's work on the object read; it answers what it read back.
	runStage(ctx context.Context, stage string) (string, error)
	// dial logs in to the object's machine with the password given; dialKey logs in with RLark's login key.
	dial(ctx context.Context) (provisioning.Machine, error)
	dialKey(ctx context.Context, key ssh.Signer) (provisioning.Machine, error)
	// audit records the state a stage reached, where the object keeps an audit trail.
	audit(ctx context.Context, stage, state string)
}

// stageBook is the stage bookkeeping a ClusterProvisionStatus and a NodeJoinStatus share.
type stageBook struct {
	phase  *rlarkv1alpha1.ClusterProvisionPhase
	stage  *string
	stages []rlarkv1alpha1.ClusterProvisionStage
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
	runs         *stagedRuns
	password     []byte
	sudoPassword []byte
	machine      provisioning.Machine
	// keyAuthorized: the password login of this run has put RLark's login key on the machine.
	keyAuthorized bool
	progressSent  time.Time
	record        stagedRecord
}

// start runs the stages in the background from stage on; false when the object's run already runs.
func (r *stagedRun) start(ctx context.Context, stage string) bool {
	if !r.runs.start(r.name) {
		return false
	}
	go r.run(context.WithoutCancel(ctx), stage)
	return true
}

func (r *stagedRun) run(ctx context.Context, from string) {
	logger := log.FromContext(ctx).WithValues(r.kind, r.name)
	defer r.runs.end(r.name)
	defer clear(r.password)
	defer clear(r.sudoPassword)
	defer func() {
		if r.machine != nil {
			_ = r.machine.Close()
		}
	}()
	stages := r.record.stages()
	for i := slices.Index(stages, from); i < len(stages); i++ {
		if !r.step(ctx, logger, stages[i], i == len(stages)-1) {
			return
		}
	}
}

// step does one stage and records its start and its end; false stops the run: the stage failed, or the object is
// gone or being cleared.
func (r *stagedRun) step(ctx context.Context, logger logr.Logger, stage string, last bool) bool {
	if !untilAnswered(logger, "write the start of stage "+stage, func() error {
		return r.record.writeStatus(ctx, false, func(b stageBook) {
			*b.phase = rlarkv1alpha1.ClusterProvisionRunning
			setStage(b.stages, b.stage, stage, rlarkv1alpha1.ClusterProvisionStageRunning, "", "")
		})
	}) || !untilAnswered(logger, "read the object for stage "+stage, func() error { return r.record.read(ctx) }) {
		return false
	}
	r.record.audit(ctx, stage, string(rlarkv1alpha1.ClusterProvisionStageRunning))
	r.progressSent = time.Time{}
	readback, err := r.record.runStage(ctx, stage)
	var reason skipped
	state, message := rlarkv1alpha1.ClusterProvisionStageDone, ""
	switch {
	case errors.As(err, &reason):
		state, readback, err = rlarkv1alpha1.ClusterProvisionStageSkipped, string(reason), nil
	case err != nil:
		state, message = rlarkv1alpha1.ClusterProvisionStageFailed, err.Error()
	}
	if !untilAnswered(logger, "write the end of stage "+stage, func() error {
		return r.record.writeStatus(ctx, true, func(b stageBook) {
			if err != nil {
				*b.phase = rlarkv1alpha1.ClusterProvisionFailed
			} else if last {
				*b.phase = rlarkv1alpha1.ClusterProvisionSucceeded
			}
			setStage(b.stages, b.stage, stage, state, readback, message)
		})
	}) {
		return false
	}
	r.record.audit(ctx, stage, string(state))
	if err != nil {
		logger.Info("staged run stopped", "stage", stage, "reason", message)
		return false
	}
	logger.Info("stage done", "stage", stage, "readback", readback)
	return true
}

// joinWaitStep is how often the stages that wait for the management plane look again.
var joinWaitStep = 5 * time.Second

// untilAnswered repeats a read or write of the run's object while the management API is away: a run that gave up there
// would leave its object Running with nothing running, which neither a retry nor a clear takes. It answers false when
// the object is gone or being cleared.
func untilAnswered(logger logr.Logger, what string, call func() error) bool {
	for ; ; time.Sleep(joinWaitStep) {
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

// await looks every joinWaitStep until look is done, for within at most. A look that failed is no end: the management API
// is away for a moment when it restarts. When the time is up the error says late, and why the last look failed.
func await(within time.Duration, late func() string, look func() (done bool, err error)) error {
	for deadline := time.Now().Add(within); ; time.Sleep(joinWaitStep) {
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
	_ = r.record.writeStatus(ctx, false, func(b stageBook) {
		stageOf(b.stages, stage).Message = text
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
		if r.machine, err = r.record.dialKey(ctx, key); err != nil {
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
func interruptedStage(b stageBook) {
	*b.phase = rlarkv1alpha1.ClusterProvisionFailed
	setStage(b.stages, b.stage, *b.stage, rlarkv1alpha1.ClusterProvisionStageFailed, "",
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

// setStage records where one stage of stages stands, and makes it the current one.
func setStage(
	stages []rlarkv1alpha1.ClusterProvisionStage, current *string, name string,
	state rlarkv1alpha1.ClusterProvisionStageState, readback, message string,
) {
	now := metav1.Now()
	stage := stageOf(stages, name)
	stage.State, stage.Message = state, message
	switch state {
	case rlarkv1alpha1.ClusterProvisionStageRunning:
		stage.StartedAt, stage.FinishedAt, stage.Readback = &now, nil, ""
	case rlarkv1alpha1.ClusterProvisionStageDone, rlarkv1alpha1.ClusterProvisionStageSkipped, rlarkv1alpha1.ClusterProvisionStageFailed:
		stage.FinishedAt, stage.Readback = &now, readback
	}
	*current = name
}

// pendingStages are the stages of a run that has not started.
func pendingStages(names []string) []rlarkv1alpha1.ClusterProvisionStage {
	stages := make([]rlarkv1alpha1.ClusterProvisionStage, 0, len(names))
	for _, name := range names {
		stages = append(stages, rlarkv1alpha1.ClusterProvisionStage{Name: name, State: rlarkv1alpha1.ClusterProvisionStagePending})
	}
	return stages
}

// stagedRuns are the makings of clusters, or the joins of machines, in progress, by name: one at a time for each.
type stagedRuns struct {
	mu      sync.Mutex
	running map[string]bool
}

func (r *stagedRuns) start(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == nil {
		r.running = map[string]bool{}
	}
	if r.running[name] {
		return false
	}
	r.running[name] = true
	return true
}

func (r *stagedRuns) end(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.running, name)
}
