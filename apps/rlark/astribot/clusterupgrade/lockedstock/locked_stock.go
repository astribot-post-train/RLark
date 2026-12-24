// Package lockedstock runs the native stock installer under the member Lease, and records the attempt so that
// another Pod can recover it.
package lockedstock

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	checkpointKey = "stock-upgrade-checkpoint"
	// mutationAnnotation of the member Lease outlives a lost state: a stock installer may have changed the member.
	mutationAnnotation = "rlark.io/stock-upgrade-mutation"
)

type LockedStock struct{ *clusterupgrade.ExecutorLease }

func (s *LockedStock) readState(ctx context.Context) (*corev1.ConfigMap, error) {
	states := s.Member.CoreV1().ConfigMaps(clusterupgrade.Namespace)
	return states.Get(ctx, clusterupgrade.StockStateName, metav1.GetOptions{})
}

// Hold acquires the same member Lease as rlarkctl release.
// The old upstream image cannot opt itself in: the member policy pins the
// actual executor digest, and the stock Job and Pod identities are verified.
func Hold(ctx context.Context, member kubernetes.Interface, reader client.Reader,
	identity clusterupgrade.ExecutorIdentity) (*LockedStock, error) {
	policy, err := clusterupgrade.ReadMemberAPI(ctx, func(call context.Context) (*clusterupgrade.JobPolicy, error) {
		return clusterupgrade.ResolveJobPolicy(call, reader)
	})
	if err != nil {
		return nil, clusterupgrade.ExecutorInterrupted(ctx, err)
	}
	if policy == nil || policy.Mode != clusterupgrade.DriverStock {
		return nil, errors.New("member has no enabled locked-stock upgrade policy")
	}
	lease, err := clusterupgrade.AcquireExecutorLease(ctx, member, identity, *policy)
	if err != nil {
		return nil, err
	}
	return &LockedStock{lease}, nil
}

type phase string

const (
	applying    phase = "applying"
	rollingBack phase = "rolling-back"
	rolledBack  phase = "rolled-back"
	completed   phase = "completed"
	failed      phase = "failed"
)

// checkpoint records an attempt in the state. It has no phase until the attempt starts.
type checkpoint struct {
	StateUID, ChildUID, JobUID, PodUID, Image string
	TargetHash, BaselineHash                  string
	Rollback                                  bool
	Phase                                     phase
}

// Operations is the native stock installer behind the durable executor.
type Operations interface {
	Upgrade(context.Context) error
	Rollback(context.Context) error
}

// Request is what the Job asks of the attempt. ConfigFromState reinstalls
// the recorded DeployConfig.
type Request struct {
	DeployConfig                  string
	ConfigFromState, AutoRollback bool
}

// baselineRelease is the installed release that the state records. It is empty
// before the first upgrade.
type baselineRelease struct{ image, config string }

func (b baselineRelease) restorable() bool { return b.image != "" && b.config != "" }

