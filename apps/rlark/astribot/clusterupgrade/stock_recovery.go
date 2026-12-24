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
	checkpoint := stockCheckpoint{
		StateUID: string(state.UID), ChildUID: s.childUID, JobUID: string(s.job.UID), PodUID: s.podUID, Image: s.image,
		TargetHash: stockHash(effective), BaselineHash: stockHash(baseline.image, baseline.config),
		Rollback: request.AutoRollback && baseline.restorable(),
	}
	checkpoint, err = s.admit(ctx, state, baseline, checkpoint)
	if err != nil || checkpoint.Phase == stockCompleted {
		return err
	}
	runner, err := prepare(effective, baseline.config)
	if err != nil {
		return err
	}
	attempt := &stockAttempt{LockedStock: s, current: state, saved: checkpoint, effective: effective}
	if checkpoint.Phase == "" {
		return attempt.upgrade(ctx, runner)
	}
	return attempt.rollBack(ctx, runner, nil)
}

// admit returns requested, still without a phase, for a new attempt. For one that
// an earlier Pod of this child recorded it returns that record: a completed
// attempt leaves nothing to do, any other has to roll back.
func (s *LockedStock) admit(ctx context.Context, state *corev1.ConfigMap, baseline stockBaseline, requested stockCheckpoint) (stockCheckpoint, error) {
	saved, err := s.savedCheckpoint(state)
	if err != nil || saved == nil {
		return requested, err
	}
	if saved.ChildUID != requested.ChildUID {
		return requested, s.verifySuccession(ctx, baseline, *saved, requested)
	}
	if saved.JobUID != requested.JobUID || saved.Image != requested.Image || saved.TargetHash != requested.TargetHash {
		return *saved, ErrStockRecoveryUnverified
	}
	if saved.Phase == stockCompleted {
		return *saved, verifyStockCompletion(state.Data[StockAttemptKey], baseline, *saved)
	}
	return *saved, verifyStockResume(*saved, requested)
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
	complete := !slices.Contains([]string{saved.ChildUID, saved.JobUID, saved.PodUID, saved.Image, saved.TargetHash, saved.BaselineHash}, "")
	knownPhase := slices.Contains([]stockPhase{stockApplying, stockRollingBack, stockRolledBack, stockCompleted, stockFailed}, saved.Phase)
	if !decoded || !complete || !knownPhase {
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
// is recorded only for a restorable baseline, which the equal hash still proves.
func verifyStockResume(saved, requested stockCheckpoint) error {
	if saved.BaselineHash != requested.BaselineHash || saved.Phase == stockFailed {
		return ErrStockRecoveryUnverified
	}
	if saved.Phase == stockRolledBack {
		return ErrRolledBack
	}
	if !saved.Rollback {
		return ErrStockRecoveryUnverified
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
	saved     stockCheckpoint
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
	if !a.saved.Rollback {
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
	if err := runner.Rollback(ctx); err != nil {
		return executorInterrupted(ctx, errors.Join(ErrRollbackFailed, upgradeErr, err))
	}
	if err := a.write(ctx, stockRolledBack); err != nil {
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
	a.saved.Phase = phase
	encoded, _ := json.Marshal(a.saved)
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
