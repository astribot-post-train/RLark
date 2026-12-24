package clusterupgrade

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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

func TestClusterOnlyRunnerChecksPodIdentityAndKeepsTemplate(t *testing.T) {
	const childUID = "10000000-0000-4000-8000-000000000001"
	image := "registry.example/upgrade@" + digest
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: "upgrade-attempt-" + childUID, Namespace: Namespace, UID: "local-job",
		Labels: map[string]string{"rlark.io/cluster-upgrade-job-uid": childUID},
	}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "executor", Namespace: Namespace, UID: "local-pod",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))}},
		Spec: corev1.PodSpec{
			ServiceAccountName: JobServiceAccount,
			Containers:         []corev1.Container{{Name: "upgrade", Image: image}},
		},
	}
	object := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "site-agent", Namespace: Namespace, UID: "stable-deployment"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			HostNetwork: true, Containers: []corev1.Container{{
				Name: "agent", Image: "old-agent", Args: []string{"--mode=cluster", "--image=old-tools", "--external-config=keep"},
			}},
		}}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	policy := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: PolicyConfigMap, Namespace: Namespace},
		Data:       map[string]string{"mode": ClusterOnlyMode, "deployment": "site-agent", "executorImage": image},
	}
	checkpoint := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: Namespace}}
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace}}
	members := fake.NewClientset(job, pod, object, checkpoint, lease, policy)
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, coordinationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	reader := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(policy).Build()
	req := JobRequest{ExecutorIdentity: ExecutorIdentity{ChildUID: childUID, PodName: pod.Name, PodUID: "wrong"}, Mode: ClusterOnlyMode, Deployment: object.Name, DeployConfig: imagesConfig, AutoRollback: true, HealthTimeout: time.Second}
	if err := RunImageJob(t.Context(), members, reader, req, nil); err == nil || errors.Is(err, ErrExecutorInterrupted) {
		t.Fatalf("Job with wrong Pod UID: %v", err)
	}
	req.PodUID = string(pod.UID)
	otherImage := policy.DeepCopy()
	otherImage.Data["executorImage"] = "registry.example/other@" + digest
	if err := RunImageJob(t.Context(), members, runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(otherImage).Build(), req, nil); !errors.Is(err, errUntrustedImage) || errors.Is(err, ErrExecutorInterrupted) {
		t.Fatalf("Job with an image the policy does not approve: %v", err)
	}
	withNodeAgents := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(policy, &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-agent-node", Namespace: Namespace},
	}).Build()
	if err := RunImageJob(t.Context(), members, withNodeAgents, req, nil); err == nil || !strings.Contains(err.Error(), "node Agents") {
		t.Fatalf("cluster-only Job on a member with node Agents: %v", err)
	}
	refusedLease, err := members.CoordinationV1().Leases(Namespace).Get(t.Context(), LeaseName, metav1.GetOptions{})
	if err != nil || refusedLease.Spec.HolderIdentity != nil {
		t.Fatalf("a refused executor kept the member Lease: %v, %v", refusedLease, err)
	}
	unchanged, err := members.AppsV1().Deployments(Namespace).Get(t.Context(), object.Name, metav1.GetOptions{})
	if err != nil || unchanged.Spec.Template.Spec.Containers[0].Image != "old-agent" {
		t.Fatalf("a refused executor changed the Deployment: %v, %v", unchanged, err)
	}
	lease.Spec.HolderIdentity = ptr.To("upgrade-job/" + childUID)
	lease.Spec.RenewTime = ptr.To(metav1.NewMicroTime(time.Now().Add(-time.Hour)))
	lease.Spec.LeaseDurationSeconds = ptr.To(int32(300))
	lease.Annotations = map[string]string{executorAnnotation: "missing-executor/old-pod/local-job"}
	if _, err := members.CoordinationV1().Leases(Namespace).Update(t.Context(), lease, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	interrupt := true
	members.PrependReactor("update", "deployments", func(ktesting.Action) (bool, runtime.Object, error) {
		if interrupt {
			return true, nil, ErrExecutorInterrupted
		}
		return false, nil, nil
	})
	if err := RunImageJob(t.Context(), members, reader, req, nil); !errors.Is(err, ErrExecutorInterrupted) {
		t.Fatalf("interrupted image-only attempt: %v", err)
	}
	held, err := members.CoordinationV1().Leases(Namespace).Get(t.Context(), LeaseName, metav1.GetOptions{})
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
		if err := RunImageJob(ctx, members, reader, req, nil); !errors.Is(err, ErrExecutorInterrupted) {
			t.Fatalf("completion failure must preserve this Job's retry: %v", err)
		}
		leases := members.CoordinationV1().Leases(Namespace)
		held, err := leases.Get(ctx, LeaseName, metav1.GetOptions{})
		if err != nil || ptr.Deref(held.Spec.HolderIdentity, "") != "upgrade-job/"+childUID {
			t.Fatalf("completion failure released the Lease: %v, %v", held, err)
		}
		held.Spec.RenewTime = ptr.To(metav1.NewMicroTime(time.Now().Add(-time.Hour)))
		if _, err := leases.Update(ctx, held, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		pods := members.CoreV1().Pods(Namespace)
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
			lease, err := leases.Get(ctx, LeaseName, metav1.GetOptions{})
			if err == nil && unavailable && strings.HasPrefix(lease.Annotations[executorAnnotation], req.PodName+"/") {
				unavailable = false
				return apierrors.NewServiceUnavailable("the member API is restarting")
			}
			return kube.List(ctx, list, options...)
		}})
		if err := RunImageJob(ctx, members, reader, req, nil); !errors.Is(err, ErrExecutorInterrupted) {
			t.Fatalf("a read refused before the Lease must preserve this Job's retry: %v", err)
		}
		if err := RunImageJob(ctx, members, reader, req, nil); err != nil || unavailable {
			t.Fatalf("replacement Job Pod could not confirm completion: %v", err)
		}
	})
	got, err := members.AppsV1().Deployments(Namespace).Get(t.Context(), object.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	container := got.Spec.Template.Spec.Containers[0]
	if !got.Spec.Template.Spec.HostNetwork || container.Image != "registry.example/agent@"+digest ||
		container.Args[1] != "--image=registry.example/tools@"+digest || container.Args[2] != "--external-config=keep" {
		t.Fatalf("unexpected template %+v", got.Spec.Template.Spec)
	}
	record, err := members.CoreV1().ConfigMaps(Namespace).Get(t.Context(), CheckpointConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	completion, found, err := ReadCheckpoint(record, childUID)
	if err != nil || !found || !completion.Completed || completion.RollingBack || completion.Deployment.UID != object.UID {
		t.Fatalf("completed attempt was not recorded: %+v, found=%v, err=%v", completion, found, err)
	}
	read, err := members.CoordinationV1().Leases(Namespace).Get(t.Context(), LeaseName, metav1.GetOptions{})
	if err != nil || read.Spec.HolderIdentity != nil {
		t.Fatalf("member lease was not released: %v, %v", read, err)
	}
}

func TestClusterOnlyPolicyRejectsNodeAgentDaemonSet(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	reader := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(&appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-agent-node", Namespace: Namespace},
	}).Build()
	if err := ValidateClusterOnly(t.Context(), reader); err == nil || !strings.Contains(err.Error(), "node Agents") {
		t.Fatalf("got %v", err)
	}
}

