package clusterupgrade

import (
	"context"
	"errors"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type stockTestOperations struct {
	upgrade, rollback func(context.Context) error
}

func (o stockTestOperations) Upgrade(ctx context.Context) error {
	if o.upgrade != nil {
		return o.upgrade(ctx)
	}
	return nil
}

func (o stockTestOperations) Rollback(ctx context.Context) error {
	if o.rollback != nil {
		return o.rollback(ctx)
	}
	return nil
}

func stockTestJob(childUID, uid string) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: LockedStockJobName(childUID), UID: types.UID(uid),
		Labels: map[string]string{ChildUIDLabel: childUID}}}
}

// holdTestStock holds the member's Lease for a Pod that stays alive.
func holdTestStock(t *testing.T, member *fake.Clientset, job *batchv1.Job, childUID string) *LockedStock {
	t.Helper()
	guard, work, err := Acquire(t.Context(), member.CoordinationV1().Leases(Namespace), upgradeJobHolder+childUID, "pod-1", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(guard.stopRenewing)
	lease := &executorLease{member: member, guard: guard, work: work, job: job,
		read: func(context.Context) (*corev1.Pod, *batchv1.Job, error) { return nil, nil, nil }}
	return &LockedStock{executorLease: lease, childUID: childUID, podUID: "pod-1", image: "next"}
}

func TestStockRecoveryRequiresOriginalAttemptAndBaseline(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		autoRollback, noBaseline bool
		change                   func(*LockedStock, *corev1.ConfigMap)
		want                     error
	}{
		{name: "replacement rolls back", autoRollback: true, want: ErrRolledBack},
		{name: "rollback disabled", want: ErrStockRecoveryUnverified},
		{name: "no baseline on first upgrade", autoRollback: true, noBaseline: true, want: ErrStockRecoveryUnverified},
		{name: "different Job UID", autoRollback: true, change: func(s *LockedStock, _ *corev1.ConfigMap) {
			s.job = stockTestJob("child", "replacement-job")
		}, want: ErrStockRecoveryUnverified},
		{name: "different child", autoRollback: true, change: func(s *LockedStock, _ *corev1.ConfigMap) {
			s.childUID = "other-child"
		}, want: ErrStockRecoveryUnverified},
		{name: "recreated state without checkpoint", autoRollback: true, change: func(_ *LockedStock, state *corev1.ConfigMap) {
			state.UID = "replacement-state"
			delete(state.Data, stockCheckpointKey)
		}, want: ErrStockRecoveryUnverified},
		{name: "recreated state", autoRollback: true, change: func(_ *LockedStock, state *corev1.ConfigMap) {
			state.UID = "replacement-state"
		}, want: ErrStockRecoveryUnverified},
		{name: "changed rollback config", autoRollback: true, change: func(_ *LockedStock, state *corev1.ConfigMap) {
			state.Data["deploy-config"] = "unexpected"
		}, want: ErrStockRecoveryUnverified},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			data := map[string]string{"image": "previous", "deploy-config": "baseline", "other": "preserve"}
			if tt.noBaseline {
				delete(data, "image")
				delete(data, "deploy-config")
			}
			job := stockTestJob("child", "job")
			member := fake.NewClientset(&corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: StockStateName, UID: "state"},
				Data:       data,
			}, job, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace}})
			stock := holdTestStock(t, member, job, "child")
			err := stock.Run(StockRequest{DeployConfig: "target", AutoRollback: tt.autoRollback}, func(_, _ string) (StockOperations, error) {
				return stockTestOperations{upgrade: func(context.Context) error { return ErrExecutorInterrupted }}, nil
			})
			if !errors.Is(err, ErrExecutorInterrupted) {
				t.Fatalf("original execution: %v", err)
			}
			stock.podUID = "pod-2"
			stock.guard.stockMutationRecorded = true
			state, err := stock.readState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tt.change != nil {
				tt.change(stock, state)
				if _, err := member.CoreV1().ConfigMaps(Namespace).Update(ctx, state, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			err = stock.Run(StockRequest{DeployConfig: "target", AutoRollback: tt.autoRollback}, func(target, baseline string) (StockOperations, error) {
				if target != "target" || baseline != "baseline" {
					t.Fatalf("prepare received %q and %q", target, baseline)
				}
				return stockTestOperations{
					upgrade:  func(context.Context) error { t.Fatal("replayed upgrade"); return nil },
					rollback: func(context.Context) error { calls++; return nil },
				}, nil
			})
			if !errors.Is(err, tt.want) || (calls == 1) != errors.Is(tt.want, ErrRolledBack) {
				t.Fatalf("replacement: calls=%d, error=%v, expected %v", calls, err, tt.want)
			}
			result, err := stock.readState(ctx)
			if err != nil || result.Data["image"] != data["image"] || result.Data["other"] != "preserve" {
				t.Fatalf("baseline metadata changed: %v, %v", result, err)
			}
			if errors.Is(tt.want, ErrStockRecoveryUnverified) && result.Data[stockCheckpointKey] != state.Data[stockCheckpointKey] {
				t.Fatal("unverified recovery rewrote the original checkpoint")
			}
		})
	}
}

