package task

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/host"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// setPodDefaults fills in what the API server does in the template of this test, including the defaults the Agent
// does not know: of a fieldRef, of a Secret's and a ConfigMap's file mode, of an ephemeral volume's claim.
func setPodDefaults(spec *corev1.PodSpec) {
	set := func(field *string, value string) {
		if *field == "" {
			*field = value
		}
	}
	set((*string)(&spec.RestartPolicy), "Always")
	set((*string)(&spec.DNSPolicy), "ClusterFirst")
	set(&spec.SchedulerName, "default-scheduler")
	if spec.SecurityContext == nil {
		spec.SecurityContext = &corev1.PodSecurityContext{}
	}
	if spec.TerminationGracePeriodSeconds == nil {
		spec.TerminationGracePeriodSeconds = ptr.To[int64](30)
	}
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for i := range containers {
			set(&containers[i].TerminationMessagePath, "/dev/termination-log")
			set((*string)(&containers[i].TerminationMessagePolicy), "File")
			set((*string)(&containers[i].ImagePullPolicy), "IfNotPresent")
			for j := range containers[i].Env {
				if from := containers[i].Env[j].ValueFrom; from != nil && from.FieldRef != nil {
					set(&from.FieldRef.APIVersion, "v1")
				}
			}
		}
	}
	for i := range spec.Volumes {
		volume := &spec.Volumes[i]
		if volume.Secret != nil && volume.Secret.DefaultMode == nil {
			volume.Secret.DefaultMode = ptr.To[int32](0o644)
		}
		if volume.ConfigMap != nil && volume.ConfigMap.DefaultMode == nil {
			volume.ConfigMap.DefaultMode = ptr.To[int32](0o644)
		}
		if volume.Ephemeral != nil && volume.Ephemeral.VolumeClaimTemplate.Spec.VolumeMode == nil {
			volume.Ephemeral.VolumeClaimTemplate.Spec.VolumeMode = ptr.To(corev1.PersistentVolumeFilesystem)
		}
	}
}

