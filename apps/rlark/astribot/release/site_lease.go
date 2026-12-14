package release

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"time"

	"github.com/google/uuid"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

const (
	leaseNamespace = "default"
	leaseName      = "rlark-release"
	leaseSeconds   = 300
)

var errSiteLeaseReplaced = errors.New("site release lease was taken by another holder")

// hold takes the site's release lease for the run and renews it while the run goes on: two people never change one
// site at once. A lease nobody renewed for its duration is taken over; its holder names who runs which release.
func (r *Run) hold(ctx context.Context) (context.Context, func(), error) {
	leases := r.Site.Core.CoordinationV1().Leases(leaseNamespace)
	me, _ := os.Hostname()
	if account, err := user.Current(); err == nil {
		me = account.Username + "@" + me
	}
	holder := fmt.Sprintf("%s %s %s", me, r.Name, uuid.NewString())
	write := func(ctx context.Context, renewing bool) error {
		now := metav1.NowMicro()
		lease, err := leases.Get(ctx, leaseName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) && !renewing {
			_, err = leases.Create(ctx, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: leaseName, Namespace: leaseNamespace},
				Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder, LeaseDurationSeconds: ptr.To(int32(leaseSeconds)), AcquireTime: &now, RenewTime: &now}}, metav1.CreateOptions{})
			return err
		}
		if err != nil {
			return err
		}
		other, renewed := ptr.Deref(lease.Spec.HolderIdentity, ""), ptr.Deref(lease.Spec.RenewTime, metav1.MicroTime{})
		if renewing && other != holder {
			return fmt.Errorf("%w: %q", errSiteLeaseReplaced, other)
		}
		if other != "" && other != holder && time.Since(renewed.Time) < leaseSeconds*time.Second {
			return fmt.Errorf("the site's release is held by %q (renewed %s); one run at a time", other, renewed.UTC().Format(time.RFC3339))
		}
		if other != holder {
			lease.Spec.AcquireTime = &now
		}
		lease.Spec.HolderIdentity, lease.Spec.RenewTime, lease.Spec.LeaseDurationSeconds = &holder, &now, ptr.To(int32(leaseSeconds))
		_, err = leases.Update(ctx, lease, metav1.UpdateOptions{})
		return err
	}
	started := time.Now()
	if err := write(ctx, false); err != nil {
		return ctx, nil, err
	}
	renewing, stop := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := renewSiteLease(renewing, started, leaseSeconds*time.Second, 5*time.Second, func(call context.Context) error {
			return write(call, true)
		}); err != nil {
			stop(err)
		}
	}()

	return renewing, func() {
		stop(context.Canceled)
		<-done
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		lease, err := leases.Get(cleanup, leaseName, metav1.GetOptions{})
		if err == nil && ptr.Deref(lease.Spec.HolderIdentity, "") == holder {
			_ = leases.Delete(cleanup, leaseName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &lease.UID, ResourceVersion: &lease.ResourceVersion}})
		}
	}, nil
}

// renewSiteLease retries bounded API failures while the last confirmed renewal
// is still valid. Loss of the observed holder fences the release immediately.
func renewSiteLease(ctx context.Context, started time.Time, duration, retryDelay time.Duration, renew func(context.Context) error) error {
	expires := started.Add(duration)
	timer := time.NewTimer(max(0, time.Until(started.Add(duration/5))))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		at := time.Now()
		if !at.Before(expires) {
			return errors.New("the site release lease expired")
		}
		call, cancel := context.WithTimeout(ctx, min(10*time.Second, time.Until(expires)))
		err := renew(call)
		cancel()
		if err == nil {
			expires = at.Add(duration)
			timer.Reset(max(0, time.Until(at.Add(duration/5))))
			continue
		}
		if errors.Is(err, errSiteLeaseReplaced) || apierrors.IsNotFound(err) || time.Until(expires) <= 0 {
			return fmt.Errorf("the site release lease was not renewed: %w", err)
		}
		timer.Reset(min(retryDelay, time.Until(expires)))
	}
}
