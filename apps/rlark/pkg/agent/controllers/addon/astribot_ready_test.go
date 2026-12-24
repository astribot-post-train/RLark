package addon

import (
	"context"
	"errors"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

func TestReadyAddonSchedulesDriftReconciliation(t *testing.T) {
	ctx := context.Background()
	a := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "csi", Namespace: "test", UID: "uid", Finalizers: []string{AddonFinalizer}}, Spec: rlarkv1alpha1.AddonSpec{AddonName: "csi-driver-rclone", Version: "v1"}}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	mgmt := fake.NewClientBuilder().WithScheme(scheme).WithObjects(a, publishedBuiltIn(t, "csi-driver-rclone", "v1", "test")).WithStatusSubresource(&rlarkv1alpha1.Addon{}).Build()
	replicas := int32(1)
	local := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&appsv1.Deployment{}, &appsv1.DaemonSet{}).WithObjects(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "ready", Namespace: "rlark-system", Labels: map[string]string{"rlark.io/addon-name": "csi"}}, Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ready"}}}, Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1}}).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: mgmt, LocalKubeClient: local, AgentType: string(rlarkv1alpha1.AgentTypeKubernetes)}}}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: "csi", Namespace: "test"}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	var dep appsv1.Deployment
	if err := local.Get(ctx, types.NamespacedName{Name: "csi-driver-rclone-controller", Namespace: "rlark-system"}, &dep); err != nil {
		t.Fatal(err)
	}
	dep.Status.ObservedGeneration = dep.Generation
	dep.Status.Replicas, dep.Status.UpdatedReplicas, dep.Status.ReadyReplicas = *dep.Spec.Replicas, *dep.Spec.Replicas, *dep.Spec.Replicas
	if err := local.Status().Update(ctx, &dep); err != nil {
		t.Fatal(err)
	}
	var ds appsv1.DaemonSet
	if err := local.Get(ctx, types.NamespacedName{Name: "csi-driver-rclone-node", Namespace: "rlark-system"}, &ds); err != nil {
		t.Fatal(err)
	}
	ds.Status.ObservedGeneration = ds.Generation
	ds.Status.DesiredNumberScheduled, ds.Status.CurrentNumberScheduled, ds.Status.UpdatedNumberScheduled, ds.Status.NumberReady = 1, 1, 1, 1
	if err := local.Status().Update(ctx, &ds); err != nil {
		t.Fatal(err)
	}
	result, err := r.Reconcile(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if result.RequeueAfter != AddonRequeueInterval {
		t.Fatalf("ready addon requeue = %v", result.RequeueAfter)
	}
	var got rlarkv1alpha1.Addon
	if err := mgmt.Get(ctx, types.NamespacedName{Name: "csi", Namespace: "test"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != rlarkv1alpha1.AddonPhaseReady {
		t.Fatalf("expected Ready branch, got %s: %s", got.Status.Phase, got.Status.Message)
	}
	// Simulate the next scheduled pass after an external actor removed a
	// desired field without changing the management Addon's resourceVersion.
	var config corev1.ConfigMap
	if err := local.Get(ctx, types.NamespacedName{Name: "csi-driver-rclone-config", Namespace: "rlark-system"}, &config); err != nil {
		t.Fatal(err)
	}
	config.Data = map[string]string{"unexpected": "drift"}
	if err := local.Update(ctx, &config); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, types.NamespacedName{Name: "csi-driver-rclone-config", Namespace: "rlark-system"}, &config); err != nil {
		t.Fatal(err)
	}
	if _, exists := config.Data["unexpected"]; exists {
		t.Fatal("scheduled reconciliation left drifted config")
	}
}

func TestCheckReadyDaemonSetForAClassOfNodesMayHaveNone(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "u"}}
	daemonSet := func(name string, affinity *corev1.Affinity, observed int64) *appsv1.DaemonSet {
		return &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", Generation: 1, Labels: map[string]string{"rlark.io/addon-name": "a"}},
			Spec:       appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Affinity: affinity}}},
			Status:     appsv1.DaemonSetStatus{ObservedGeneration: observed},
		}
	}
	robots := &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{}}
	for _, tt := range []struct {
		name  string
		ds    *appsv1.DaemonSet
		ready bool
	}{
		{"every node, none scheduled", daemonSet("all", nil, 1), false},
		{"robot nodes, none in cluster", daemonSet("robot", robots, 1), true},
		{"robot nodes, not yet observed", daemonSet("robot", robots, 0), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(tt.ds).WithStatusSubresource(tt.ds).Build()
			r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
			ready, msg, err := r.checkReady(ctx, addon)
			if err != nil || ready != tt.ready {
				t.Fatalf("checkReady = %v %q %v, want %v", ready, msg, err, tt.ready)
			}
		})
	}
}