// A workload as the API server stores it keeps its Pods through another --image of the Agent and another credential
// that comes to match, and through the repair of drift keeps the platform's images and credentials it runs with. A
// Pod that is not ready, or a Task that changed, makes it take the current ones.
func TestReadyPodsOfAnUnchangedTaskKeepWhatThePlatformAddsToThem(t *testing.T) {
	ctx := context.Background()
	scheme := executionScheme(t)
	task := claimedExecutionTask(rlarkv1alpha1.TaskPhasePending)
	task.Annotations[host.TaskClaimedCarrierTypeAnnotation] = taskapi.CarrierTypeKubernetesStatefulSet
	task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesStatefulSet
	task.Spec.Environments = []rlarkv1alpha1.TaskEnvironment{{Type: taskapi.EnvironmentTypeSSH, Version: taskapi.EnvironmentVersionSSHV1, Parameters: apiextensionsv1.JSON{Raw: []byte(`{"authorizedKeys":[""],"port":2222}`)}}}
	task.Spec.Workload.Template.Spec = corev1.PodSpec{
		HostNetwork:      true,
		ImagePullSecrets: []corev1.LocalObjectReference{{Name: "own"}},
		Containers: []corev1.Container{{
			Name: "main", Image: "registry.test:5443/fleet/run:v1",
			Env:          []corev1.EnvVar{{Name: "TASK", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.annotations['rlark.io/management-task-name']"}}}},
			VolumeMounts: []corev1.VolumeMount{{Name: "shm", MountPath: "/dev/shm"}, {Name: "token", MountPath: "/run/token", ReadOnly: true}, {Name: "storage", MountPath: "/mnt/storage"}},
		}},
		Volumes: []corev1.Volume{
			{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}}},
			{Name: "token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "token"}}},
			{Name: "storage", VolumeSource: corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}, StorageClassName: ptr.To("sc"),
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
			}}}}},
		},
	}
	management := executionFakeBuilder(scheme).WithStatusSubresource(task).WithObjects(task).Build()
	withDefaults := func(object client.Object) {
		if set, ok := object.(*appsv1.StatefulSet); ok {
			setPodDefaults(&set.Spec.Template.Spec)
		}
	}
	local := executionFakeBuilder(scheme).WithStatusSubresource(&appsv1.StatefulSet{}).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, object client.Object, options ...client.CreateOption) error {
			withDefaults(object)
			if set, ok := object.(*appsv1.StatefulSet); ok {
				set.UID = "statefulset-uid"
			}
			return c.Create(ctx, object, options...)
		},
		Update: func(ctx context.Context, c client.WithWatch, object client.Object, options ...client.UpdateOption) error {
			withDefaults(object)
			return c.Update(ctx, object, options...)
		},
	}).Build()
	get := func() *appsv1.StatefulSet {
		t.Helper()
		var sets appsv1.StatefulSetList
		if err := local.List(ctx, &sets); err != nil || len(sets.Items) != 1 {
			t.Fatalf("StatefulSets %d: %v", len(sets.Items), err)
		}
		return &sets.Items[0]
	}
	// pass is one periodic reconcile of a cluster Agent started with --image=image.
	pass := func(image string) *appsv1.StatefulSet {
		t.Helper()
		execution, err := newTestKubernetesExecutionCoordinator(local, image)
		if err != nil {
			t.Fatal(err)
		}
		controller := newHostedTestController(t, base.Controller{AgentType: string(rlarkv1alpha1.AgentTypeKubernetes), ManagementNamespace: "cluster", ManagementClient: management, LocalKubeClient: local}, execution)
		if _, err := (&pullReconciler{c: controller}).Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(task)}); err != nil {
			t.Fatal(err)
		}
		return get()
	}
	credential := func(name string) {
		t.Helper()
		if err := local.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: tenant.DefaultNamespace,
				Labels: map[string]string{common.ImageRegistryCredentialLabel: "true"}, Annotations: map[string]string{common.ImageRegistryAnnotationRegistry: "registry.test:5443"}},
			Type: corev1.SecretTypeDockerConfigJson, Data: map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	ready := func(readyReplicas int32) {
		t.Helper()
		set := get()
		set.Status.Replicas, set.Status.ReadyReplicas = 1, readyReplicas
		if err := local.Status().Update(ctx, set); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(set *appsv1.StatefulSet, tools string, secrets ...string) {
		t.Helper()
		var names []string
		for _, secret := range set.Spec.Template.Spec.ImagePullSecrets {
			names = append(names, secret.Name)
		}
		if image := set.Spec.Template.Spec.InitContainers[0].Image; image != tools || !slices.Equal(names, secrets) {
			t.Fatalf("tools image %s, credentials %v; want %s, %v", image, names, tools, secrets)
		}
	}

	credential("ir-b")
	pass("rlark:1")
	ready(1)
	running := get()
	expect(running, "rlark:1", "own", "ir-b")

	if set := pass("rlark:2"); !reflect.DeepEqual(set.Spec, running.Spec) {
		t.Fatalf("another --image changed a running workload: %v", set.Spec.Template.Spec.InitContainers[0].Image)
	}
	// A name that sorts before the one the workload has.
	credential("ir-a")
	if set := pass("rlark:1"); !reflect.DeepEqual(set.Spec, running.Spec) {
		t.Fatalf("a credential that came to match changed a running workload: %v", set.Spec.Template.Spec.ImagePullSecrets)
	}
	if err := local.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ir-b", Namespace: tenant.DefaultNamespace}}); err != nil {
		t.Fatal(err)
	}
	if set := pass("rlark:2"); !reflect.DeepEqual(set.Spec, running.Spec) {
		t.Fatalf("a deleted credential changed a running workload: %v", set.Spec.Template.Spec.ImagePullSecrets)
	}

	drifted := get()
	drifted.Spec.Template.Spec.Containers[0].Image = "registry.test:5443/fleet/run:by-hand"
	drifted.Spec.Template.Spec.Containers[0].Env = append(drifted.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: "BY_HAND", Value: "1"})
	if err := local.Update(ctx, drifted); err != nil {
		t.Fatal(err)
	}
	if set := pass("rlark:2"); !reflect.DeepEqual(set.Spec, running.Spec) {
		t.Fatalf("drift was not repaired to what ran: %#v", set.Spec.Template.Spec)
	}

	ready(0)
	expect(pass("rlark:2"), "rlark:2", "own", "ir-a")

	ready(1)
	credential("ir-c")
	var changed rlarkv1alpha1.Task
	if err := management.Get(ctx, client.ObjectKeyFromObject(task), &changed); err != nil {
		t.Fatal(err)
	}
	changed.Generation++
	changed.Spec.Workload.Template.Spec.Containers[0].Image = "registry.test:5443/fleet/run:v2"
	if err := management.Update(ctx, &changed); err != nil {
		t.Fatal(err)
	}
	set := pass("rlark:3")
	expect(set, "rlark:3", "own", "ir-a", "ir-c")
	if generation := set.Annotations[ManagementTaskGenerationAnnotation]; generation != fmt.Sprint(changed.Generation) {
		t.Fatalf("the workload is of Task generation %s", generation)
	}
}
