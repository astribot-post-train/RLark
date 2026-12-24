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

func stockHash(values ...string) string {
	data, _ := json.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Run persists the direction before invoking the native installer. A different
// Pod under the same Job restores the original baseline after interruption.
// It never infers a rollback configuration from partially upgraded objects.
func (s *LockedStock) Run(requested string, fromState, autoRollback bool, prepare func(string, string) (StockOperations, error)) error {
	ctx := s.work
	state, err := readMemberAPI(ctx, s.readState)
	if apierrors.IsNotFound(err) {
		return errors.Join(ErrStockRecoveryUnverified, err)
	}
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	baseline, oldImage := state.Data["deploy-config"], state.Data["image"]
	effective := requested
	if fromState {
		effective = baseline
	}
	checkpoint := stockCheckpoint{
		StateUID: string(state.UID), ChildUID: s.childUID, JobUID: string(s.job.UID), PodUID: s.podUID, Image: s.image,
		TargetHash: stockHash(effective), BaselineHash: stockHash(oldImage, baseline),
		Rollback: autoRollback && oldImage != "" && baseline != "", Phase: stockApplying,
	}
	saved, err := s.savedCheckpoint(state)
	if err != nil {
		return err
	}
	resume := saved != nil && saved.ChildUID == s.childUID
	if resume {
		if err := verifyResume(state, *saved, checkpoint); err != nil || saved.Phase == stockCompleted {
			return err
		}
		checkpoint = *saved
	} else if saved != nil {
		if err := s.verifySuccession(ctx, state, *saved, checkpoint); err != nil {
			return err
		}
	}
	runner, err := prepare(effective, baseline)
	if err != nil {
		return err
	}
	attempt := &stockAttempt{LockedStock: s, current: state, saved: checkpoint, effective: effective}
	if resume {
		return attempt.rollBack(ctx, runner, nil)
	}
	return attempt.upgrade(ctx, runner)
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
	complete := saved.ChildUID != "" && saved.JobUID != "" && saved.PodUID != "" && saved.Image != "" && saved.TargetHash != "" && saved.BaselineHash != ""
	knownPhase := slices.Contains([]stockPhase{stockApplying, stockRollingBack, stockRolledBack, stockCompleted, stockFailed}, saved.Phase)
	if !decoded || !complete || !knownPhase {
		return nil, ErrStockRecoveryUnverified
	}
	return &saved, nil
}

// verifyResume checks this Job's own checkpoint against the request. What it
// lets through is either completed or an interrupted attempt to roll back.
func verifyResume(state *corev1.ConfigMap, saved, requested stockCheckpoint) error {
	if saved.JobUID != requested.JobUID || saved.Image != requested.Image || saved.TargetHash != requested.TargetHash {
		return ErrStockRecoveryUnverified
	}
	baseline, oldImage := state.Data["deploy-config"], state.Data["image"]
	if saved.Phase == stockCompleted {
		// A completed attempt replaced the baseline with its own release.
		if state.Data[StockAttemptKey] != saved.ChildUID || oldImage != saved.Image || stockHash(baseline) != saved.TargetHash {
			return ErrStockRecoveryUnverified
		}
		return nil
	}
	if saved.BaselineHash != requested.BaselineHash || saved.Phase == stockFailed {
		return ErrStockRecoveryUnverified
	}
	if saved.Phase == stockRolledBack {
		return ErrRolledBack
	}
	if !saved.Rollback || oldImage == "" || baseline == "" {
		return ErrStockRecoveryUnverified
	}
	return nil
}

// verifySuccession admits a new attempt after another one's checkpoint. An
// interrupted one must agree on the target or baseline, and its Job must have stopped.
func (s *LockedStock) verifySuccession(ctx context.Context, state *corev1.ConfigMap, saved, requested stockCheckpoint) error {
	if saved.Phase != stockApplying && saved.Phase != stockRollingBack {
		return nil
	}
	baseline, oldImage := state.Data["deploy-config"], state.Data["image"]
	sameTarget := saved.TargetHash == requested.TargetHash
	restoresBaseline := oldImage != "" && baseline != "" && requested.TargetHash == stockHash(baseline)
	if saved.BaselineHash != requested.BaselineHash || (!sameTarget && !restoresBaseline) {
		return ErrStockRecoveryUnverified
	}
	exited, err := s.previousJobExited(ctx, saved)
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
			sameCheckpoint := current.UID == next.UID && current.Data[stockCheckpointKey] == next.Data[stockCheckpointKey]
			sameRelease := current.Data["image"] == next.Data["image"] && current.Data["deploy-config"] == next.Data["deploy-config"] &&
				current.Data[StockAttemptKey] == next.Data[StockAttemptKey]
			if !sameCheckpoint || !sameRelease {
				return err
			}
			updated = current
		}
		a.current = updated
		return nil
	})
}
