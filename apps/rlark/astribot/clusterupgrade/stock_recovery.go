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
	ctx := s.Context
	var state *corev1.ConfigMap
	if err := retryMemberAPI(ctx, func(call context.Context) error {
		var err error
		state, err = s.ReadState(call)
		return err
	}); err != nil {
		if apierrors.IsNotFound(err) {
			return errors.Join(ErrStockRecoveryUnverified, err)
		}
		return executorInterrupted(ctx, err)
	}
	effective, baseline, oldImage := requested, state.Data["deploy-config"], state.Data["image"]
	if fromState {
		effective = baseline
	}
	saved, resume, err := s.verifySaved(ctx, state, effective)
	if err != nil || (resume && saved.Phase == stockCompleted) {
		return err
	}
	if !resume {
		saved = stockCheckpoint{StateUID: string(state.UID), ChildUID: s.childUID, JobUID: s.jobUID, PodUID: s.podUID,
			Image: s.image, TargetHash: stockHash(effective), BaselineHash: stockHash(oldImage, baseline),
			Rollback: autoRollback && oldImage != "" && baseline != "", Phase: stockApplying}
	}
	runner, err := prepare(effective, baseline)
	if err != nil {
		return err
	}
	attempt := &stockAttempt{LockedStock: s, current: state, saved: saved, effective: effective}
	return attempt.run(ctx, runner, resume)
}

// verifySaved reports whether the persisted checkpoint is this attempt's to
// resume. Another attempt's interrupted checkpoint only allows a new attempt
// after its Job stopped and it agrees on the target or baseline.
func (s *LockedStock) verifySaved(ctx context.Context, state *corev1.ConfigMap, effective string) (stockCheckpoint, bool, error) {
	baseline, oldImage := state.Data["deploy-config"], state.Data["image"]
	targetHash, baselineHash := stockHash(effective), stockHash(oldImage, baseline)
	var saved stockCheckpoint
	record := state.Data[stockCheckpointKey]
	if record == "" && s.mutationRecorded {
		return saved, false, ErrStockRecoveryUnverified
	}
	if record == "" {
		return saved, false, nil
	}
	decoded := json.Unmarshal([]byte(record), &saved) == nil && saved.StateUID == string(state.UID)
	complete := saved.ChildUID != "" && saved.JobUID != "" && saved.PodUID != "" && saved.Image != "" && saved.TargetHash != "" && saved.BaselineHash != ""
	knownPhase := slices.Contains([]stockPhase{stockApplying, stockRollingBack, stockRolledBack, stockCompleted, stockFailed}, saved.Phase)
	if !decoded || !complete || !knownPhase {
		// The state ConfigMap is shared with the stock installer: fail closed.
		return saved, false, ErrStockRecoveryUnverified
	}
	if saved.ChildUID != s.childUID {
		if saved.Phase != stockApplying && saved.Phase != stockRollingBack {
			return saved, false, nil
		}
		matches := saved.TargetHash == targetHash || (oldImage != "" && baseline != "" && effective == baseline)
		if saved.BaselineHash != baselineHash || !matches {
			return saved, false, ErrStockRecoveryUnverified
		}
		exited, err := s.previousJobExited(ctx, saved)
		if err != nil {
			return saved, false, executorInterrupted(ctx, err)
		}
		if !exited {
			return saved, false, ErrStockRecoveryUnverified
		}
		return saved, false, nil
	}
	switch {
	case saved.JobUID != s.jobUID || saved.Image != s.image || saved.TargetHash != targetHash:
		return saved, true, ErrStockRecoveryUnverified
	case saved.Phase == stockCompleted:
		if state.Data[StockAttemptKey] != s.childUID || oldImage != s.image || stockHash(baseline) != targetHash {
			return saved, true, ErrStockRecoveryUnverified
		}
	case saved.BaselineHash != baselineHash || saved.Phase == stockFailed:
		return saved, true, ErrStockRecoveryUnverified
	case saved.Phase == stockRolledBack:
		return saved, true, ErrRolledBack
	case !saved.Rollback || oldImage == "" || baseline == "":
		return saved, true, ErrStockRecoveryUnverified
	}
	return saved, true, nil
}

// stockAttempt is one checkpointed run of the native installer.
type stockAttempt struct {
	*LockedStock
	current   *corev1.ConfigMap
	saved     stockCheckpoint
	effective string
}

func (a *stockAttempt) run(ctx context.Context, runner StockOperations, resume bool) error {
	var err error
	if !resume {
		if err := a.write(ctx, stockApplying); err != nil {
			return executorInterrupted(ctx, err)
		}
		if err := executorInterrupted(ctx, a.beforeMutation(ctx)); err != nil {
			return err
		}
		err = runner.Upgrade(ctx)
		if err == nil {
			return executorInterrupted(ctx, a.write(ctx, stockCompleted))
		}
		if interrupted := executorInterrupted(ctx, err); errors.Is(interrupted, ErrExecutorInterrupted) {
			return interrupted
		}
		if !a.saved.Rollback {
			return errors.Join(err, executorInterrupted(ctx, a.write(ctx, stockFailed)))
		}
	}
	if writeErr := a.write(ctx, stockRollingBack); writeErr != nil {
		return executorInterrupted(ctx, errors.Join(ErrRollbackFailed, err, writeErr))
	}
	if err := executorInterrupted(ctx, a.beforeMutation(ctx)); err != nil {
		return err
	}
	if rollbackErr := runner.Rollback(ctx); rollbackErr != nil {
		return executorInterrupted(ctx, errors.Join(ErrRollbackFailed, err, rollbackErr))
	}
	if writeErr := a.write(ctx, stockRolledBack); writeErr != nil {
		return executorInterrupted(ctx, errors.Join(ErrRollbackFailed, err, writeErr))
	}
	return errors.Join(ErrRolledBack, err)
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
		updated, err := a.state.Update(call, next, metav1.UpdateOptions{})
		if err != nil {
			// A timed-out update may have succeeded before its response was lost.
			current, readErr := a.ReadState(call)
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

func executorInterrupted(ctx context.Context, err error) error {
	if context.Cause(ctx) != nil || errors.Is(err, ErrLeaseLost) || errors.Is(err, ErrExecutorInterrupted) || temporaryAPIError(err) {
		return errors.Join(ErrExecutorInterrupted, context.Cause(ctx), err)
	}
	return err
}

// RetainForRecovery stops renewing without dropping a recovering Job's slot.
func (s *LockedStock) RetainForRecovery() { s.stop() }