func TestCheckReadyDeploymentStuckRolloutIsNotReady(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "u"}}
	one := int32(1)
	// The old ReplicaSet's Pod is ready, the new one cannot pull its image.
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "c", Namespace: "rlark-system", Generation: 2, Labels: map[string]string{"rlark.io/addon-name": "a"}},
		Spec:       appsv1.DeploymentSpec{Replicas: &one, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "c"}}},
		Status:     appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 1},
	}
	cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(d).WithStatusSubresource(d).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if ready, msg, err := r.checkReady(ctx, addon); err != nil || ready {
		t.Fatalf("checkReady = %v %q %v, want not ready", ready, msg, err)
	}
}

func TestCheckReadyDaemonSetNamesTheNodesItWaitsOn(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "u"}}
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "trust", Namespace: "rlark-system", Generation: 1, Labels: map[string]string{"rlark.io/addon-name": "a"}},
		Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "trust"}}},
		Status:     appsv1.DaemonSetStatus{ObservedGeneration: 1, DesiredNumberScheduled: 4, UpdatedNumberScheduled: 4, NumberReady: 1},
	}
	node := func(name string, ready corev1.ConditionStatus) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}}}}
	}
	pod := func(name, nodeName string, ready corev1.ConditionStatus, waiting string) *corev1.Pod {
		p := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", Labels: map[string]string{"app": "trust"}},
			Spec:       corev1.PodSpec{NodeName: nodeName},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
		}
		if waiting != "" {
			p.Status.Phase = corev1.PodPending
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: waiting}}}}
		}
		return p
	}
	stuckInit := pod("t4", "zhou", corev1.ConditionFalse, "PodInitializing")
	stuckInit.Status.InitContainerStatuses = []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}
	cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(ds, node("zhou", corev1.ConditionTrue), stuckInit,
		node("cailiang", corev1.ConditionTrue), node("nb260706069", corev1.ConditionUnknown), node("wendychen", corev1.ConditionTrue),
		pod("t1", "cailiang", corev1.ConditionTrue, ""), pod("t2", "nb260706069", corev1.ConditionFalse, ""), pod("t3", "wendychen", corev1.ConditionFalse, "ImagePullBackOff"),
	).WithStatusSubresource(ds).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	ready, msg, err := r.checkReady(ctx, addon)
	want := "DaemonSet trust: 1/4 ready; waiting on nb260706069 (node NotReady), wendychen (ImagePullBackOff), zhou (CrashLoopBackOff)"
	if err != nil || ready || msg != want {
		t.Fatalf("checkReady = %v %q %v, want %q", ready, msg, err, want)
	}
}

// A node that could not be read is not reported as gone.
func TestNotReadyPodsTellAFailedReadFromAMissingNode(t *testing.T) {
	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "trust", Namespace: "rlark-system"},
		Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "trust"}}}}
	pod := func(name, node string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", Labels: map[string]string{"app": "trust"}}, Spec: corev1.PodSpec{NodeName: node}}
	}
	cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(pod("t1", "gone"), pod("t2", "unread")).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
			if key.Name == "unread" {
				return errors.New("timed out")
			}
			return c.Get(ctx, key, object, options...)
		}}).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	waiting, err := r.notReadyPods(context.Background(), ds)
	if want := []string{"gone (node not found)", "unread (node not read: timed out)"}; err != nil || !slices.Equal(waiting, want) {
		t.Fatalf("notReadyPods = %q %v, want %q", waiting, err, want)
	}
}

// An Addon whose cache is down says so in the operator's words, with the Pod's own reason: no one has to
// guess from an x509 or a connection refused on a node.
func TestCheckReadySaysWhyInTheWorkloadsWords(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	replicas := int32(1)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "site-registry", Namespace: "rlark-system", Generation: 1,
			Labels:      map[string]string{"rlark.io/addon-name": "site-registry"},
			Annotations: map[string]string{NotReadyMessageAnnotation: "站点缓存不可用"}},
		Spec:   appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "site-registry"}}},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1},
	}
	// The Pod of the template before still runs, and is listed first.
	old := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "site-registry-a", Namespace: "rlark-system", Labels: map[string]string{"app": "site-registry"}},
		Status:     corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "site-registry-x", Namespace: "rlark-system", Labels: map[string]string{"app": "site-registry"}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "registry",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off 40s"}}}}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(deployment, old, pod).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	ready, msg, err := r.checkReady(ctx, &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "site-registry"}})
	want := "站点缓存不可用: Deployment site-registry: 1/1 updated, 0 ready; container registry CrashLoopBackOff: back-off 40s"
	if err != nil || ready || msg != want {
		t.Fatalf("checkReady = %v, %q, %v; want %q", ready, msg, err, want)
	}
}

