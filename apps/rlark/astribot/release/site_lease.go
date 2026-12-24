package release

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coordination "k8s.io/client-go/kubernetes/typed/coordination/v1"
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
	me, _ := os.Hostname()
	if account, err := user.Current(); err == nil {
		me = account.Username + "@" + me
	}
	lease := siteLease{
		leases: r.Site.Core.CoordinationV1().Leases(leaseNamespace),
		holder: fmt.Sprintf("%s %s %s", me, r.Name, uuid.NewString()),
	}
	started := time.Now()
	if err := lease.take(ctx); err != nil {
		return ctx, nil, err
	}
	renewal := clusterupgrade.LeaseRenewal{Duration: leaseSeconds * time.Second, RetryDelay: 5 * time.Second, Renew: lease.renew, Lost: siteLeaseLost}
	renewing, stop := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := renewal.Keep(renewing, started); err != nil {
			stop(fmt.Errorf("the site release lease was not renewed: %w", err))
		}
	}()

	return renewing, func() {
		stop(context.Canceled)
		<-done
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		lease.release(cleanup)
	}, nil
}

// siteLease is the site's release lease as one run, its holder, writes it.
type siteLease struct {
	leases coordination.LeaseInterface
	holder string
}

func (l siteLease) take(ctx context.Context) error {
	now := metav1.NowMicro()
	mine := coordinationv1.LeaseSpec{HolderIdentity: &l.holder, LeaseDurationSeconds: ptr.To(int32(leaseSeconds)), AcquireTime: &now, RenewTime: &now}
	lease, err := l.leases.Get(ctx, leaseName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = l.leases.Create(ctx, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: leaseName, Namespace: leaseNamespace}, Spec: mine}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	other, renewed := ptr.Deref(lease.Spec.HolderIdentity, ""), ptr.Deref(lease.Spec.RenewTime, metav1.MicroTime{})
	if other != "" && time.Since(renewed.Time) < leaseSeconds*time.Second {
		return fmt.Errorf("the site's release is held by %q (renewed %s); one run at a time", other, renewed.UTC().Format(time.RFC3339))
	}
	lease.Spec.HolderIdentity, lease.Spec.LeaseDurationSeconds = mine.HolderIdentity, mine.LeaseDurationSeconds
	lease.Spec.AcquireTime, lease.Spec.RenewTime = &now, &now
	_, err = l.leases.Update(ctx, lease, metav1.UpdateOptions{})
	return err
}

func (l siteLease) renew(ctx context.Context) error {
	now := metav1.NowMicro()
	lease, err := l.leases.Get(ctx, leaseName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if other := ptr.Deref(lease.Spec.HolderIdentity, ""); other != l.holder {
		return fmt.Errorf("%w: %q", errSiteLeaseReplaced, other)
	}
	lease.Spec.RenewTime = &now
	_, err = l.leases.Update(ctx, lease, metav1.UpdateOptions{})
	return err
}

// release deletes the lease while it is still the holder's; one that stays is taken over once it lapses.
func (l siteLease) release(ctx context.Context) {
	lease, err := l.leases.Get(ctx, leaseName, metav1.GetOptions{})
	if err == nil && ptr.Deref(lease.Spec.HolderIdentity, "") == l.holder {
		_ = l.leases.Delete(ctx, leaseName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &lease.UID, ResourceVersion: &lease.ResourceVersion}})
	}
}

// siteLeaseLost: another run holds the lease, or it is gone.
func siteLeaseLost(err error) bool {
	return errors.Is(err, errSiteLeaseReplaced) || apierrors.IsNotFound(err)
}
