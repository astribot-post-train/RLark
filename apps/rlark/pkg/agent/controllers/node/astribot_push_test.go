package node

import (
	"context"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

func TestManagementOwnedNodeLabels(t *testing.T) {
	t.Cleanup(func() { siteOwnedLabels = nil })
	for _, entry := range []string{"", "robot-body", "kubernetes.io/hostname", "node-role.kubernetes.io/", "node.k8s.io/x", "/x"} {
		if err := SetManagementOwnedLabels([]string{entry}); err == nil {
			t.Errorf("entry %q was accepted", entry)
		}
	}
	if err := SetManagementOwnedLabels([]string{"fleet.astribot/robot-body", "site.example/"}); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"rlark.io/node-category": true, "rlark.io/node-category-robot": true,
		"rlark.io/robot-model": true, "rlark.io/robot-body": true, "rlark.io/robot-id": true,
		"fleet.astribot/robot-body": true, "site.example/anything": true,
		"rlark.io/rollout-wave": true, "rlark.io/restart-request": true, "rlark.io/accelerator": true, "rlark.io/station": true,
		// What a machine reports of its rollout and restarts, and of its cameras, is its own.
		"rlark.io/rollout-state": false, "rlark.io/node-profile-state": false, "rlark.io/camera-state": false,
		// What a node says of itself stays the node's.
		"fleet.astribot/robot-body-state": false, "fleet.astribot/orin-state": false, "fleet.astribot/node-profile-state": false,
		"rlark.io/enabled": false, "rlark.io/cluster-id": false, "kubernetes.io/hostname": false,
	} {
		if got := isManagementOwnedNodeLabel(key); got != want {
			t.Errorf("%s: owned by the management Node = %v, want %v", key, got, want)
		}
	}
}

func TestReconcileKeepsTheTenantOfTheManagementNode(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&corev1.Pod{}, podNodeNameField, func(obj client.Object) []string {
		return []string{obj.(*corev1.Pod).Spec.NodeName}
	}).WithObjects(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", Labels: map[string]string{"rlark.io/enabled": "true"}}},
	).Build()
	known := managementNode("node-a", rlarkv1alpha1.NodeOnline)
	// The tenant as the gateway wrote it, and a label the node had once.
	known.Labels = map[string]string{"rlark.io/tenant-id": "default", "example.com/gone": "x"}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Node{}).WithObjects(known).Build()
	r := &pushNodeReconciler{c: &Controller{Controller: base.Controller{
		LocalKubeClient: local, ManagementClient: management, ManagementNamespace: "cluster-a", AgentType: string(rlarkv1alpha1.AgentTypeKubernetes),
	}}}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "node-a"}}); err != nil {
		t.Fatal(err)
	}
	var node rlarkv1alpha1.Node
	if err := management.Get(context.Background(), types.NamespacedName{Name: "node-a", Namespace: "cluster-a"}, &node); err != nil {
		t.Fatal(err)
	}
	if node.Labels["rlark.io/tenant-id"] != "default" || node.Status.ObservedNodeLabels["example.com/gone"] != "" || node.Labels["rlark.io/enabled"] != "true" {
		t.Fatalf("labels of the management Node after the report: %v", node.Labels)
	}
}

// A management Node made from a read of a local Node deleted meanwhile is never pushed again: the sweeper takes only
// one that names the Kubernetes Node it is of.
func TestANewManagementNodeNamesItsKubernetesNodeAtOnce(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&corev1.Pod{}, podNodeNameField, func(obj client.Object) []string {
		return []string{obj.(*corev1.Pod).Spec.NodeName}
	}).WithObjects(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", UID: "native", Labels: map[string]string{"rlark.io/enabled": "true"}}},
	).Build()
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Node{}).WithInterceptorFuncs(interceptor.Funcs{
		// The API server takes no status with a Create; the fake one does.
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			obj.(*rlarkv1alpha1.Node).Status = rlarkv1alpha1.NodeStatus{}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	r := &pushNodeReconciler{c: &Controller{Controller: base.Controller{
		LocalKubeClient: local, ManagementClient: management, ManagementNamespace: "cluster-a", AgentType: string(rlarkv1alpha1.AgentTypeKubernetes),
	}}}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "node-a"}}); err != nil {
		t.Fatal(err)
	}
	var node rlarkv1alpha1.Node
	if err := management.Get(context.Background(), types.NamespacedName{Name: "node-a", Namespace: "cluster-a"}, &node); err != nil {
		t.Fatal(err)
	}
	if node.Status.KubernetesNodeUID != "native" || node.Labels["rlark.io/enabled"] != "true" {
		t.Fatalf("the management Node after its first report: %+v", node)
	}
}

func TestReconcileKeepsTheDisplayNameOfTheManagementNode(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&corev1.Pod{}, podNodeNameField, func(obj client.Object) []string {
		return []string{obj.(*corev1.Pod).Spec.NodeName}
	}).WithObjects(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", Labels: map[string]string{"rlark.io/enabled": "true"}}, Spec: corev1.NodeSpec{Unschedulable: true}},
	).Build()
	// A report must preserve management-owned Spec and record the local cordon in Status.
	known := managementNode("node-a", rlarkv1alpha1.NodeOnline)
	known.Spec = rlarkv1alpha1.NodeSpec{DisplayName: "百度GPU-1", AgentType: rlarkv1alpha1.AgentTypeDocker}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Node{}).WithObjects(known).Build()
	r := &pushNodeReconciler{c: &Controller{Controller: base.Controller{
		LocalKubeClient: local, ManagementClient: management, ManagementNamespace: "cluster-a", AgentType: string(rlarkv1alpha1.AgentTypeKubernetes),
	}}}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "node-a"}}); err != nil {
		t.Fatal(err)
	}
	var node rlarkv1alpha1.Node
	if err := management.Get(context.Background(), types.NamespacedName{Name: "node-a", Namespace: "cluster-a"}, &node); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(node.Spec, known.Spec) || node.Status.KubernetesCordoned == nil || !*node.Status.KubernetesCordoned {
		t.Fatalf("spec of the management Node after the report: %+v", node.Spec)
	}
}

