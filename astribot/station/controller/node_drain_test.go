package controller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestADrainIsOfTheExactNodeAndOfNoControlPlane(t *testing.T) {
	ready := corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}
	controlPlane := map[string]string{"node-role.kubernetes.io/control-plane": ""}
	for _, tc := range []struct {
		name string
		node *corev1.Node
		want error
	}{
		{"replaced", &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "new"}, Status: ready}, ErrNodeIdentityChanged},
		{"replaced, not reporting", &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "new"}}, ErrNodeIdentityChanged},
		{"control plane", &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "old", Labels: controlPlane}, Status: ready}, ErrNodeDrainBlocked},
		{"control plane, not reporting", &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "old", Labels: controlPlane}}, ErrNodeDrainBlocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := fake.NewSimpleClientset(tc.node)
			executor := &NodeLifecycleExecutor{Members: nodeMemberClients{"cluster-a": member}, PeerCleaner: checkedPeerCleaner{}}
			op := &stationv1alpha1.NodeOperation{Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "n", NodeUID: "old"}}
			if _, _, err := executor.Execute(context.Background(), op, stageDrain); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if len(member.Actions()) != 1 {
				t.Fatalf("unexpected writes: %#v", member.Actions())
			}
		})
	}
}

// memberSelectingPods is a member cluster that lists the pods of a node by spec.nodeName, as an API server does.
func memberSelectingPods(objects ...runtime.Object) *fake.Clientset {
	member := fake.NewSimpleClientset(objects...)
	member.PrependReactor("list", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
		list, err := member.Tracker().List(action.GetResource(), corev1.SchemeGroupVersion.WithKind("Pod"), action.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		selector, pods := action.(ktesting.ListAction).GetListRestrictions().Fields, list.(*corev1.PodList)
		pods.Items = slices.DeleteFunc(pods.Items, func(pod corev1.Pod) bool {
			return !selector.Matches(fields.Set{"spec.nodeName": pod.Spec.NodeName})
		})
		return true, pods, nil
	})
	return member
}

// drainOnce is one pass of a drain (DrainWorker or ForceDrainWorker) of the node n as it is now.
func drainOnce(
	t *testing.T, client kubernetes.Interface, drain func(context.Context, kubernetes.Interface, *corev1.Node) (bool, error),
) (bool, error) {
	t.Helper()
	node, err := client.CoreV1().Nodes().Get(context.Background(), "n", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return drain(context.Background(), client, node)
}

func TestDrainWorkerRespectsEvictionAndRecovers(t *testing.T) {
	controller := true
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "node-uid"}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "pod-uid", OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", UID: "owner-uid", Controller: &controller}}}, Spec: corev1.PodSpec{NodeName: "n"}}
	client := fake.NewSimpleClientset(node, pod)
	blocked := true
	client.PrependReactor("create", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		if blocked {
			return true, nil, apierrors.NewTooManyRequests("PDB", 1)
		}
		return true, nil, nil
	})
	if _, err := drainOnce(t, client, DrainWorker); !errors.Is(err, ErrNodeDrainBlocked) || !strings.Contains(err.Error(), "default/worker") {
		t.Fatalf("PDB error: %v", err)
	}
	got, _ := client.CoreV1().Nodes().Get(context.Background(), "n", metav1.GetOptions{})
	if !got.Spec.Unschedulable {
		t.Fatal("node was not cordoned")
	}
	blocked = false
	if done, err := drainOnce(t, client, DrainWorker); err != nil || done {
		t.Fatalf("eviction pass: done=%v err=%v", done, err)
	}
	if err := client.CoreV1().Pods("default").Delete(context.Background(), "worker", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if done, err := drainOnce(t, client, DrainWorker); err != nil || !done {
		t.Fatalf("completed pass: done=%v err=%v", done, err)
	}
}

func TestDrainWorkerEvictsNothingOfANodeThatTookTheName(t *testing.T) {
	controller := true
	client := fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "new"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "pod", OwnerReferences: []metav1.OwnerReference{{UID: "owner", Controller: &controller}}}, Spec: corev1.PodSpec{NodeName: "n"}})
	read := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "old"}, Spec: corev1.NodeSpec{Unschedulable: true}}
	if done, err := DrainWorker(context.Background(), client, read); done || !errors.Is(err, ErrNodeIdentityChanged) {
		t.Fatalf("a replaced node: %v %v", done, err)
	}
	for _, action := range client.Actions() {
		if action.GetSubresource() == "eviction" {
			t.Fatal("a pod of the node that took the name was evicted")
		}
	}
}

func TestDrainWorkerEvictsAPodWithLocalData(t *testing.T) {
	controller := true
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "uid"}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default", UID: "pod", OwnerReferences: []metav1.OwnerReference{{UID: "owner", Controller: &controller}}}, Spec: corev1.PodSpec{NodeName: "n", Volumes: []corev1.Volume{{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}}}
	client := fake.NewSimpleClientset(node, pod)
	if _, err := drainOnce(t, client, DrainWorker); err != nil {
		t.Fatalf("got %v", err)
	}
	evicted := false
	for _, action := range client.Actions() {
		evicted = evicted || action.GetSubresource() == "eviction"
	}
	if !evicted {
		t.Fatal("the pod with local data was not evicted")
	}
}

func TestDrainWorkerRejectsUnmanagedPod(t *testing.T) {
	client := fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "uid"}}, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "standalone", Namespace: "default"}, Spec: corev1.PodSpec{NodeName: "n"}})
	if _, err := drainOnce(t, client, DrainWorker); !errors.Is(err, ErrNodeDrainBlocked) {
		t.Fatalf("got %v", err)
	}
}
