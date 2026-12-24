package clusterupgrade

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const stockCheckpointKey = "stock-upgrade-checkpoint"

// stockRecordKeys are the state entries that this executor writes.
var stockRecordKeys = []string{stockCheckpointKey, "image", "deploy-config", StockAttemptKey}

type stockPhase string

const (
	stockApplying    stockPhase = "applying"
	stockRollingBack stockPhase = "rolling-back"
	stockRolledBack  stockPhase = "rolled-back"
	stockCompleted   stockPhase = "completed"
	stockFailed      stockPhase = "failed"
)

var ErrStockRecoveryUnverified = errors.New("stock upgrade recovery cannot verify the original attempt or rollback baseline")

// stockStep is what a Pod does with the attempt it finds.
type stockStep int

const (
	stockUpgrade stockStep = iota
	stockRollBack
	stockFinished
)

type stockCheckpoint struct {
	StateUID, ChildUID, JobUID, PodUID, Image string
	TargetHash, BaselineHash                  string
	Rollback                                  bool
	Phase                                     stockPhase
}

// StockOperations is the native stock installer behind the durable executor.
type StockOperations interface {
	Upgrade(context.Context) error
	Rollback(context.Context) error
}

// StockRequest is what the Job asks of the attempt. ConfigFromState reinstalls
// the recorded DeployConfig.
type StockRequest struct {
	DeployConfig                  string
	ConfigFromState, AutoRollback bool
}

// stockBaseline is the installed release that the state records. It is empty
// before the first upgrade.
type stockBaseline struct{ image, config string }

func (b stockBaseline) restorable() bool { return b.image != "" && b.config != "" }