// Who set a robot's desired power is the management plane's word, which no cluster reports.
func TestRobotAnnotationsStayTheManagementPlanes(t *testing.T) {
	set := `{"desired":"off","by":"alice"}`
	merged := mergeManagementAnnotations(
		map[string]string{"rlark.io/robot-power-set": set},
		map[string]string{"rlark.io/robot-power-set": "not the cluster's to say"},
	)
	if merged["rlark.io/robot-power-set"] != set {
		t.Fatalf("annotations = %v", merged)
	}
	// What a robot says of itself is carried up: its cameras' state (s1u-robot's video container).
	cameras := `{"state":"stuck","cameras":{"head":{"state":"stale","step":3}}}`
	if merged := mergeManagementAnnotations(map[string]string{"rlark.io/cameras": "{}"}, map[string]string{"rlark.io/cameras": cameras}); merged["rlark.io/cameras"] != cameras {
		t.Fatalf("annotations = %v", merged)
	}
	// The node's link record is Station API's on the management Node: a member Node's (an older s1u-robot tuner
	// wrote one) does not replace it, and the report does not remove it.
	record := `{"state":"up","since":1800000000,"restarts":0,"actions":[]}`
	merged = mergeManagementAnnotations(map[string]string{"rlark.io/link": record}, map[string]string{"rlark.io/link": `{"state":"down"}`})
	if merged["rlark.io/link"] != record {
		t.Fatalf("annotations = %v", merged)
	}
	if merged := mergeManagementAnnotations(map[string]string{"rlark.io/link": record}, map[string]string{}); merged["rlark.io/link"] != record {
		t.Fatalf("annotations = %v", merged)
	}
}

func TestTheRestartAskedForReachesTheNodeAndGoesWithIt(t *testing.T) {
	management := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
		"rlark.io/robot-restart": `{"id":"20"}`, "rlark.io/robot-claim-set": `{"holder":"run_a"}`}}}
	local := &corev1.Node{}
	if !pullManagementAnnotations(management, local) || local.Annotations["rlark.io/robot-restart"] != `{"id":"20"}` || len(local.Annotations) != 1 {
		t.Fatalf("the restart alone goes down: %v", local.Annotations)
	}
	if pullManagementAnnotations(management, local) {
		t.Fatal("an unchanged annotation was written again")
	}
	delete(management.Annotations, "rlark.io/robot-restart")
	if !pullManagementAnnotations(management, local) || len(local.Annotations) != 0 {
		t.Fatalf("the restart taken away stays: %v", local.Annotations)
	}
}

func TestTheStationMarkReachesTheRobotAndGoesWithIt(t *testing.T) {
	mark := `{"mark":"repair","reason":"换夹爪","by":"op","at":"2026-11-26T10:00:00Z"}`
	management := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"rlark.io/station-mark-set": mark}}}
	local := &corev1.Node{}
	if !pullManagementAnnotations(management, local) || local.Annotations["rlark.io/station-mark-set"] != mark {
		t.Fatalf("the mark did not go down: %v", local.Annotations)
	}
	if merged := mergeManagementAnnotations(map[string]string{}, local.Annotations); len(merged) != 0 {
		t.Fatalf("the mark went back up: %v", merged)
	}
	delete(management.Annotations, "rlark.io/station-mark-set")
	if !pullManagementAnnotations(management, local) || len(local.Annotations) != 0 {
		t.Fatalf("the cleared mark stays: %v", local.Annotations)
	}
}

func TestDrainDoesNotStopTasksWhosePodsFinished(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "cluster", UID: "task-uid"}},
	).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&corev1.Pod{}, podNodeNameField, func(object client.Object) []string { return []string{object.(*corev1.Pod).Spec.NodeName} }).
		WithObjects(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "task-0-abcde", Namespace: "runtime", Annotations: map[string]string{
				"rlark.io/management-task-namespace": "cluster", "rlark.io/management-task-name": "task", "rlark.io/management-task-uid": "task-uid",
			}},
			Spec: corev1.PodSpec{NodeName: "node"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
		}).Build()
	r := &pullNodeReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local, ManagementClient: management}}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node-uid"}}
	if err := r.recordDrainRequests(context.Background(), node, &rlarkv1alpha1.NodeOperationRequest{ID: "drain-1"}); err != nil {
		t.Fatal(err)
	}
	var task rlarkv1alpha1.Task
	if err := management.Get(context.Background(), types.NamespacedName{Namespace: "cluster", Name: "task"}, &task); err != nil || len(task.Spec.DrainRequests) != 0 {
		t.Fatalf("drain requests=%#v, %v", task.Spec.DrainRequests, err)
	}
}

// Every category tag an administrator sets stays on the management Node, a tag added after this agent too.
func TestCategoryTagsStayTheManagementPlanes(t *testing.T) {
	tags := map[string]string{"rlark.io/node-category-edge": "true", "rlark.io/node-category-dev": "true"}
	merged := mergeManagementAnnotations(tags, map[string]string{"rlark.io/node-category-dev": "false"})
	if merged["rlark.io/node-category-edge"] != "true" || merged["rlark.io/node-category-dev"] != "true" {
		t.Fatalf("annotations = %v", merged)
	}
}