// csi-driver-rclone on the cloud keeps its node plugins with OnDelete (a node's mounts are not cut by a new
// template): ready, old-template Pods are what was asked for. Under RollingUpdate they are an unfinished rollout.
func TestCheckReadyOnDeleteDaemonSetIsReadyWithOldPods(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "u"}}
	for _, tt := range []struct {
		strategy appsv1.DaemonSetUpdateStrategyType
		ready    bool
	}{{appsv1.OnDeleteDaemonSetStrategyType, true}, {appsv1.RollingUpdateDaemonSetStrategyType, false}} {
		ds := &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "rlark-system", Generation: 2, Labels: map[string]string{"rlark.io/addon-name": "a"}},
			Spec:       appsv1.DaemonSetSpec{UpdateStrategy: appsv1.DaemonSetUpdateStrategy{Type: tt.strategy}, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "node"}}},
			Status:     appsv1.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 2, NumberReady: 2, UpdatedNumberScheduled: 0},
		}
		cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(ds).WithStatusSubresource(ds).Build()
		r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
		ready, msg, err := r.checkReady(ctx, addon)
		if err != nil || ready != tt.ready {
			t.Fatalf("%s: checkReady = %v %q %v, want %v", tt.strategy, ready, msg, err, tt.ready)
		}
	}
}

// An Addon whose DaemonSet RLark rolls is ready when every node that is Ready runs the current template: a node
// that is off is not waited for, and with whenIdle neither is a node in use that still runs the old one.
func TestCheckReadyRolledDaemonSetCountsReadyNodesOnly(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "u"}}
	node := func(name string, ready corev1.ConditionStatus, inUse string) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{rlarkv1alpha1.NodeInUseAnnotation: inUse}}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}}}}
	}
	pod := func(nodeName, generation string, ready corev1.ConditionStatus) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "p-" + nodeName, Namespace: "rlark-system", Labels: map[string]string{"app": "robot", "pod-template-generation": generation}},
			Spec:       corev1.PodSpec{NodeName: nodeName},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
		}
	}
	unplaced := pod("", "2", corev1.ConditionFalse)
	unplaced.Status = corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Message: "Insufficient cpu"}}}
	for _, test := range []struct {
		name    string
		policy  string
		objects []client.Object
		want    string
	}{
		{name: "a node that is off, with the old Pod", policy: `{}`,
			objects: []client.Object{node("r1", corev1.ConditionTrue, ""), pod("r1", "2", corev1.ConditionTrue), node("r2", corev1.ConditionUnknown, ""), pod("r2", "1", corev1.ConditionFalse)}},
		{name: "a ready node still to be updated", policy: `{}`,
			objects: []client.Object{node("r1", corev1.ConditionTrue, ""), pod("r1", "2", corev1.ConditionTrue), node("r2", corev1.ConditionTrue, ""), pod("r2", "1", corev1.ConditionTrue)},
			want:    "DaemonSet robot: waiting on r2 (to be updated)"},
		{name: "whenIdle and a node in use", policy: `{"whenIdle":true}`,
			objects: []client.Object{node("r1", corev1.ConditionTrue, ""), pod("r1", "2", corev1.ConditionTrue), node("r2", corev1.ConditionTrue, "fleet-station"), pod("r2", "1", corev1.ConditionTrue)}},
		{name: "a Pod the scheduler placed nowhere", policy: `{}`,
			objects: []client.Object{node("r1", corev1.ConditionTrue, ""), pod("r1", "2", corev1.ConditionTrue), unplaced},
			want:    "DaemonSet robot: waiting on Pod p- (not scheduled: Insufficient cpu)"},
		{name: "a node whose Pod was not made", policy: `{}`,
			objects: []client.Object{node("r1", corev1.ConditionTrue, ""), pod("r1", "2", corev1.ConditionTrue), node("r2", corev1.ConditionTrue, "")},
			want:    "DaemonSet robot: waiting on 1 node(s) without a Pod"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ds := &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "robot", Namespace: "rlark-system", Generation: 2, Labels: map[string]string{"rlark.io/addon-name": "a"},
					Annotations: map[string]string{rlarkv1alpha1.RolloutAnnotation: test.policy, appsv1.DeprecatedTemplateGeneration: "2"}},
				Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "robot"}},
					Template:       corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeSelector: map[string]string{"rlark.io/robot-model": "s1u"}}},
					UpdateStrategy: appsv1.DaemonSetUpdateStrategy{Type: appsv1.OnDeleteDaemonSetStrategyType}},
				Status: appsv1.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 2, UpdatedNumberScheduled: 1, NumberReady: 1},
			}
			for _, object := range test.objects {
				if _, isPod := object.(*corev1.Pod); isPod {
					ds.Status.CurrentNumberScheduled++
				}
			}
			cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(append(test.objects, ds)...).WithStatusSubresource(ds).Build()
			r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
			ready, msg, err := r.checkReady(ctx, addon)
			if err != nil || ready != (test.want == "") || msg != test.want {
				t.Fatalf("checkReady = %v %q %v, want %q", ready, msg, err, test.want)
			}
		})
	}
}