func TestUnconfiguredMembersResolveNoPolicyOnlyWithoutAstribotLease(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, coordinationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	standard := runtimefake.NewClientBuilder().WithScheme(scheme).Build()
	if policy, err := ResolveJobPolicy(t.Context(), standard); policy != nil || err != nil {
		t.Fatalf("unexpected member policy: %v, %v", policy, err)
	}
	managed := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(&coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: Namespace},
	}).Build()
	if _, err := ResolveJobPolicy(t.Context(), managed); err == nil || !strings.Contains(err.Error(), "no enabled executor policy") {
		t.Fatalf("a managed member could use the stock installer: %v", err)
	}
}

func TestVanishedUpgradePodUsesOriginalJobEvidence(t *testing.T) {
	original := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: JobName("child"), Namespace: Namespace, UID: "job-uid", Labels: map[string]string{ChildUIDLabel: "child"}}}
	failed := original.DeepCopy()
	failed.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
	otherLabel := failed.DeepCopy()
	otherLabel.Labels[ChildUIDLabel] = "other-child"
	finishedPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: Namespace, UID: "pod-uid",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(original, batchv1.SchemeGroupVersion.WithKind("Job"))}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed}}
	runningPod := finishedPod.DeepCopy()
	runningPod.Status.Phase = corev1.PodRunning
	reusedName := runningPod.DeepCopy()
	reusedName.UID = "new-pod"
	for _, test := range []struct {
		name     string
		resuming *batchv1.Job
		executor string
		objects  []runtime.Object
		want     bool
	}{
		{"same job resumes", original, "old/pod-uid/job-uid", []runtime.Object{original}, true},
		{"same job resumes after its Pod finished", original, "old/pod-uid/job-uid", []runtime.Object{original, finishedPod}, true},
		{"a running Pod blocks its own job", original, "old/pod-uid/job-uid", []runtime.Object{original, runningPod}, false},
		{"a running Pod blocks after its job ended", nil, "old/pod-uid/job-uid", []runtime.Object{failed, runningPod}, false},
		{"another attempt waits for active job", nil, "old/pod-uid/job-uid", []runtime.Object{original}, false},
		{"another attempt waits for active job with a finished Pod", nil, "old/pod-uid/job-uid", []runtime.Object{original, finishedPod}, false},
		{"terminal original job", nil, "old/pod-uid/job-uid", []runtime.Object{failed}, true},
		{"terminal original job and a new Pod of the same name", nil, "old/pod-uid/job-uid", []runtime.Object{failed, reusedName}, true},
		{"terminal job of another child", nil, "old/pod-uid/job-uid", []runtime.Object{otherLabel}, false},
		{"job and pod garbage collected", nil, "old/pod-uid/job-uid", nil, true},
		{"executor with no job UID", nil, "old/pod-uid", []runtime.Object{failed}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			member := fake.NewClientset(test.objects...)
			ok, err := ExecutorExited(t.Context(), member, "upgrade-job/child", test.executor, test.resuming)
			if err != nil || ok != test.want {
				t.Fatalf("allowed = %v, err = %v", ok, err)
			}
		})
	}
}

func TestBrokerTrustRequiresABareHTTPSOrigin(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	for origin, valid := range map[string]bool{
		"https://broker.example": true, "https://10.0.0.1:8443": true, "https://[fd00::1]:8443": true, "HTTPS://broker.example": true,
		"": false, "broker.example": false, "http://broker.example": false, "https://": false, "https://:8443": false,
		"https:broker.example": false, "https://user@broker.example": false, "https://@broker.example": false,
		"https://broker.example/": false, "https://broker.example/path": false, "https://broker.example?": false,
		"https://broker.example?a=b": false, "https://broker.example#part": false,
	} {
		if _, err := parseBrokerTrust(origin, ca); (err == nil) != valid {
			t.Errorf("origin %q: %v", origin, err)
		}
	}
}
