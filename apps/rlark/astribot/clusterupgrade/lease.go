package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coordination "k8s.io/client-go/kubernetes/typed/coordination/v1"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
)

const (
	LeaseName              = "rlark-agent-upgrade"
	Namespace              = "rlark-system"
	leaseDurationSeconds   = 300
	executorHandoffSeconds = leaseDurationSeconds + 60
	upgradeJobHolder       = "upgrade-job/"
	// ReleaseHolder and the run ID of an rlarkctl release name its Lease holder.
	ReleaseHolder = "rlarkctl-release/"
)

// ErrLeaseLost stops this executor before another holder can write.
var ErrLeaseLost = errors.New("member upgrade lease lost")

const executorAnnotation = "rlark.io/upgrade-executor"
const stockMutationAnnotation = "rlark.io/stock-upgrade-mutation"

// LeaseConflict describes who must release the member cluster before it can be
// changed. Job executors require independent termination evidence.
type LeaseConflict struct {
	Holder string
}

func (e *LeaseConflict) Error() string {
	return fmt.Sprintf("member upgrade lease held by %q", e.Holder)
}

// Guard owns a provisioned member-cluster Lease for exactly one executor.
type Guard struct {
	leases                coordination.LeaseInterface
	holder                string
	executor              string
	stockMutationRecorded bool
	cancel                context.CancelCauseFunc
	done                  chan struct{}
}

// exitProof independently proves that the executor of a Lease holder terminated.
type exitProof func(ctx context.Context, holder, executor string) (bool, error)

// Acquire claims the provisioned Lease with an optimistic concurrency check.
func Acquire(ctx context.Context, leases coordination.LeaseInterface, holder, executor string, confirmExited exitProof) (*Guard, context.Context, error) {
	current, err := leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil {
		return nil, ctx, fmt.Errorf("read member upgrade lease: %w", err)
	}
	now := time.Now()
	previous := ptr.Deref(current.Spec.HolderIdentity, "")
	free := previous == "" || (previous == holder && current.Annotations[executorAnnotation] == executor)
	if !free {
		if err := verifyLapsedHolder(ctx, current, now, confirmExited); err != nil {
			return nil, ctx, err
		}
	}
	if current.Annotations == nil {
		current.Annotations = map[string]string{}
	}
	current.Annotations[executorAnnotation] = executor
	current.Spec.HolderIdentity = ptr.To(holder)
	current.Spec.AcquireTime = ptr.To(metav1.NewMicroTime(now))
	current.Spec.RenewTime = ptr.To(metav1.NewMicroTime(now))
	current.Spec.LeaseDurationSeconds = ptr.To(int32(leaseDurationSeconds))
	if _, err := leases.Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		return nil, ctx, fmt.Errorf("claim member upgrade lease: %w", err)
	}
	work, cancel := context.WithCancelCause(ctx)
	guard := &Guard{leases: leases, holder: holder, executor: executor,
		stockMutationRecorded: current.Annotations[stockMutationAnnotation] != "", cancel: cancel, done: make(chan struct{})}
	go guard.renew(work, now)
	return guard, work, nil
}

// verifyLapsedHolder lets the Lease be taken from another holder once it lapsed.
// An expired release CLI is fenced by the renewed Lease; a Job executor must
// also be proven to have terminated.
func verifyLapsedHolder(ctx context.Context, lease *coordinationv1.Lease, now time.Time, confirmExited exitProof) error {
	holder, executor := *lease.Spec.HolderIdentity, lease.Annotations[executorAnnotation]
	if !leaseLapsed(lease, now) {
		return &LeaseConflict{Holder: holder}
	}
	releaseCLI := executor != "" && holder == ReleaseHolder+executor
	if releaseCLI {
		return nil
	}
	exited, err := confirmExited(ctx, holder, executor)
	if err != nil {
		return fmt.Errorf("cannot verify that %q exited: %w", holder, err)
	}
	if !exited {
		return &LeaseConflict{Holder: holder}
	}
	return nil
}

