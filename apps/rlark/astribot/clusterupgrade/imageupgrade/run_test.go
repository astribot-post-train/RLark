package imageupgrade

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	runtimefake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const digest = "sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

const imagesConfig = `apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
kubernetes:
  agent-image: registry.example/agent@` + digest + `
  image: registry.example/tools@` + digest + "\n"

func TestClusterOnlyRunnerChecksPodIdentityAndKeepsTemplate(t *testing.T) {
	const childUID = "10000000-0000-4000-8000-000000000001"
	image := "registry.example/upgrade@" + digest
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: "upgrade-attempt-" + childUID, Namespace: clusterupgrade.Namespace, UID: "local-job",
		Labels: map[string]string{"rlark.io/cluster-upgrade-job-uid": childUID},
	}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "executor", Namespace: clusterupgrade.Namespace, UID: "local-pod",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))}},
		Spec: corev1.PodSpec{
			ServiceAccountName: clusterupgrade.JobServiceAccount,
			Containers:         []corev1.Container{{Name: "upgrade", Image: image}},
		},
	}
	object := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "site-agent", Namespace: clusterupgrade.Namespace, UID: "stable-deployment"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			HostNetwork: true, Containers: []corev1.Container{{
				Name: "agent", Image: "old-agent", Args: []string{"--mode=cluster", "--image=old-tools", "--external-config=keep"},
			}},
		}}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	policy := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.PolicyConfigMap, Namespace: clusterupgrade.Namespace},
		Data:       map[string]string{"mode": clusterupgrade.ClusterOnlyMode, "deployment": "site-agent", "executorImage": image},
	}
	checkpoint := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: clusterupgrade.Namespace}}
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.LeaseName, Namespace: clusterupgrade.Namespace}}
	members := fake.NewClientset(job, pod, object, checkpoint, lease, policy)
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, coordinationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	reader := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(policy).Build()
	req := Request{ExecutorIdentity: clusterupgrade.ExecutorIdentity{ChildUID: childUID, PodName: pod.Name, PodUID: "wrong"}, Mode: clusterupgrade.ClusterOnlyMode, Deployment: object.Name, DeployConfig: imagesConfig, AutoRollback: true, HealthTimeout: time.Second}
	if err := Run(t.Context(), members, reader, req); err == nil || errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
		t.Fatalf("Job with wrong Pod UID: %v", err)
	}
	req.PodUID = string(pod.UID)
	otherImage := policy.DeepCopy()
	otherImage.Data["executorImage"] = "registry.example/other@" + digest
	if err := Run(t.Context(), members, runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(otherImage).Build(), req); err == nil || !strings.Contains(err.Error(), "does not match the trusted member upgrade executor") || errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
		t.Fatalf("Job with an image the policy does not approve: %v", err)
	}
	withNodeAgents := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(policy, &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-agent-node", Namespace: clusterupgrade.Namespace},
	}).Build()
	if err := Run(t.Context(), members, withNodeAgents, req); err == nil || !strings.Contains(err.Error(), "node Agents") {
		t.Fatalf("cluster-only Job on a member with node Agents: %v", err)
	}
	refusedLease, err := members.CoordinationV1().Leases(clusterupgrade.Namespace).Get(t.Context(), clusterupgrade.LeaseName, metav1.GetOptions{})
	if err != nil || refusedLease.Spec.HolderIdentity != nil {
		t.Fatalf("a refused executor kept the member Lease: %v, %v", refusedLease, err)
	}
	unchanged, err := members.AppsV1().Deployments(clusterupgrade.Namespace).Get(t.Context(), object.Name, metav1.GetOptions{})
	if err != nil || unchanged.Spec.Template.Spec.Containers[0].Image != "old-agent" {
		t.Fatalf("a refused executor changed the Deployment: %v, %v", unchanged, err)
	}
	lease.Spec.HolderIdentity = ptr.To("upgrade-job/" + childUID)
	lease.Spec.RenewTime = ptr.To(metav1.NewMicroTime(time.Now().Add(-time.Hour)))
	lease.Spec.LeaseDurationSeconds = ptr.To(int32(300))
	lease.Annotations = map[string]string{"rlark.io/upgrade-executor": "missing-executor/old-pod/local-job"}
	if _, err := members.CoordinationV1().Leases(clusterupgrade.Namespace).Update(t.Context(), lease, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	interrupt := true
	members.PrependReactor("update", "deployments", func(ktesting.Action) (bool, runtime.Object, error) {
		if interrupt {
			return true, nil, clusterupgrade.ErrExecutorInterrupted
		}
		return false, nil, nil
	})
	if err := Run(t.Context(), members, reader, req); !errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
		t.Fatalf("interrupted image-only attempt: %v", err)
	}
	held, err := members.CoordinationV1().Leases(clusterupgrade.Namespace).Get(t.Context(), clusterupgrade.LeaseName, metav1.GetOptions{})
	if err != nil || ptr.Deref(held.Spec.HolderIdentity, "") != "upgrade-job/"+childUID {
		t.Fatalf("an interrupted executor yielded its Lease: %v, %v", held, err)
	}
	interrupt = false
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		outage := true
		members.PrependReactor("update", "configmaps", func(action ktesting.Action) (bool, runtime.Object, error) {
			next := action.(ktesting.UpdateAction).GetObject().(*corev1.ConfigMap)
			saved, _, err := ReadCheckpoint(next, childUID)
			if err != nil {
				return true, nil, err
			}
			if outage && saved.Completed {
				return true, nil, apierrors.NewServiceUnavailable("cannot write completion checkpoint")
			}
			return false, nil, nil
		})
		if err := Run(ctx, members, reader, req); !errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
			t.Fatalf("completion failure must preserve this Job's retry: %v", err)
		}
		leases := members.CoordinationV1().Leases(clusterupgrade.Namespace)
		held, err := leases.Get(ctx, clusterupgrade.LeaseName, metav1.GetOptions{})
		if err != nil || ptr.Deref(held.Spec.HolderIdentity, "") != "upgrade-job/"+childUID {
			t.Fatalf("completion failure released the Lease: %v, %v", held, err)
		}
		held.Spec.RenewTime = ptr.To(metav1.NewMicroTime(time.Now().Add(-time.Hour)))
		if _, err := leases.Update(ctx, held, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		pods := members.CoreV1().Pods(clusterupgrade.Namespace)
		failed := pod.DeepCopy()
		failed.Status.Phase = corev1.PodFailed
		if _, err := pods.UpdateStatus(ctx, failed, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		replacement := pod.DeepCopy()
		replacement.Name, replacement.UID = "executor-replacement", "replacement-pod"
		if _, err := pods.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		req.PodName, req.PodUID = replacement.Name, string(replacement.UID)
		outage = false
		// The member API is unavailable once before the Lease is taken, which the same Job retries, and once under
		// the held Lease, where the read is made again.
		refused, unavailable := false, true
		reader := interceptor.NewClient(reader, interceptor.Funcs{Get: func(ctx context.Context, kube client.WithWatch, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
			if !refused {
				refused = true
				return apierrors.NewServiceUnavailable("the member API is restarting")
			}
			return kube.Get(ctx, key, object, options...)
		}, List: func(ctx context.Context, kube client.WithWatch, list client.ObjectList, options ...client.ListOption) error {
			lease, err := leases.Get(ctx, clusterupgrade.LeaseName, metav1.GetOptions{})
			if err == nil && unavailable && strings.HasPrefix(lease.Annotations["rlark.io/upgrade-executor"], req.PodName+"/") {
				unavailable = false
				return apierrors.NewServiceUnavailable("the member API is restarting")
			}
			return kube.List(ctx, list, options...)
		}})
		if err := Run(ctx, members, reader, req); !errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
			t.Fatalf("a read refused before the Lease must preserve this Job's retry: %v", err)
		}
		if err := Run(ctx, members, reader, req); err != nil || unavailable {
			t.Fatalf("replacement Job Pod could not confirm completion: %v", err)
		}
	})
	got, err := members.AppsV1().Deployments(clusterupgrade.Namespace).Get(t.Context(), object.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	container := got.Spec.Template.Spec.Containers[0]
	if !got.Spec.Template.Spec.HostNetwork || container.Image != "registry.example/agent@"+digest ||
		container.Args[1] != "--image=registry.example/tools@"+digest || container.Args[2] != "--external-config=keep" {
		t.Fatalf("unexpected template %+v", got.Spec.Template.Spec)
	}
	record, err := members.CoreV1().ConfigMaps(clusterupgrade.Namespace).Get(t.Context(), CheckpointConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	completion, found, err := ReadCheckpoint(record, childUID)
	if err != nil || !found || !completion.Completed || completion.RollingBack || completion.Deployment.UID != object.UID {
		t.Fatalf("completed attempt was not recorded: %+v, found=%v, err=%v", completion, found, err)
	}
	read, err := members.CoordinationV1().Leases(clusterupgrade.Namespace).Get(t.Context(), clusterupgrade.LeaseName, metav1.GetOptions{})
	if err != nil || read.Spec.HolderIdentity != nil {
		t.Fatalf("member lease was not released: %v, %v", read, err)
	}
}
