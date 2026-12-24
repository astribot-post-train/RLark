package addon

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

// Moving a site's cache to another machine is moving the label its Deployment selects on: the Pod on the node
// that lost the label is replaced, the one on a matching node and Pods of other workloads are left alone.
func TestReplacePodsOnUnselectedNodesFollowsTheLabel(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	replicas := int32(1)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "site-registry", Namespace: "rlark-system", Labels: map[string]string{"rlark.io/addon-name": "site-registry"}},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "site-registry"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeSelector: map[string]string{"rlark.io/site-registry": "true"}}}},
	}
	node := func(name string, labels map[string]string) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
	}
	pod := func(name, app, nodeName string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", UID: types.UID(name), Labels: map[string]string{"app": app}}, Spec: corev1.PodSpec{NodeName: nodeName}}
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(deployment,
		node("old", nil), node("new", map[string]string{"rlark.io/site-registry": "true"}),
		pod("cache-on-old", "site-registry", "old"), pod("cache-on-new", "site-registry", "new"), pod("other-on-old", "other", "old")).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.replaceStrandedPods(ctx, &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "site-registry"}}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"cache-on-old": false, "cache-on-new": true, "other-on-old": true} {
		err := cl.Get(ctx, types.NamespacedName{Name: name, Namespace: "rlark-system"}, &corev1.Pod{})
		if (err == nil) != want {
			t.Errorf("%s: present=%v, want %v", name, err == nil, want)
		}
	}
}

// An OnDelete DaemonSet's Pod is replaced without anyone asking only when it is of an older template, cannot pull its
// image and runs nothing: a running container may hold the node's mounts.
func TestReplaceOutdatedPodsWithoutImageKeepsWhatRuns(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"app": "csi-node"}
	daemonSet := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "csi-node", Namespace: "rlark-system", Labels: map[string]string{"rlark.io/addon-name": "csi"},
			Annotations: map[string]string{appsv1.DeprecatedTemplateGeneration: "7"}},
		Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
			UpdateStrategy: appsv1.DaemonSetUpdateStrategy{Type: appsv1.OnDeleteDaemonSetStrategyType}},
	}
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	noImage := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}
	crashed := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	pod := func(name, generation string, driver, sidecar corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", UID: types.UID(name), Labels: map[string]string{"app": "csi-node", "pod-template-generation": generation}},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "driver", State: driver}, {Name: "sidecar", State: sidecar}}},
		}
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(daemonSet,
		pod("stranded", "6", noImage, noImage), pod("sidecar-without-image", "6", running, noImage),
		pod("outdated-running", "6", running, running), pod("outdated-crashed", "6", crashed, running), pod("current-without-image", "7", noImage, noImage)).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.replaceStrandedPods(ctx, &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "csi"}}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"stranded": false, "sidecar-without-image": true, "outdated-running": true, "outdated-crashed": true, "current-without-image": true} {
		err := cl.Get(ctx, types.NamespacedName{Name: name, Namespace: "rlark-system"}, &corev1.Pod{})
		if (err == nil) != want {
			t.Errorf("%s: present=%v, want %v", name, err == nil, want)
		}
	}
}
