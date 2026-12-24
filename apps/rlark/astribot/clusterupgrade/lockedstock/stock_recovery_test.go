package lockedstock

import (
	"context"
	"errors"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	runtimefake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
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

const digest = "sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

const testImage = "registry.example/upgrade@" + digest

func stockTestJob(childUID, uid string) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: clusterupgrade.Namespace, Name: clusterupgrade.LockedStockJobName(childUID), UID: types.UID(uid),
		Labels: map[string]string{clusterupgrade.ChildUIDLabel: childUID}}}
}

func stockTestPod(job *batchv1.Job, name string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: clusterupgrade.Namespace, UID: types.UID(name),
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))}},
		Spec: corev1.PodSpec{ServiceAccountName: clusterupgrade.StockJobServiceAccount, Containers: []corev1.Container{{Name: "upgrade", Image: testImage}}}}
}

// stockTestPolicy reads the policy of a member that lets testImage run the locked stock installer.
func stockTestPolicy(t *testing.T) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.PolicyConfigMap, Namespace: clusterupgrade.Namespace},
		Data:       map[string]string{"mode": clusterupgrade.DriverStock, "executorImage": testImage},
	}).Build()
}

// runIn lets the attempt go on in a new Pod of job.
func runIn(t *testing.T, stock *LockedStock, job *batchv1.Job, childUID, podName string) {
	t.Helper()
	if _, err := stock.Member.CoreV1().Pods(clusterupgrade.Namespace).Create(t.Context(), stockTestPod(job, podName), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	stock.JobUID = job.UID
	stock.Identity = clusterupgrade.ExecutorIdentity{ChildUID: childUID, PodName: podName, PodUID: podName}
}

// holdTestStock holds the member's Lease for a Pod of job.
func holdTestStock(t *testing.T, member *fake.Clientset, job *batchv1.Job, childUID string) *LockedStock {
	t.Helper()
	if _, err := member.CoreV1().Pods(clusterupgrade.Namespace).Create(t.Context(), stockTestPod(job, "pod-1"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	stock, err := Hold(t.Context(), member, stockTestPolicy(t), clusterupgrade.ExecutorIdentity{ChildUID: childUID, PodName: "pod-1", PodUID: "pod-1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stock.Finish(context.Background(), clusterupgrade.ErrExecutorInterrupted, "") })
	return stock
}

func TestStockRecoveryRequiresOriginalAttemptAndBaseline(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		autoRollback, noBaseline bool
		change                   func(*LockedStock, *corev1.ConfigMap)
		want                     error
	}{
		{name: "replacement rolls back", autoRollback: true, want: clusterupgrade.ErrRolledBack},
		{name: "rollback disabled", want: clusterupgrade.ErrStockRecoveryUnverified},
		{name: "no baseline on first upgrade", autoRollback: true, noBaseline: true, want: clusterupgrade.ErrStockRecoveryUnverified},
		{name: "different Job UID", autoRollback: true, change: func(s *LockedStock, _ *corev1.ConfigMap) {
			s.JobUID = "replacement-job"
		}, want: clusterupgrade.ErrStockRecoveryUnverified},
		{name: "different child", autoRollback: true, change: func(s *LockedStock, _ *corev1.ConfigMap) {
			s.Identity.ChildUID = "other-child"
		}, want: clusterupgrade.ErrStockRecoveryUnverified},
		{name: "recreated state without checkpoint", autoRollback: true, change: func(_ *LockedStock, state *corev1.ConfigMap) {
			state.UID = "replacement-state"
			delete(state.Data, checkpointKey)
		}, want: clusterupgrade.ErrStockRecoveryUnverified},
		{name: "recreated state", autoRollback: true, change: func(_ *LockedStock, state *corev1.ConfigMap) {
			state.UID = "replacement-state"
		}, want: clusterupgrade.ErrStockRecoveryUnverified},
		{name: "changed rollback config", autoRollback: true, change: func(_ *LockedStock, state *corev1.ConfigMap) {
			state.Data["deploy-config"] = "unexpected"
		}, want: clusterupgrade.ErrStockRecoveryUnverified},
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
				ObjectMeta: metav1.ObjectMeta{Namespace: clusterupgrade.Namespace, Name: clusterupgrade.StockStateName, UID: "state"},
				Data:       data,
			}, job, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.LeaseName, Namespace: clusterupgrade.Namespace}})
			stock := holdTestStock(t, member, job, "child")
			err := stock.Run(Request{DeployConfig: "target", AutoRollback: tt.autoRollback}, func(_, _ string) (Operations, error) {
				return stockTestOperations{upgrade: func(context.Context) error { return clusterupgrade.ErrExecutorInterrupted }}, nil
			})
			if !errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
				t.Fatalf("original execution: %v", err)
			}
			runIn(t, stock, job, "child", "pod-2")
			stock.Guard.Annotations[mutationAnnotation] = "pod-1"
			state, err := stock.readState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tt.change != nil {
				tt.change(stock, state)
				if _, err := member.CoreV1().ConfigMaps(clusterupgrade.Namespace).Update(ctx, state, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			err = stock.Run(Request{DeployConfig: "target", AutoRollback: tt.autoRollback}, func(target, baseline string) (Operations, error) {
				if target != "target" || baseline != "baseline" {
					t.Fatalf("prepare received %q and %q", target, baseline)
				}
				return stockTestOperations{
					upgrade:  func(context.Context) error { t.Fatal("replayed upgrade"); return nil },
					rollback: func(context.Context) error { calls++; return nil },
				}, nil
			})
			if !errors.Is(err, tt.want) || (calls == 1) != errors.Is(tt.want, clusterupgrade.ErrRolledBack) {
				t.Fatalf("replacement: calls=%d, error=%v, expected %v", calls, err, tt.want)
			}
			result, err := stock.readState(ctx)
			if err != nil || result.Data["image"] != data["image"] || result.Data["other"] != "preserve" {
				t.Fatalf("baseline metadata changed: %v, %v", result, err)
			}
			if errors.Is(tt.want, clusterupgrade.ErrStockRecoveryUnverified) && result.Data[checkpointKey] != state.Data[checkpointKey] {
				t.Fatal("unverified recovery rewrote the original checkpoint")
			}
		})
	}
}