func stockHash(values ...string) string {
	data, _ := json.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Run persists the direction before invoking the native installer. A different
// Pod under the same Job restores the original baseline after interruption.
// It never infers a rollback configuration from partially upgraded objects.
func (s *LockedStock) Run(request StockRequest, prepare func(effective, baseline string) (StockOperations, error)) error {
	ctx := s.work
	state, err := readMemberAPI(ctx, s.readState)
	if apierrors.IsNotFound(err) {
		return errors.Join(ErrStockRecoveryUnverified, err)
	}
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	baseline := stockBaseline{image: state.Data["image"], config: state.Data["deploy-config"]}
	effective := request.DeployConfig
	if request.ConfigFromState {
		effective = baseline.config
	}
	requested := stockCheckpoint{
		StateUID: string(state.UID), ChildUID: s.childUID, JobUID: string(s.job.UID), PodUID: s.podUID, Image: s.image,
		TargetHash: stockHash(effective), BaselineHash: stockHash(baseline.image, baseline.config),
		Rollback: request.AutoRollback && baseline.restorable(),
	}
	step, record, err := s.nextStep(ctx, state, baseline, requested)
	if err != nil || step == stockFinished {
		return err
	}
	runner, err := prepare(effective, baseline.config)
	if err != nil {
		return err
	}
	attempt := &stockAttempt{LockedStock: s, current: state, record: record, effective: effective}
	if step == stockRollBack {
		return attempt.rollBack(ctx, runner, nil)
	}
	return attempt.upgrade(ctx, runner)
}

// nextStep decides from the state's record what this Pod has to do, and
// returns the record to continue. An error refuses the attempt, or repeats the
// result of one that already rolled back.
func (s *LockedStock) nextStep(ctx context.Context, state *corev1.ConfigMap, baseline stockBaseline, requested stockCheckpoint) (stockStep, stockCheckpoint, error) {
	saved, err := s.savedCheckpoint(state)
	if err != nil || saved == nil {
		return stockUpgrade, requested, err
	}
	if saved.ChildUID != requested.ChildUID {
		return stockUpgrade, requested, s.verifySuccession(ctx, baseline, *saved, requested)
	}
	sameAttempt := saved.JobUID == requested.JobUID && saved.Image == requested.Image && saved.TargetHash == requested.TargetHash
	if !sameAttempt {
		return stockFinished, *saved, ErrStockRecoveryUnverified
	}
	if saved.Phase == stockCompleted {
		return stockFinished, *saved, verifyStockCompletion(state.Data[StockAttemptKey], baseline, *saved)
	}
	return stockRollBack, *saved, verifyStockResume(*saved, requested)
}

// savedCheckpoint decodes the last recorded attempt, nil when there was none.
// The state ConfigMap is shared with the stock installer: fail closed.
func (s *LockedStock) savedCheckpoint(state *corev1.ConfigMap) (*stockCheckpoint, error) {
	record := state.Data[stockCheckpointKey]
	if record == "" && !s.guard.stockMutationRecorded {
		return nil, nil
	}
	var saved stockCheckpoint
	decoded := json.Unmarshal([]byte(record), &saved) == nil && saved.StateUID == string(state.UID)
	knownPhase := slices.Contains([]stockPhase{stockApplying, stockRollingBack, stockRolledBack, stockCompleted, stockFailed}, saved.Phase)
	if !decoded || !knownPhase {
		return nil, ErrStockRecoveryUnverified
	}
	return &saved, nil
}

// verifyStockCompletion checks a completed attempt, which replaced the
// baseline with its own release.
func verifyStockCompletion(attemptUID string, installed stockBaseline, saved stockCheckpoint) error {
	if attemptUID != saved.ChildUID || installed.image != saved.Image || stockHash(installed.config) != saved.TargetHash {
		return ErrStockRecoveryUnverified
	}
	return nil
}

// verifyStockResume lets this Job's own interrupted attempt roll back. Rollback
// is recorded only for a restorable baseline, which the equal hash still proves,
// and never for a failed attempt.
func verifyStockResume(saved, requested stockCheckpoint) error {
	if saved.BaselineHash != requested.BaselineHash || !saved.Rollback {
		return ErrStockRecoveryUnverified
	}
	if saved.Phase == stockRolledBack {
		return ErrRolledBack
	}
	return nil
}

// verifySuccession admits a new attempt after another one's checkpoint. An
// interrupted one must agree on the target or baseline, and its Job must have stopped.
func (s *LockedStock) verifySuccession(ctx context.Context, baseline stockBaseline, saved, requested stockCheckpoint) error {
	if saved.Phase != stockApplying && saved.Phase != stockRollingBack {
		return nil
	}
	sameTarget := saved.TargetHash == requested.TargetHash
	restoresBaseline := baseline.restorable() && requested.TargetHash == stockHash(baseline.config)
	if saved.BaselineHash != requested.BaselineHash || (!sameTarget && !restoresBaseline) {
		return ErrStockRecoveryUnverified
	}
	exited, err := formerJobExited(ctx, s.member, []string{LockedStockJobName(saved.ChildUID)}, saved.ChildUID, saved.JobUID, nil)
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	if !exited {
		return ErrStockRecoveryUnverified
	}
	return nil
}

// stockAttempt is one checkpointed run of the native installer.
type stockAttempt struct {
	*LockedStock
	current   *corev1.ConfigMap
	record    stockCheckpoint
	effective string
}

func (a *stockAttempt) upgrade(ctx context.Context, runner StockOperations) error {
	if err := a.write(ctx, stockApplying); err != nil {
		return executorInterrupted(ctx, err)
	}
	if err := a.beforeMutation(ctx); err != nil {
		return err
	}
	err := runner.Upgrade(ctx)
	if err == nil {
		return executorInterrupted(ctx, a.write(ctx, stockCompleted))
	}
	if interrupted := executorInterrupted(ctx, err); errors.Is(interrupted, ErrExecutorInterrupted) {
		return interrupted
	}
	if !a.record.Rollback {
		return errors.Join(err, executorInterrupted(ctx, a.write(ctx, stockFailed)))
	}
	return a.rollBack(ctx, runner, err)
}

func (a *stockAttempt) rollBack(ctx context.Context, runner StockOperations, upgradeErr error) error {
	if err := a.write(ctx, stockRollingBack); err != nil {
		return executorInterrupted(ctx, errors.Join(ErrRollbackFailed, upgradeErr, err))
	}
	if err := a.beforeMutation(ctx); err != nil {
		return err
	}
	err := runner.Rollback(ctx)
	if err == nil {
		err = a.write(ctx, stockRolledBack)
	}
	if err != nil {
		return executorInterrupted(ctx, errors.Join(ErrRollbackFailed, upgradeErr, err))
	}
	return errors.Join(ErrRolledBack, upgradeErr)
}

// beforeMutation also stops an attempt whose Pod was interrupted while the
// record was written, before the installer changes anything.
func (a *stockAttempt) beforeMutation(ctx context.Context) error {
	return executorInterrupted(ctx, a.guard.recordStockMutation(ctx))
}

func (a *stockAttempt) write(ctx context.Context, phase stockPhase) error {
	a.record.Phase = phase
	encoded, _ := json.Marshal(a.record)
	next := a.current.DeepCopy()
	if next.Data == nil {
		next.Data = map[string]string{}
	}
	next.Data[stockCheckpointKey] = string(encoded)
	if phase == stockCompleted {
		next.Data["image"], next.Data["deploy-config"], next.Data[StockAttemptKey] = a.image, a.effective, a.childUID
	}
	return retryMemberAPI(ctx, func(call context.Context) error {
		if err := a.Check(call); err != nil {
			return err
		}
		updated, err := a.member.CoreV1().ConfigMaps(Namespace).Update(call, next, metav1.UpdateOptions{})
		if err != nil {
			// A timed-out update may have succeeded before its response was lost.
			current, readErr := a.readState(call)
			if readErr != nil {
				return errors.Join(err, readErr)
			}
			differs := func(key string) bool { return current.Data[key] != next.Data[key] }
			if current.UID != next.UID || slices.ContainsFunc(stockRecordKeys, differs) {
				return err
			}
			updated = current
		}
		a.current = updated
		return nil
	})
}