// Check fences each workload write against the current Lease holder.
func (g *Guard) Check(ctx context.Context) error {
	_, err := g.checkedLease(ctx)
	return err
}

func (g *Guard) checkedLease(ctx context.Context) (*coordinationv1.Lease, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	current, err := g.ownedLease(ctx)
	if apierrors.IsNotFound(err) || heldByAnother(err) {
		return nil, errors.Join(ErrLeaseLost, err)
	}
	if err != nil {
		return nil, err
	}
	if leaseExpired(current, time.Now()) {
		return nil, fmt.Errorf("%w: expired", ErrLeaseLost)
	}
	return current, nil
}

func (g *Guard) recordStockMutation(ctx context.Context) error {
	return retryMemberAPI(ctx, func(call context.Context) error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error { return g.markStockMutation(call) })
	})
}

func (g *Guard) markStockMutation(ctx context.Context) error {
	current, err := g.checkedLease(ctx)
	if err != nil || current.Annotations[stockMutationAnnotation] == g.executor {
		return err
	}
	current.Annotations[stockMutationAnnotation] = g.executor
	_, err = g.leases.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

func (g *Guard) renew(ctx context.Context, claimed time.Time) {
	defer close(g.done)
	renewal := LeaseRenewal{
		Duration: leaseDurationSeconds * time.Second, RetryDelay: 5 * time.Second,
		Renew: func(call context.Context) error { return g.update(call, extendLease) },
		Lost:  heldByAnother,
	}
	if err := renewal.Keep(ctx, claimed); err != nil {
		g.cancel(errors.Join(ErrLeaseLost, err))
	}
}

// ownedLease reads the Lease, with a LeaseConflict once it names another holder or executor.
func (g *Guard) ownedLease(ctx context.Context) (*coordinationv1.Lease, error) {
	current, err := g.leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	holder := ptr.Deref(current.Spec.HolderIdentity, "")
	if holder != g.holder || current.Annotations[executorAnnotation] != g.executor {
		return nil, &LeaseConflict{Holder: holder}
	}
	return current, nil
}

func heldByAnother(err error) bool {
	var conflict *LeaseConflict
	return errors.As(err, &conflict)
}

// update writes a change to the Lease while the same executor still owns it.
func (g *Guard) update(ctx context.Context, change func(*coordinationv1.Lease) error) error {
	current, err := g.ownedLease(ctx)
	if err != nil {
		return err
	}
	if err := change(current); err != nil {
		return err
	}
	_, err = g.leases.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

func extendLease(lease *coordinationv1.Lease) error {
	now := time.Now()
	if leaseExpired(lease, now) {
		return errors.New("member upgrade lease expired")
	}
	lease.Spec.RenewTime = ptr.To(metav1.NewMicroTime(now))
	return nil
}

func clearLease(lease *coordinationv1.Lease) error {
	lease.Spec.HolderIdentity = nil
	delete(lease.Annotations, executorAnnotation)
	return nil
}

// leaseLapsed reports renewal data that is present and past due. Another
// holder without renewal data is never presumed to have expired.
func leaseLapsed(lease *coordinationv1.Lease, now time.Time) bool {
	return lease.Spec.RenewTime != nil && lease.Spec.LeaseDurationSeconds != nil &&
		!now.Before(lease.Spec.RenewTime.Add(time.Duration(*lease.Spec.LeaseDurationSeconds)*time.Second))
}

// leaseExpired fails closed for the current holder: missing renewal data counts as expired.
func leaseExpired(lease *coordinationv1.Lease, now time.Time) bool {
	return lease.Spec.RenewTime == nil || lease.Spec.LeaseDurationSeconds == nil || leaseLapsed(lease, now)
}

func (g *Guard) stopRenewing() {
	g.cancel(context.Canceled)
	<-g.done
}

// Release stops renewal and clears the Lease if the same executor still owns it.
func (g *Guard) Release(ctx context.Context) error {
	g.stopRenewing()
	return g.update(ctx, clearLease)
}