func TestStockRestartsAnInterruptedFirstUpgradeOnlyWithProvenTarget(t *testing.T) {
	ctx := t.Context()
	first := stockTestJob("first", "original-job")
	member := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: clusterupgrade.Namespace, Name: clusterupgrade.StockStateName, UID: "state"},
	}, first, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.LeaseName, Namespace: clusterupgrade.Namespace}})
	stock := holdTestStock(t, member, first, "first")
	err := stock.Run(Request{DeployConfig: "target", AutoRollback: true}, func(_, _ string) (Operations, error) {
		return stockTestOperations{upgrade: func(context.Context) error { return clusterupgrade.ErrExecutorInterrupted }}, nil
	})
	if !errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
		t.Fatalf("first attempt: %v", err)
	}
	second := stockTestJob("second", "new-job")
	if _, err := member.BatchV1().Jobs(clusterupgrade.Namespace).Create(ctx, second, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	runIn(t, stock, second, "second", "pod-2")
	for _, target := range []string{"target", "different config"} {
		if target != "target" {
			first.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
			if _, err := member.BatchV1().Jobs(clusterupgrade.Namespace).UpdateStatus(ctx, first, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		err := stock.Run(Request{DeployConfig: target, AutoRollback: true}, func(_, _ string) (Operations, error) {
			t.Fatal("unverified attempt entered installer")
			return nil, nil
		})
		if !errors.Is(err, clusterupgrade.ErrStockRecoveryUnverified) {
			t.Fatalf("unexpected admission of %s: %v", target, err)
		}
	}
	if err := stock.Run(Request{DeployConfig: "target", AutoRollback: true}, func(_, _ string) (Operations, error) {
		return stockTestOperations{}, nil
	}); err != nil {
		t.Fatalf("verified fresh attempt: %v", err)
	}
	state, err := stock.readState(ctx)
	if err != nil || state.Data[clusterupgrade.StockAttemptKey] != "second" || state.Data["deploy-config"] != "target" {
		t.Fatalf("state: %v, %v", state, err)
	}
}

func TestStockInstallerDoesNotStartInAnInterruptedPod(t *testing.T) {
	job := stockTestJob("child", "job")
	member := fake.NewClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: clusterupgrade.Namespace, Name: clusterupgrade.StockStateName, UID: "state"}},
		job, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.LeaseName, Namespace: clusterupgrade.Namespace}})
	stock := holdTestStock(t, member, job, "child")
	member.PrependReactor("update", "leases", func(ktesting.Action) (bool, runtime.Object, error) {
		_ = stock.Finish(t.Context(), clusterupgrade.ErrExecutorInterrupted, "")
		return false, nil, nil
	})
	err := stock.Run(Request{DeployConfig: "target", AutoRollback: true}, func(_, _ string) (Operations, error) {
		return stockTestOperations{upgrade: func(context.Context) error { t.Fatal("the installer ran"); return nil }}, nil
	})
	if !errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
		t.Fatalf("interrupted before the installer: %v", err)
	}
}
