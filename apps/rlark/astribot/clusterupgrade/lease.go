package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	coordination "k8s.io/client-go/kubernetes/typed/coordination/v1"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
)

const (
	LeaseName              = "rlark-agent-upgrade"
	Namespace              = "rlark-system"
	leaseDurationSeconds   = 300
	renewPeriod            = time.Minute
	executorHandoffSeconds = leaseDurationSeconds + 60
)

// ErrLeaseLost stops this executor before another holder can write.
var ErrLeaseLost = errors.New("member upgrade lease lost")

// TemporaryAPIError reports an API or network failure that may pass by itself.
func TemporaryAPIError(err error) bool {
	var network net.Error
	var status apierrors.APIStatus
	return apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err) ||
		apierrors.IsServiceUnavailable(err) || apierrors.IsInternalError(err) ||
		(errors.As(err, &status) && (status.Status().Code == 502 || status.Status().Code == 504)) ||
		(errors.As(err, &network) && !errors.Is(err, context.Canceled))
}

func retryMemberAPI(ctx context.Context, action func(context.Context) error) error {
	retryCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var last error
	err := wait.PollUntilContextCancel(retryCtx, time.Second, true, func(call context.Context) (bool, error) {
		last = action(call)
		if TemporaryAPIError(last) {
			return false, nil
		}
		return last == nil, last
	})
	if TemporaryAPIError(last) {
		return errors.Join(err, last)
	}
	return last
}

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
	stop                  sync.Once
}

// Acquire claims the provisioned Lease with an optimistic concurrency check.
// An expired release CLI is fenced by the renewed Lease. A Job executor also
// requires confirmExited to independently prove it terminated.
func Acquire(ctx context.Context, leases coordination.LeaseInterface, holder, executor string, confirmExited func(context.Context, string, string) (bool, error)) (*Guard, context.Context, error) {
	current, err := leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil {
		return nil, ctx, fmt.Errorf("read member upgrade lease: %w", err)
	}
	previous := ptr.Deref(current.Spec.HolderIdentity, "")
	previousExecutor := current.Annotations[executorAnnotation]
	now := time.Now()
	if previous != "" && (previous != holder || previousExecutor != executor) {
		if !leaseLapsed(current, now) {
			return nil, ctx, &LeaseConflict{Holder: previous}
		}
		if previousExecutor == "" || previous != "rlarkctl-release/"+previousExecutor {
			exited, err := confirmExited(ctx, previous, previousExecutor)
			if err != nil {
				return nil, ctx, fmt.Errorf("cannot verify that %q exited: %w", previous, err)
			}
			if !exited {
				return nil, ctx, &LeaseConflict{Holder: previous}
			}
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
	go guard.renew(work, now.Add(leaseDurationSeconds*time.Second))
	return guard, work, nil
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
	current, err := g.leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, errors.Join(ErrLeaseLost, err)
	}
	if err != nil {
		return nil, err
	}
	if !g.owns(current) {
		return nil, errors.Join(ErrLeaseLost, &LeaseConflict{Holder: ptr.Deref(current.Spec.HolderIdentity, "")})
	}
	if leaseExpired(current, time.Now()) {
		return nil, fmt.Errorf("%w: expired", ErrLeaseLost)
	}
	return current, nil
}

func (g *Guard) recordStockMutation(ctx context.Context) error {
	return retryMemberAPI(ctx, func(call context.Context) error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current, err := g.checkedLease(call)
			if err != nil {
				return err
			}
			if current.Annotations[stockMutationAnnotation] == g.executor {
				return nil
			}
			current.Annotations[stockMutationAnnotation] = g.executor
			_, err = g.leases.Update(call, current, metav1.UpdateOptions{})
			return err
		})
	})
}

func (g *Guard) renew(ctx context.Context, expires time.Time) {
	defer close(g.done)
	timer := time.NewTimer(renewPeriod)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			started := time.Now()
			call, cancel := context.WithTimeout(ctx, min(10*time.Second, time.Until(expires)))
			err := g.update(call, false)
			cancel()
			if err == nil {
				expires = started.Add(leaseDurationSeconds * time.Second)
				timer.Reset(renewPeriod)
				continue
			}
			var conflict *LeaseConflict
			if remaining := time.Until(expires); remaining > 0 && !errors.As(err, &conflict) {
				timer.Reset(min(5*time.Second, remaining))
				continue
			}
			g.cancel(errors.Join(ErrLeaseLost, err))
			return
		}
	}
}

func (g *Guard) owns(lease *coordinationv1.Lease) bool {
	return ptr.Deref(lease.Spec.HolderIdentity, "") == g.holder && lease.Annotations[executorAnnotation] == g.executor
}

func (g *Guard) update(ctx context.Context, release bool) error {
	current, err := g.leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if !g.owns(current) {
		return &LeaseConflict{Holder: ptr.Deref(current.Spec.HolderIdentity, "")}
	}
	now := time.Now()
	switch {
	case release:
		current.Spec.HolderIdentity = nil
		delete(current.Annotations, executorAnnotation)
	case leaseExpired(current, now):
		return fmt.Errorf("member upgrade lease expired")
	default:
		current.Spec.RenewTime = ptr.To(metav1.NewMicroTime(now))
	}
	_, err = g.leases.Update(ctx, current, metav1.UpdateOptions{})
	return err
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
	g.stop.Do(func() { g.cancel(context.Canceled) })
	<-g.done
}

// Release stops renewal and clears the Lease if the same executor still owns it.
func (g *Guard) Release(ctx context.Context) error {
	g.stopRenewing()
	return g.update(ctx, true)
}
