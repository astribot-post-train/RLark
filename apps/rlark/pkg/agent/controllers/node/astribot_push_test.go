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
