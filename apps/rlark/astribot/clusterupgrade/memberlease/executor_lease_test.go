package memberlease

import (
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func TestVanishedUpgradePodUsesOriginalJobEvidence(t *testing.T) {
	original := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: JobName("child"), Namespace: apis.Namespace, UID: "job-uid", Labels: map[string]string{ChildUIDLabel: "child"}}}
	failed := original.DeepCopy()
	failed.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
	otherLabel := failed.DeepCopy()
	otherLabel.Labels[ChildUIDLabel] = "other-child"
	finishedPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: apis.Namespace, UID: "pod-uid",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(original, batchv1.SchemeGroupVersion.WithKind("Job"))}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed}}
	runningPod := finishedPod.DeepCopy()
	runningPod.Status.Phase = corev1.PodRunning
	reusedName := runningPod.DeepCopy()
	reusedName.UID = "new-pod"
	for _, test := range []struct {
		name     string
		resuming types.UID
		executor string
		objects  []runtime.Object
		want     bool
	}{
		{"same job resumes", "job-uid", "old/pod-uid/job-uid", []runtime.Object{original}, true},
		{"same job resumes after its Pod finished", "job-uid", "old/pod-uid/job-uid", []runtime.Object{original, finishedPod}, true},
		{"a running Pod blocks its own job", "job-uid", "old/pod-uid/job-uid", []runtime.Object{original, runningPod}, false},
		{"a running Pod blocks after its job ended", "", "old/pod-uid/job-uid", []runtime.Object{failed, runningPod}, false},
		{"another attempt waits for active job", "", "old/pod-uid/job-uid", []runtime.Object{original}, false},
		{"another attempt waits for active job with a finished Pod", "", "old/pod-uid/job-uid", []runtime.Object{original, finishedPod}, false},
		{"terminal original job", "", "old/pod-uid/job-uid", []runtime.Object{failed}, true},
		{"terminal original job and a new Pod of the same name", "", "old/pod-uid/job-uid", []runtime.Object{failed, reusedName}, true},
		{"terminal job of another child", "", "old/pod-uid/job-uid", []runtime.Object{otherLabel}, false},
		{"job and pod garbage collected", "", "old/pod-uid/job-uid", nil, true},
		{"executor with no job UID", "", "old/pod-uid", []runtime.Object{failed}, false},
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