func hash(values ...string) string {
	data, _ := json.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Run marks every error that the Job's next Pod may not meet again: that Pod
// resumes the attempt from its record, whichever step it ended in.
func (s *LockedStock) Run(request Request, prepare func(effective, baseline string) (Operations, error)) error {
	return clusterupgrade.ExecutorInterrupted(s.Work, s.runRecorded(s.Work, request, prepare))
}

// runRecorded persists the direction before invoking the native installer, so that another Pod of the same Job restores
// the original baseline. It never infers a rollback configuration from partially upgraded objects.
func (s *LockedStock) runRecorded(ctx context.Context, request Request,
	prepare func(effective, baseline string) (Operations, error)) error {
	state, err := clusterupgrade.ReadMemberAPI(ctx, s.readState)
	if apierrors.IsNotFound(err) {
		return errors.Join(clusterupgrade.ErrStockRecoveryUnverified, err)
	}
	if err != nil {
		return err
	}
	baseline := baselineRelease{image: state.Data["image"], config: state.Data["deploy-config"]}
	effective := request.DeployConfig
	if request.ConfigFromState {
		effective = baseline.config
	}
	requested := checkpoint{
		StateUID: string(state.UID), ChildUID: s.Identity.ChildUID, JobUID: string(s.JobUID), PodUID: s.Identity.PodUID,
		Image:      s.Policy.ExecutorImage,
		TargetHash: hash(effective), BaselineHash: hash(baseline.image, baseline.config),
		Rollback: request.AutoRollback && baseline.restorable(),
	}
	record, err := s.recordToContinue(ctx, state, baseline, requested)
	if err != nil {
		return err
	}
	switch record.Phase {
	case completed:
		return nil
	case rolledBack:
		return clusterupgrade.ErrRolledBack
	}
	runner, err := prepare(effective, baseline.config)
	if err != nil {
		return err
	}
	run := &attempt{LockedStock: s, current: state, record: record, effective: effective}
	if record.Phase == "" {
		return run.upgrade(ctx, runner)
	}
	return run.rollBack(ctx, runner, nil)
}

// recordToContinue is the record of the attempt that this Pod works on: requested for a new
// attempt, and the saved one when this Pod resumes its Job's own.
func (s *LockedStock) recordToContinue(ctx context.Context, state *corev1.ConfigMap, baseline baselineRelease,
	requested checkpoint) (checkpoint, error) {
	saved, exists, err := s.savedCheckpoint(state)
	if err != nil || !exists {
		return requested, err
	}
	if saved.ChildUID != requested.ChildUID {
		return requested, s.verifySuccession(ctx, baseline, saved, requested)
	}
	sameRequest := saved.JobUID == requested.JobUID &&
		saved.Image == requested.Image && saved.TargetHash == requested.TargetHash
	// Rollback is recorded only for a restorable baseline, which the equal hash
	// still proves, and never for a failed attempt.
	canRestore := saved.Phase != completed && saved.Rollback && saved.BaselineHash == requested.BaselineHash
	// A completed attempt replaced the baseline with its own release.
	installed := saved.Phase == completed && state.Data[clusterupgrade.StockAttemptKey] == saved.ChildUID &&
		baseline.image == saved.Image && hash(baseline.config) == saved.TargetHash
	if !sameRequest || !(canRestore || installed) {
		return checkpoint{}, clusterupgrade.ErrStockRecoveryUnverified
	}
	return saved, nil
}

// savedCheckpoint decodes the last recorded attempt, if there was one.
// The state ConfigMap is shared with the stock installer: fail closed.
func (s *LockedStock) savedCheckpoint(state *corev1.ConfigMap) (checkpoint, bool, error) {
	record := state.Data[checkpointKey]
	if record == "" && s.Guard.Annotations[mutationAnnotation] == "" {
		return checkpoint{}, false, nil
	}
	var saved checkpoint
	if json.Unmarshal([]byte(record), &saved) != nil || saved.StateUID != string(state.UID) {
		return checkpoint{}, false, clusterupgrade.ErrStockRecoveryUnverified
	}
	return saved, true, nil
}

// verifySuccession admits a new attempt after another one's checkpoint. An
// interrupted one must agree on the target or baseline, and its Job must have stopped.
func (s *LockedStock) verifySuccession(ctx context.Context, baseline baselineRelease,
	saved, requested checkpoint) error {
	if saved.Phase != applying && saved.Phase != rollingBack {
		return nil
	}
	sameTarget := saved.TargetHash == requested.TargetHash
	restoresBaseline := baseline.restorable() && requested.TargetHash == hash(baseline.config)
	if saved.BaselineHash != requested.BaselineHash || (!sameTarget && !restoresBaseline) {
		return clusterupgrade.ErrStockRecoveryUnverified
	}
	exited, err := clusterupgrade.FormerJobExited(ctx, s.Member,
		[]string{clusterupgrade.LockedStockJobName(saved.ChildUID)}, saved.ChildUID, saved.JobUID, "")
	if err == nil && !exited {
		return clusterupgrade.ErrStockRecoveryUnverified
	}
	return err
}

type attempt struct {
	*LockedStock
	current   *corev1.ConfigMap
	record    checkpoint
	effective string
}

func (a *attempt) upgrade(ctx context.Context, runner Operations) error {
	if err := a.write(ctx, applying); err != nil {
		return err
	}
	if err := a.beforeMutation(ctx); err != nil {
		return err
	}
	err := runner.Upgrade(ctx)
	if err == nil {
		return a.write(ctx, completed)
	}
	if clusterupgrade.Resumable(ctx, err) {
		return err
	}
	if !a.record.Rollback {
		return errors.Join(a.write(ctx, failed), err)
	}
	return a.rollBack(ctx, runner, err)
}

func (a *attempt) rollBack(ctx context.Context, runner Operations, upgradeErr error) error {
	if err := a.write(ctx, rollingBack); err != nil {
		return errors.Join(clusterupgrade.ErrRollbackFailed, upgradeErr, err)
	}
	if err := a.beforeMutation(ctx); err != nil {
		return err
	}
	err := runner.Rollback(ctx)
	if err == nil {
		err = a.write(ctx, rolledBack)
	}
	if err != nil {
		return errors.Join(clusterupgrade.ErrRollbackFailed, upgradeErr, err)
	}
	return errors.Join(clusterupgrade.ErrRolledBack, upgradeErr)
}

// beforeMutation also stops an attempt whose Pod was interrupted while the
// record was written, before the installer changes anything.
func (a *attempt) beforeMutation(ctx context.Context) error {
	if err := a.Guard.Annotate(ctx, mutationAnnotation); err != nil {
		return err
	}
	return ctx.Err()
}

func (a *attempt) write(ctx context.Context, reached phase) error {
	a.record.Phase = reached
	encoded, _ := json.Marshal(a.record)
	next := a.current.DeepCopy()
	if next.Data == nil {
		next.Data = map[string]string{}
	}
	next.Data[checkpointKey] = string(encoded)
	if reached == completed {
		next.Data["image"], next.Data["deploy-config"] = a.record.Image, a.effective
		next.Data[clusterupgrade.StockAttemptKey] = a.record.ChildUID
	}
	return clusterupgrade.RetryMemberAPI(ctx, func(call context.Context) error {
		if err := a.Check(call); err != nil {
			return err
		}
		updated, err := a.Member.CoreV1().ConfigMaps(clusterupgrade.Namespace).Update(call, next, metav1.UpdateOptions{})
		if err != nil {
			// A timed-out update may have succeeded before its response was lost.
			var readErr error
			if updated, readErr = a.readState(call); readErr != nil {
				return errors.Join(err, readErr)
			}
			if !sameRecord(updated, next) {
				return err
			}
		}
		a.current = updated
		return nil
	})
}

// sameRecord reports whether live holds everything that an attempt writes into the state.
func sameRecord(live, next *corev1.ConfigMap) bool {
	written := []string{checkpointKey, "image", "deploy-config", clusterupgrade.StockAttemptKey}
	differs := func(key string) bool { return live.Data[key] != next.Data[key] }
	return live.UID == next.UID && !slices.ContainsFunc(written, differs)
}