func TestStockRestartsAnInterruptedFirstUpgradeOnlyWithProvenTarget(t *testing.T) {
	ctx := t.Context()
	first := stockTestJob("first", "original-job")
	member := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: StockStateName, UID: "state"},
	}, first, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace}})
	stock := holdTestStock(t, member, first, "first")
	err := stock.Run(StockRequest{DeployConfig: "target", AutoRollback: true}, func(_, _ string) (StockOperations, error) {
		return stockTestOperations{upgrade: func(context.Context) error { return ErrExecutorInterrupted }}, nil
	})
	if !errors.Is(err, ErrExecutorInterrupted) {
		t.Fatalf("first attempt: %v", err)
	}
	stock.job, stock.childUID, stock.podUID = stockTestJob("second", "new-job"), "second", "pod-2"
	for _, target := range []string{"target", "different config"} {
		if target != "target" {
			first.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
			if _, err := member.BatchV1().Jobs(Namespace).UpdateStatus(ctx, first, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		err := stock.Run(StockRequest{DeployConfig: target, AutoRollback: true}, func(_, _ string) (StockOperations, error) {
			t.Fatal("unverified attempt entered installer")
			return nil, nil
		})
		if !errors.Is(err, ErrStockRecoveryUnverified) {
			t.Fatalf("unexpected admission of %s: %v", target, err)
		}
	}
	if err := stock.Run(StockRequest{DeployConfig: "target", AutoRollback: true}, func(_, _ string) (StockOperations, error) {
		return stockTestOperations{}, nil
	}); err != nil {
		t.Fatalf("verified fresh attempt: %v", err)
	}
	state, err := stock.readState(ctx)
	if err != nil || state.Data[StockAttemptKey] != "second" || state.Data["deploy-config"] != "target" {
		t.Fatalf("state: %v, %v", state, err)
	}
}

func TestStockInstallerDoesNotStartInAnInterruptedPod(t *testing.T) {
	job := stockTestJob("child", "job")
	member := fake.NewClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: StockStateName, UID: "state"}},
		job, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace}})
	stock := holdTestStock(t, member, job, "child")
	member.PrependReactor("update", "leases", func(ktesting.Action) (bool, runtime.Object, error) {
		stock.guard.cancel(context.Canceled)
		return false, nil, nil
	})
	err := stock.Run(StockRequest{DeployConfig: "target", AutoRollback: true}, func(_, _ string) (StockOperations, error) {
		return stockTestOperations{upgrade: func(context.Context) error { t.Fatal("the installer ran"); return nil }}, nil
	})
	if !errors.Is(err, ErrExecutorInterrupted) {
		t.Fatalf("interrupted before the installer: %v", err)
	}
}
