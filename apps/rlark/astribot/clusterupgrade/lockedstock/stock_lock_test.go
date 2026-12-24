package lockedstock

import (
	"context"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestLockedStockSharesReleaseLeaseAndFencesState(t *testing.T) {
	ctx := t.Context()
	state := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.StockStateName, Namespace: apis.Namespace, UID: "state", ResourceVersion: "12"},
		Data: map[string]string{"deploy-config": "original", "other": "preserved"}}
	identity := memberlease.ExecutorIdentity{ChildUID: "child", PodName: "stock-pod", PodUID: "stock-pod"}
	job := stockTestJob(identity.ChildUID, "job")
	pod := stockTestPod(job, identity.PodName)
	member := fake.NewClientset(job, pod, state, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: memberlease.LeaseName, Namespace: apis.Namespace}})
	reader := stockTestPolicy(t)
	leases := member.CoordinationV1().Leases(apis.Namespace)
	releaseGuard, _, err := memberlease.Acquire(ctx, leases, "rlarkctl-release/run", "run", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Hold(ctx, member, reader, identity); err == nil {
		t.Fatal("stock installer entered while release held the Lease")
	}
	if err := releaseGuard.Release(ctx); err != nil {
		t.Fatal(err)
	}
	podReads := 0
	member.PrependReactor("get", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		podReads++
		if podReads == 1 {
			return true, nil, apierrors.NewServiceUnavailable("member API restarting")
		}
		return false, nil, nil
	})
	stock, err := Hold(ctx, member, reader, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stock.Finish(nil, "release") }()
	if guard, _, err := memberlease.Acquire(ctx, leases, "rlarkctl-release/next", "next", neverExited); err == nil {
		_ = guard.Release(ctx)
		t.Fatal("release entered while stock installer held the Lease")
	}
	if err := stock.Run(Request{DeployConfig: "effective", AutoRollback: true}, func(_, _ string) (Operations, error) {
		return stockTestOperations{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	read, err := stock.readState(ctx)
	if err != nil || read.Data["deploy-config"] != "effective" || read.Data["other"] != "preserved" || read.Data[clusterupgrade.StockAttemptKey] != identity.ChildUID {
		t.Fatalf("state = %v, %v", read, err)
	}
	if err := stock.Run(Request{DeployConfig: "effective", AutoRollback: true}, func(_, _ string) (Operations, error) {
		t.Fatal("a completed attempt prepared the installer again")
		return nil, nil
	}); err != nil {
		t.Fatalf("retry did not recognize the recorded success: %v", err)
	}
	if err := member.CoreV1().Pods(apis.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := stock.Check(ctx); err == nil {
		t.Fatal("deleted executor wrote state")
	}
	stock.Finish(nil, "release")
	if err := stock.Check(ctx); err == nil {
		// The stale Pod is fenced independently of the caller's context.
		t.Fatalf("stale Pod check = %v", err)
	}
}

func neverExited(context.Context, string, string) (bool, error) { return false, nil }
