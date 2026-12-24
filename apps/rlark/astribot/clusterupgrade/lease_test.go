package clusterupgrade

import (
	"context"
	"errors"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

func TestMemberUpgradeLeaseExcludesWritersOnlyOnSameCluster(t *testing.T) {
	ctx := t.Context()
	object := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace}}
	first := fake.NewClientset(object.DeepCopy()).CoordinationV1().Leases(Namespace)
	second := fake.NewClientset(object.DeepCopy()).CoordinationV1().Leases(Namespace)
	guard, work, err := Acquire(ctx, first, "upgrade-job/one", "pod-one", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Release(context.Background()) })
	_, _, err = Acquire(ctx, first, "rlarkctl-release/one", "run-one", neverExited)
	var conflict *LeaseConflict
	if !errors.As(err, &conflict) || conflict.Holder != "upgrade-job/one" {
		t.Fatalf("holder was not reported: %v", err)
	}
	other, _, err := Acquire(ctx, second, "upgrade-job/two", "pod-two", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Release(context.Background()) })
	if err := guard.Check(work); err != nil {
		t.Fatal(err)
	}
}

func TestExpiredMemberUpgradeLeaseNeedsExitEvidence(t *testing.T) {
	ctx := t.Context()
	object := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace, Annotations: map[string]string{executorAnnotation: "old-pod"}},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity: ptr.To("upgrade-job/old"), RenewTime: ptr.To(metav1.NewMicroTime(time.Now().Add(-time.Hour))),
			LeaseDurationSeconds: ptr.To(int32(300)),
		},
	}
	leases := fake.NewClientset(object).CoordinationV1().Leases(Namespace)
	if guard, _, err := Acquire(ctx, leases, "upgrade-job/new", "new-pod", neverExited); err == nil {
		_ = guard.Release(ctx)
		t.Fatal("expiry was treated as evidence of exit")
	}
	guard, _, err := Acquire(ctx, leases, "upgrade-job/new", "new-pod", func(_ context.Context, holder, executor string) (bool, error) {
		return holder == "upgrade-job/old" && executor == "old-pod", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Release(context.Background()) })
	if err := guard.Release(ctx); err != nil {
		t.Fatal(err)
	}
	released, err := leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil || released.Spec.HolderIdentity != nil {
		t.Fatalf("lease was not released: %v, %v", released, err)
	}
}

func TestExpiredReleaseLeaseCanBeRecoveredAndFencesOriginalWriter(t *testing.T) {
	ctx := t.Context()
	leases := fake.NewClientset(&coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace}}).CoordinationV1().Leases(Namespace)
	first, work, err := Acquire(ctx, leases, "rlarkctl-release/old", "old", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Release(ctx) }()
	current, err := leases.Get(ctx, LeaseName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	current.Spec.RenewTime = ptr.To(metav1.NewMicroTime(time.Now().Add(-time.Hour)))
	if _, err := leases.Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := first.Check(work); err == nil {
		t.Fatal("expired CLI can still write")
	}
	next, nextWork, err := Acquire(ctx, leases, "upgrade-job/next", "pod/uid", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = next.Release(ctx) }()
	var conflict *LeaseConflict
	if err := first.Release(ctx); !errors.As(err, &conflict) {
		t.Fatalf("stale release erased its successor: %v", err)
	}
	if err := next.Check(nextWork); err != nil {
		t.Fatal(err)
	}
}

func neverExited(context.Context, string, string) (bool, error) { return false, nil }

func TestPermanentMemberAPIErrorIsReportedOnce(t *testing.T) {
	err := retryMemberAPI(t.Context(), func(ctx context.Context) error {
		return retryMemberAPI(ctx, func(context.Context) error { return ErrLeaseLost })
	})
	if !errors.Is(err, ErrLeaseLost) || err.Error() != ErrLeaseLost.Error() {
		t.Fatalf("permanent error %q", err)
	}
}

func TestALeaseThatCannotBeRenewedStopsItsHolderWhenItLapses(t *testing.T) {
	outage := errors.New("the API is away")
	attempts := 0
	renewal := LeaseRenewal{
		Duration: 100 * time.Millisecond, RetryDelay: 10 * time.Millisecond,
		Renew: func(context.Context) error { attempts++; return outage }, Lost: func(error) bool { return false },
	}
	claimed := time.Now()
	if err := renewal.Keep(t.Context(), claimed); err == nil || attempts < 2 || time.Since(claimed) < renewal.Duration {
		t.Fatalf("%v after %d renewals and %s", err, attempts, time.Since(claimed))
	}
}
