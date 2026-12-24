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
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	StockStateName     = "rlark-state"
	StockAttemptKey    = "upgrade-attempt-uid"
	stockCheckpointKey = "stock-upgrade-checkpoint"
)

// LockedStock is a stock upgrade attempt that holds the member Lease.
type LockedStock struct {
	*executorLease
	childUID, podUID, image string
}

func (s *LockedStock) readState(ctx context.Context) (*corev1.ConfigMap, error) {
	return s.member.CoreV1().ConfigMaps(Namespace).Get(ctx, StockStateName, metav1.GetOptions{})
}

// HoldStock acquires the same member Lease as rlarkctl release.
// The old upstream image cannot opt itself in: the member policy pins the
// actual executor digest, and the stock Job and Pod identities are verified.
func HoldStock(ctx context.Context, member kubernetes.Interface, reader client.Reader, identity ExecutorIdentity) (*LockedStock, error) {
	policy, err := readMemberAPI(ctx, func(call context.Context) (*JobPolicy, error) {
		return ResolveJobPolicy(call, reader)
	})
	if err != nil {
		return nil, executorInterrupted(ctx, err)
	}
	if policy == nil || policy.Mode != DriverStock {
		return nil, errors.New("member has no enabled locked-stock upgrade policy")
	}
	approved := approvedExecutor{
		jobName: LockedStockJobName(identity.ChildUID), account: StockJobServiceAccount, image: policy.ExecutorImage,
	}
	lease, err := acquireExecutorLease(ctx, member, identity, approved)
	if err != nil {
		return nil, err
	}
	return &LockedStock{executorLease: lease, childUID: identity.ChildUID, podUID: identity.PodUID, image: policy.ExecutorImage}, nil
}

type stockPhase string

const (
	stockApplying    stockPhase = "applying"
	stockRollingBack stockPhase = "rolling-back"
	stockRolledBack  stockPhase = "rolled-back"
	stockCompleted   stockPhase = "completed"
	stockFailed      stockPhase = "failed"
)

// stockDecision is what a Pod does about the attempt that the state records.
type stockDecision string

const (
	startUpgrade      stockDecision = "start"
	resumeRollback    stockDecision = "resume rollback"
	alreadyCompleted  stockDecision = "already completed"
	alreadyRolledBack stockDecision = "already rolled back"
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
	requested := stockCheckpoint{
		StateUID: string(state.UID), ChildUID: s.childUID, JobUID: string(s.job.UID), PodUID: s.podUID, Image: s.image,
		TargetHash: stockHash(effective), BaselineHash: stockHash(baseline.image, baseline.config),
		Rollback: request.AutoRollback && baseline.restorable(),
	}
	decision, record, err := s.decide(ctx, state, baseline, requested)
	if err != nil {
		return err
	}
	switch decision {
	case alreadyCompleted:
		return nil
	case alreadyRolledBack:
		return ErrRolledBack
	}
	runner, err := prepare(effective, baseline.config)
	if err != nil {
		return err
	}
	attempt := &stockAttempt{LockedStock: s, current: state, record: record, effective: effective}
	if decision == resumeRollback {
		return attempt.rollBack(ctx, runner, nil)
	}
	return attempt.upgrade(ctx, runner)
}

// decide also returns the record that the attempt continues: requested for a
// new attempt, and the saved one when this Pod resumes its Job's own.
func (s *LockedStock) decide(ctx context.Context, state *corev1.ConfigMap, baseline stockBaseline,
	requested stockCheckpoint) (stockDecision, stockCheckpoint, error) {
	saved, exists, err := s.savedCheckpoint(state)
	if err != nil {
		return "", stockCheckpoint{}, err
	}
	if !exists {
		return startUpgrade, requested, nil
	}
	if saved.ChildUID != requested.ChildUID {
		if err := s.verifySuccession(ctx, baseline, saved, requested); err != nil {
			return "", stockCheckpoint{}, err
		}
		return startUpgrade, requested, nil
	}
	sameAttempt := saved.JobUID == requested.JobUID && saved.Image == requested.Image && saved.TargetHash == requested.TargetHash
	// A completed attempt replaced the baseline with its own release.
	ownRelease := state.Data[StockAttemptKey] == saved.ChildUID && baseline.image == saved.Image &&
		stockHash(baseline.config) == saved.TargetHash
	// Rollback is recorded only for a restorable baseline, which the equal hash
	// still proves, and never for a failed attempt.
	mayRollBack := saved.Rollback && saved.BaselineHash == requested.BaselineHash
	switch {
	case sameAttempt && saved.Phase == stockCompleted && ownRelease:
		return alreadyCompleted, saved, nil
	case sameAttempt && saved.Phase == stockRolledBack && mayRollBack:
		return alreadyRolledBack, saved, nil
	case sameAttempt && saved.Phase != stockCompleted && mayRollBack:
		return resumeRollback, saved, nil
	}
	return "", stockCheckpoint{}, ErrStockRecoveryUnverified
}

// savedCheckpoint decodes the last recorded attempt, if there was one.
// The state ConfigMap is shared with the stock installer: fail closed.
func (s *LockedStock) savedCheckpoint(state *corev1.ConfigMap) (stockCheckpoint, bool, error) {
	record := state.Data[stockCheckpointKey]
	if record == "" && !s.guard.stockMutationRecorded {
		return stockCheckpoint{}, false, nil
	}
	var saved stockCheckpoint
	decoded := json.Unmarshal([]byte(record), &saved) == nil && saved.StateUID == string(state.UID)
	phases := []stockPhase{stockApplying, stockRollingBack, stockRolledBack, stockCompleted, stockFailed}
	if !decoded || !slices.Contains(phases, saved.Phase) {
		return stockCheckpoint{}, false, ErrStockRecoveryUnverified
	}
	return saved, true, nil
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
			written := []string{stockCheckpointKey, "image", "deploy-config", StockAttemptKey}
			differs := func(key string) bool { return current.Data[key] != next.Data[key] }
			if current.UID != next.UID || slices.ContainsFunc(written, differs) {
				return err
			}
			updated = current
		}
		a.current = updated
		return nil
	})
}
