package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"
)

const (
	oldRLark = "registry.rlark.internal:5443/rlark/agent@sha256:1111111111110000000000000000000000000000000000000000000000000001"
	newRLark = "registry.rlark.internal:5443/rlark/agent@sha256:2222222222220000000000000000000000000000000000000000000000000002"
	oldUI    = "registry.rlark.internal:5443/rlark/rlark-ui@sha256:33333333333300000000000000000000000000000000000000000000000000a1"
	newUI    = "registry.rlark.internal:5443/rlark/rlark-ui@sha256:44444444444400000000000000000000000000000000000000000000000000a2"
	station  = "registry.rlark.internal:5443/rlark/station-agent@sha256:55555555555500000000000000000000000000000000000000000000000000b1"
	wg       = "registry.rlark.internal:5443/rlark/station-wireguard@sha256:66666666666600000000000000000000000000000000000000000000000000c1"
	oldRobot = "registry.rlark.internal:5443/rlark/s1u-robot@sha256:77777777777700000000000000000000000000000000000000000000000000d1"
	newRobot = "registry.rlark.internal:5443/rlark/s1u-robot@sha256:88888888888800000000000000000000000000000000000000000000000000d2"
	device   = "registry.rlark.internal:5443/fleet/robot@sha256:99999999999900000000000000000000000000000000000000000000000000e1"
	cache    = "registry.rlark.internal:5443/rlark/registry@sha256:aaaaaaaaaaaa00000000000000000000000000000000000000000000000000f1"
	upgrade  = "registry.rlark.internal:5443/rlark/rlark-upgrade@sha256:bbbbbbbbbbbb00000000000000000000000000000000000000000000000000a3"
)

// fakeSite is a site of two clusters that does
// what the real one does when it is written to: a Deployment or DaemonSet
// written gets Pods of its new template, an Addon written is observed and
// published, a compose service set runs its image. Every write is logged.
type fakeSite struct {
	t          *testing.T
	management *dynamicfake.FakeDynamicClient
	members    map[string]*fake.Clientset
	// memberDefinitions are the same clusters as the definitions the release writes reach them.
	memberDefinitions map[string]*dynamicfake.FakeDynamicClient
	// mcore is the management plane's ConfigMaps, where Addon Packages are published.
	mcore *fake.Clientset
	plane map[string]string
	// compose is the control plane's compose file and values as its machine has them; configs the hash of the
	// definition each running container was made from.
	compose ComposeFile
	configs map[string]string
	writes  []string
	uid     int
	// put is every installer laid down on the management machine.
	put []string
	// stuck is a Deployment ("<cluster>/<name>") whose new Pods never get ready, or the Station service that does not
	// say it is ready.
	stuck string
	// unrolled is a DaemonSet ("<cluster>/<name>") whose Pods the cluster agent does not come to replace.
	unrolled string
	// stuckAddon is an Addon ("<cluster>/<name>") that never gets Ready once it is written.
	stuckAddon string
	// meanwhile runs once, when the site's cache Addon is written: what someone else changes while it settles.
	meanwhile func()
	// conflicts is how many writes of a cluster agent's Deployment meet another's.
	conflicts int
	// resets is how many Addon writes the management plane fails as one that is busy fails them.
	resets int
	// alsoRecreate is a Pod owner that a write of the cluster agent also
	// replaces, as an agent that renders Addons from its built-in templates does.
	alsoRecreate string
	// cronJob is a CronJob whose Job makes a Pod while the cluster agent is written (an hourly backup).
	cronJob string
	// documentLevel is the level the running station-controller says it writes, 0 for one that does not say.
	documentLevel int32
}

var listKinds = map[schema.GroupVersionResource]string{
	objects.ClusterGVR: "ClusterList", objects.NodeGVR: "NodeList", objects.AddonGVR: "AddonList", stationidentity.SiteNetworkGVR: "SiteNetworkList",
	stationidentity.NetworkEnrollmentGVR:                                                  "NetworkEnrollmentList",
	{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}: "CustomResourceDefinitionList",
}

func object(apiVersion, kind, namespace, name string, fields map[string]any) *unstructured.Unstructured {
	content := map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": name, "namespace": namespace}}
	maps.Copy(content, fields)
	return &unstructured.Unstructured{Object: content}
}

func newFakeSite(t *testing.T) *fakeSite {
	s := &fakeSite{t: t, members: map[string]*fake.Clientset{}, memberDefinitions: map[string]*dynamicfake.FakeDynamicClient{}, mcore: fake.NewClientset(),
		plane: map[string]string{"rlark-server": oldRLark, "rlark-controller-manager": oldRLark, "rlark-gateway": oldRLark, "rlark-ui": oldUI,
			stationAPI: oldRLark, stationController: oldRLark},
		compose: ComposeFile{File: "services: {}\n", Variables: map[string]string{"R": "/var/lib/rlark"}}, configs: map[string]string{}}
	for service, image := range s.plane {
		s.configs[service] = fakeHash(s.compose, service, image)
	}
	var objects []runtime.Object
	objects = append(objects, object("station.rlark.io/v1alpha1", "SiteNetwork", "station-system", "default", map[string]any{"status": map[string]any{"members": int64(2)}}))
	for _, cluster := range []string{"lab", "office"} {
		clusterObject := object("rlinf.io/v1alpha1", "Cluster", "", cluster, map[string]any{
			"spec":   map[string]any{"agentNamespace": cluster, "nodeAgents": map[string]any{"enabled": true, "image": oldRLark, "nodeSelector": map[string]any{"rlark.io/enabled": "true"}}},
			"status": map[string]any{"phase": "Online"},
		})
		clusterObject.SetUID(types.UID(cluster + "-uid"))
		clusterObject.SetResourceVersion("1")
		objects = append(objects, clusterObject)
		objects = append(objects, object("rlinf.io/v1alpha1", "Node", cluster, cluster+"-1", map[string]any{"status": map[string]any{"phase": "Online"}}))
	}
	objects = append(objects,
		s.addon("lab", "s1u-robot", "v1.1.0", map[string]string{"image": oldRobot, "deviceImage": device, "reboot": "idle"}),
		s.addon("lab", "site-registry", "v0.2.0", map[string]string{"image": cache, "role": "cache", "prewarm": oldRobot}))
	s.management = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, objects...)
	s.reactors()

	for _, cluster := range []string{"lab", "office"} {
		member := fake.NewClientset(&coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Namespace: "rlark-system", Name: "rlark-agent-upgrade"},
		})
		s.members[cluster] = member
		definitions := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
		// A server-side apply makes the object, or makes it what it states.
		definitions.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
			patch := action.(k8stesting.PatchAction)
			s.writes = append(s.writes, fmt.Sprintf("%s definition %s %s", cluster, action.GetResource().Resource, patch.GetName()))
			applied := &unstructured.Unstructured{}
			if err := json.Unmarshal(patch.GetPatch(), &applied.Object); err != nil {
				return true, nil, err
			}
			tracker := definitions.Tracker()
			if _, err := tracker.Get(action.GetResource(), action.GetNamespace(), patch.GetName()); apierrors.IsNotFound(err) {
				return true, applied, tracker.Create(action.GetResource(), applied, action.GetNamespace())
			}
			return true, applied, tracker.Update(action.GetResource(), applied, action.GetNamespace())
		})
		s.memberDefinitions[cluster] = definitions
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: cluster + "-1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
		s.create(member, node)
		replicas := int32(1)
		// As the live site's were installed by hand: named and its container named each its own way.
		agentName, containerName, hostNetwork := map[string]string{"lab": "rlark-agent", "office": "rlark-cluster-agent"}[cluster], map[string]string{"lab": "rlark-agent", "office": "agent"}[cluster], cluster == "office"
		agent := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: agentName}, Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{HostNetwork: hostNetwork, Containers: []corev1.Container{{Name: containerName, Image: oldRLark, Args: map[string][]string{"lab": {"--mode", "cluster", "--image=" + oldRLark, "--metrics-bind-address", ":0"}, "office": {"--mode=cluster", "--image", oldRLark}}[cluster]}}}},
		}}
		s.create(member, agent)
		s.rollDeployment(cluster, agent)
		nodeAgents := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: nodeAgentDaemon}, Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": nodeAgentDaemon}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent", Image: oldRLark}}}},
		}}
		s.create(member, nodeAgents)
		s.rollDaemonSet(cluster, nodeAgents)
		for _, name := range StationDaemonSets {
			containers := []corev1.Container{{Name: "station-agent", Image: station}}
			if name == "station-agent-network" {
				containers = append(containers, corev1.Container{Name: "wireguard", Image: wg})
			}
			daemonSet := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: stationNamespace, Name: name, Annotations: map[string]string{rlark.RolloutAnnotation: "{}"}}, Spec: appsv1.DaemonSetSpec{
				Selector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
				UpdateStrategy: appsv1.DaemonSetUpdateStrategy{Type: appsv1.RollingUpdateDaemonSetStrategyType},
				Template:       corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: containers}},
			}}
			s.create(member, daemonSet)
			s.rollDaemonSet(cluster, daemonSet)
		}
		if cluster == "lab" {
			s.pod(cluster, "rlark-system", "s1u-robot", "DaemonSet", "", corev1.Container{Name: "robot", Image: oldRobot})
		}
		member.PrependReactor("update", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
			deployment := action.(k8stesting.UpdateAction).GetObject().(*appsv1.Deployment)
			if s.conflicts > 0 {
				s.conflicts--
				return true, nil, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, deployment.Name, errors.New("the object has been modified"))
			}
			s.writes = append(s.writes, fmt.Sprintf("%s deployment %s %s", cluster, deployment.Name, deployment.Spec.Template.Spec.Containers[0].Image))
			_ = member.Tracker().Update(schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, deployment, deployment.Namespace)
			s.rollDeployment(cluster, deployment)
			if clusterupgrade.Argument(deployment.Spec.Template.Spec.Containers[0].Args, "--mode") == "cluster" && s.alsoRecreate != "" {
				s.pod(cluster, "rlark-system", s.alsoRecreate, "DaemonSet", "", corev1.Container{Name: "robot", Image: oldRobot})
			}
			if s.cronJob != "" {
				s.pod(cluster, "rlark-system", s.cronJob+"-29913725", "Job", "", corev1.Container{Name: "backup", Image: oldRobot})
			}
			return true, deployment, nil
		})
		member.PrependReactor("update", "daemonsets", func(action k8stesting.Action) (bool, runtime.Object, error) {
			update := action.(k8stesting.UpdateActionImpl)
			daemonSets := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}
			daemonSet := update.GetObject().(*appsv1.DaemonSet).DeepCopy()
			// What an API server makes of the one it is given: it fills in what is not stated, and a template that
			// is not the one it holds is the next generation.
			daemonSet.Spec.Template.Spec.SchedulerName = corev1.DefaultSchedulerName
			for i := range daemonSet.Spec.Template.Spec.Containers {
				daemonSet.Spec.Template.Spec.Containers[i].TerminationMessagePath = corev1.TerminationMessagePathDefault
			}
			object, _ := member.Tracker().Get(daemonSets, daemonSet.Namespace, daemonSet.Name)
			held := object.(*appsv1.DaemonSet)
			daemonSet.Generation = held.Generation
			if !equality.Semantic.DeepEqual(held.Spec.Template, daemonSet.Spec.Template) {
				daemonSet.Generation++
				metav1.SetMetaDataAnnotation(&daemonSet.ObjectMeta, appsv1.DeprecatedTemplateGeneration, fmt.Sprint(daemonSet.Generation))
			}
			// A dry run answers what the object would be and writes nothing.
			if len(update.UpdateOptions.DryRun) > 0 {
				return true, daemonSet, nil
			}
			daemonSet.Status.ObservedGeneration = daemonSet.Generation
			s.writes = append(s.writes, fmt.Sprintf("%s daemonset %s %s", cluster, daemonSet.Name, daemonSet.Spec.UpdateStrategy.Type))
			_ = member.Tracker().Update(daemonSets, daemonSet, daemonSet.Namespace)
			if cluster+"/"+daemonSet.Name != s.unrolled {
				s.rollDaemonSet(cluster, daemonSet)
			}
			return true, daemonSet, nil
		})
	}
	return s
}

func (s *fakeSite) create(member *fake.Clientset, object runtime.Object) {
	if err := member.Tracker().Add(object); err != nil {
		s.t.Fatal(err)
	}
}

func (s *fakeSite) addon(cluster, name, version string, values map[string]string) *unstructured.Unstructured {
	anyValues := map[string]any{}
	for key, value := range values {
		anyValues[key] = value
	}
	addon := object("rlinf.io/v1alpha1", "Addon", cluster, name, map[string]any{
		"spec":   map[string]any{"addonName": name, "version": version, "values": anyValues},
		"status": map[string]any{"phase": "Ready", "observedGeneration": int64(1), "image": values["image"], "version": version},
	})
	addon.SetGeneration(1)
	return addon
}

// pod replaces the Pods of an owner with one of the given containers.
func (s *fakeSite) pod(cluster, namespace, owner, kind, ownerObject string, containers ...corev1.Container) *corev1.Pod {
	member := s.members[cluster]
	// The tracker, not the client: this runs inside the client's reactors.
	listed, _ := member.Tracker().List(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, schema.GroupVersionKind{Version: "v1", Kind: "Pod"}, namespace)
	for _, pod := range listed.(*corev1.PodList).Items {
		if ownerOf(pod) == owner {
			_ = member.Tracker().Delete(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, namespace, pod.Name)
		}
	}
	s.uid++
	ready := corev1.ConditionTrue
	if cluster+"/"+owner == s.stuck {
		ready = corev1.ConditionFalse
	}
	ownerName := cmpOr(ownerObject, owner)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: fmt.Sprintf("%s-%d", owner, s.uid), UID: types.UID(fmt.Sprint(s.uid)),
			Labels: map[string]string{"app": owner}, OwnerReferences: []metav1.OwnerReference{{Kind: kind, Name: ownerName}}},
		Spec:   corev1.PodSpec{NodeName: cluster + "-1", Containers: containers},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
	}
	s.create(member, pod)
	return pod
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *fakeSite) rollDeployment(cluster string, deployment *appsv1.Deployment) {
	s.pod(cluster, deployment.Namespace, deployment.Name, "ReplicaSet", deployment.Name+"-5d8f", deployment.Spec.Template.Spec.Containers...)
	ready := int32(1)
	if cluster+"/"+deployment.Name == s.stuck {
		ready = 0
	}
	deployment.Status = appsv1.DeploymentStatus{ObservedGeneration: deployment.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: ready, AvailableReplicas: ready}
	_ = s.members[cluster].Tracker().Update(schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, deployment, deployment.Namespace)
}

func (s *fakeSite) rollDaemonSet(cluster string, daemonSet *appsv1.DaemonSet) {
	pod := s.pod(cluster, daemonSet.Namespace, daemonSet.Name, "DaemonSet", "", daemonSet.Spec.Template.Spec.Containers...)
	pod.Labels[rollout.TemplateGenerationLabel] = daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration]
	_ = s.members[cluster].Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, pod, pod.Namespace)
}

func (s *fakeSite) Images(context.Context) (map[string]string, error) {
	return maps.Clone(s.plane), nil
}

// fakeHash is a service's definition by compose and its image (every value counts for every service).
func fakeHash(compose ComposeFile, service, image string) string {
	return registry.Digest([]byte(fmt.Sprint(compose.File, compose.Variables, service, image)))[7:23]
}

func (s *fakeSite) Configs(context.Context) (map[string]string, error) {
	return maps.Clone(s.configs), nil
}

func (s *fakeSite) Compose(context.Context) (*ComposeFile, error) {
	return &ComposeFile{File: s.compose.File, Variables: maps.Clone(s.compose.Variables)}, nil
}

func (s *fakeSite) Hashes(_ context.Context, compose ComposeFile, images map[string]string) (map[string]string, error) {
	hashes := map[string]string{}
	for service, image := range images {
		hashes[service] = fakeHash(compose, service, image)
	}
	return hashes, nil
}

func (s *fakeSite) Write(_ context.Context, compose ComposeFile) error {
	s.writes = append(s.writes, "compose files")
	s.compose = ComposeFile{File: compose.File, Variables: maps.Clone(compose.Variables)}
	return nil
}

func (s *fakeSite) Pull(_ context.Context, image string) error {
	if strings.Contains(image, "missing") {
		return errors.New("manifest unknown")
	}
	return nil
}

func (s *fakeSite) Set(_ context.Context, service, image string) error {
	s.writes = append(s.writes, "compose "+service+" "+image)
	s.plane[service] = image
	s.configs[service] = fakeHash(s.compose, service, image)
	return nil
}

// installerSum is the SHA-256 of an installer by its artifact.
func installerSum(artifact string) string { return registry.Digest([]byte(artifact))[7:] }

func (s *fakeSite) Put(_ context.Context, artifact string) (string, error) {
	s.put = append(s.put, artifact)
	return installerSum(artifact), nil
}

// Served: Station API serves the installer the compose values name.
func (s *fakeSite) Served(context.Context) (string, error) {
	return installerSum(s.compose.Variables[installerVariable]), nil
}

func (s *fakeSite) Ready(_ context.Context, service string) error {
	if service == s.stuck {
		return errors.New("answers 503 Service Unavailable")
	}
	return nil
}

func (s *fakeSite) DocumentLevel(context.Context) (int32, error) {
	if s.documentLevel == 0 {
		return 0, errors.New("answers 404 Not Found")
	}
	return s.documentLevel, nil
}

// reactors are the management plane's controllers as far as a release meets them: an Addon written is observed
// (its generation, Ready) and the robots' one replaces its Pods when its image changed; a Cluster's node agents
// written are rolled; every write is logged.
func (s *fakeSite) reactors() {
	tracker := s.management.Tracker()
	s.management.PrependReactor("*", "addons", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetVerb() != "update" && action.GetVerb() != "create" {
			return false, nil, nil
		}
		if s.resets > 0 {
			s.resets--
			return true, nil, apierrors.NewServiceUnavailable("the management plane is starting")
		}
		addon := action.(k8stesting.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		version, _, _ := unstructured.NestedString(addon.Object, "spec", "version")
		image, _, _ := unstructured.NestedString(addon.Object, "spec", "values", "image")
		s.writes = append(s.writes, fmt.Sprintf("addon %s/%s %s", addon.GetNamespace(), addon.GetName(), version))
		addon.SetGeneration(addon.GetGeneration() + 1)
		_ = unstructured.SetNestedField(addon.Object, addon.GetGeneration(), "status", "observedGeneration")
		phase := "Ready"
		if addon.GetNamespace()+"/"+addon.GetName() == s.stuckAddon {
			phase = "Upgrading"
		}
		_ = unstructured.SetNestedField(addon.Object, phase, "status", "phase")
		if s.meanwhile != nil && addon.GetName() == "site-registry" {
			s.meanwhile()
			s.meanwhile = nil
		}
		_ = unstructured.SetNestedField(addon.Object, version, "status", "version")
		if was, _, _ := unstructured.NestedString(addon.Object, "status", "image"); addon.GetName() == "s1u-robot" && was != image {
			_ = unstructured.SetNestedField(addon.Object, image, "status", "image")
			s.pod(addon.GetNamespace(), "rlark-system", "s1u-robot", "DaemonSet", "", corev1.Container{Name: "robot", Image: image})
		}
		if action.GetVerb() == "create" {
			return true, addon, tracker.Create(objects.AddonGVR, addon, addon.GetNamespace())
		}
		return true, addon, tracker.Update(objects.AddonGVR, addon, addon.GetNamespace())
	})
	s.management.PrependReactor("update", "clusters", func(action k8stesting.Action) (bool, runtime.Object, error) {
		cluster := action.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured)
		s.writes = append(s.writes, "node-agents "+cluster.GetName())
		if selector, _, _ := unstructured.NestedStringMap(cluster.Object, "spec", "nodeAgents", "nodeSelector"); len(selector) == 0 {
			s.t.Errorf("node-agents of %s written without the selector it had", cluster.GetName())
		}
		image, _, _ := unstructured.NestedString(cluster.Object, "spec", "nodeAgents", "image")
		member := s.members[cluster.GetName()]
		object, err := member.Tracker().Get(schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, agentNamespace, nodeAgentDaemon)
		if err != nil {
			return true, nil, err
		}
		daemonSet := object.(*appsv1.DaemonSet)
		daemonSet.Spec.Template.Spec.Containers[0].Image = image
		_ = member.Tracker().Update(schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, daemonSet, agentNamespace)
		s.rollDaemonSet(cluster.GetName(), daemonSet)
		return true, cluster, tracker.Update(objects.ClusterGVR, cluster, "")
	})
}

func (s *fakeSite) site(environment Environment) *Site {
	members := map[string]kubernetes.Interface{}
	for name, member := range s.members {
		members[name] = member
	}
	memberDefinitions := map[string]dynamic.Interface{}
	for name, definitions := range s.memberDefinitions {
		memberDefinitions[name] = definitions
	}
	return &Site{Environment: environment, Management: s.management, Core: s.mcore, Members: members, MemberDefinitions: memberDefinitions, Plane: s, Station: s}
}

const releaseYAML = `name: candidate
source: {rlark: 1111111111111111111111111111111111111111}
images:
  rlark-server: &rlark ` + newRLark + `
  rlark-controller-manager: *rlark
  rlark-gateway: *rlark
  rlark-ui: ` + newUI + `
  astribot-iam: *rlark
  station-api: *rlark
  station-controller: *rlark
  station-agent: ` + station + `
  station-wireguard: ` + wg + `
  cluster-agent: *rlark
  node-agent: *rlark
  tools: ` + oldRLark + `
  rlark-upgrade: ` + upgrade + `
  s1u-robot: ` + newRobot + `
  fleet-robot: ` + device + `
  site-registry: ` + cache + `
addons:
  s1u-robot:
    version: v1.3.9
    values: {image: "{{images.s1u-robot}}", deviceImage: "{{images.fleet-robot}}"}
    after: [site-registry]
  site-registry:
    version: v0.2.9
    values: {image: "{{images.site-registry}}", prewarm: "{{images.s1u-robot}},{{images.fleet-robot}}"}
`

const environmentYAML = `name: live
release: ../releases/candidate.yaml
management: {kubeconfig: /dev/null}
addonCatalog: /dev/null
controlPlane: {project: rlark, compose: /dev/null, env: /dev/null}
station: {pullSecret: ir-0123456789abcdef}
registry: {name: registry.rlark.internal:5443, source: {address: "http://registry.example:5000"}}
state: STATE
`

// testClusters are the fake site's clusters and the Addons installed in each, as the management plane has them
// (Site.Installed).
var testClusters = map[string][]string{"lab": {"s1u-robot", "site-registry"}, "office": nil}

func writeFiles(t *testing.T) (string, Environment, Release) {
	dir := t.TempDir()
	// The versions of the test's Addons are the catalog directory's (as the Gateway's runtime one), none built in.
	for _, item := range []string{"s1u-robot v1.1.0", "s1u-robot v1.3.9", "site-registry v0.2.0", "site-registry v0.2.9"} {
		name, version, _ := strings.Cut(item, " ")
		path := filepath.Join(dir, "catalog", name+"-"+version, "addon.yaml")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("name: "+name+"\nversion: "+version+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	addons.Catalog.SetDirectory(filepath.Join(dir, "catalog"))
	for name, content := range map[string]string{
		"releases/candidate.yaml": releaseYAML,
		"environments/live.yaml":  strings.Replace(environmentYAML, "STATE", filepath.Join(dir, "state"), 1),
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	environment, release, err := LoadEnvironment(filepath.Join(dir, "environments/live.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return dir, environment, release
}

func newRun(t *testing.T, s *fakeSite, environment Environment, desired State, out *bytes.Buffer) *Run {
	stationAgents, err := os.ReadFile("../../../../astribot/station/deploy/station-agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return &Run{
		Site: s.site(environment), Desired: desired, Tree: &Tree{Commit: "1111111111111111111111111111111111111111", Files: map[string]string{"station-agent.yaml": string(stationAgents)}},
		progress: newProgress(),
		Name:     "candidate", Timeout: 50 * time.Millisecond, Poll: time.Millisecond, Out: out,
		RollbackCommand: func(before string) string { return "rlarkctl release apply -e live.yaml --to " + before + " --back" },
	}
}

func TestDesired(t *testing.T) {
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	lab := desired.Clusters["lab"]
	if got := lab.Addons["s1u-robot"]; got.Version != "v1.3.9" || got.Values["image"] != newRobot || got.Values["deviceImage"] != device {
		t.Errorf("s1u-robot: %+v", got)
	}
	if got := lab.Addons["site-registry"].Values["prewarm"]; got != newRobot+","+device {
		t.Errorf("prewarm: %s", got)
	}
	if lab.Agent != newRLark || lab.Tools != oldRLark || desired.ControlPlane["rlark-ui"] != newUI {
		t.Errorf("components: %+v", desired)
	}
	// A cluster runs the release's Addons it has installed, and no other.
	made := environment.Desired(release, map[string][]string{"robots-2": {"s1u-robot", "csi"}})
	if got := made.Clusters["robots-2"]; got.Agent != newRLark || len(got.Addons) != 1 || got.Addons["s1u-robot"].Version != "v1.3.9" || got.Addons["s1u-robot"].Values["image"] != newRobot {
		t.Errorf("a cluster the environment does not state: %+v", got)
	}
	// An Addon the environment states for a cluster is installed there with the site's values and the release's,
	// and keeps the site's once it is installed.
	environment.Addons = map[string]map[string]map[string]string{"office": {"site-registry": {"nodeSelector": "kubernetes.io/hostname=cache", "prewarm": "stale"}}}
	for _, installed := range [][]string{nil, {"site-registry"}} {
		stated := environment.Desired(release, map[string][]string{"office": installed}).Clusters["office"].Addons
		if got := stated["site-registry"]; len(stated) != 1 || got.Version != "v0.2.9" || got.Values["nodeSelector"] != "kubernetes.io/hostname=cache" || got.Values["prewarm"] != newRobot+","+device {
			t.Errorf("an Addon the environment states (installed %v): %+v", installed, stated)
		}
	}
	run := Run{Desired: environment.Desired(release, map[string][]string{"office": nil})}
	changes, err := run.changes(t.Context(), "addons", State{Clusters: map[string]ClusterState{"office": {}}})
	if err != nil || len(changes) != 1 || changes[0].What != "office/site-registry" || changes[0].To != "install v0.2.9" {
		t.Errorf("the plan of an Addon to install: %+v", changes)
	}
}

func TestLoadReleaseRefusesAnImageWithoutItsDigest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.yaml")
	_ = os.WriteFile(path, []byte(strings.Replace(releaseYAML, "rlark-ui: "+newUI, "rlark-ui: registry.rlark.internal:5443/rlark/rlark-ui:latest", 1)), 0o644)
	if _, err := LoadRelease(path); err == nil || !strings.Contains(err.Error(), "rlark-ui is not named by its digest") {
		t.Errorf("%v", err)
	}
	_ = os.WriteFile(path, []byte(strings.Replace(releaseYAML, "{{images.fleet-robot}}\"}", "{{images.fleet-gpu}}\"}", 1)), 0o644)
	if _, err := LoadRelease(path); err == nil || !strings.Contains(err.Error(), "fleet-gpu") {
		t.Errorf("%v", err)
	}
}

func TestApplyWalksTheStagesInOrderAndReadsBack(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	at := func(prefix string) int {
		i := slices.IndexFunc(s.writes, func(write string) bool { return strings.HasPrefix(write, prefix) })
		if i < 0 {
			t.Fatalf("no write %q in %v", prefix, s.writes)
		}
		return i
	}
	for _, pair := range [][2]string{
		{"compose rlark-gateway", "lab deployment rlark-agent"},
		{"compose rlark-gateway", "compose station-api"},
		{"compose station-api", "compose station-controller"},
		{"compose station-controller", "lab deployment rlark-agent"},
		{"lab deployment rlark-agent", "office deployment rlark-cluster-agent"}, // one cluster at a time
		{"office deployment rlark-cluster-agent", "node-agents lab"},
		{"node-agents office", "lab daemonset station-agent-host OnDelete"},
		{"office daemonset station-agent-host", "compose rlark-server"}, // the server after every agent
		{"compose rlark-controller-manager", "compose astribot-iam"},
		{"compose astribot-iam", "compose rlark-ui"},
		{"compose rlark-ui", "addon lab/site-registry v0.2.9"},
		{"addon lab/site-registry v0.2.9", "addon lab/s1u-robot v1.3.9"}, // the cache before what pulls through it
	} {
		if at(pair[0]) >= at(pair[1]) {
			t.Errorf("%s is not before %s: %v", pair[0], pair[1], s.writes)
		}
	}
	current, err := run.Site.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := run.Plan(context.Background(), current)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 0 {
		t.Errorf("the site is not the release after the run: %v", plan)
	}
	agent, _ := s.members["office"].AppsV1().Deployments(agentNamespace).Get(context.Background(), "rlark-cluster-agent", metav1.GetOptions{})
	if args := agent.Spec.Template.Spec.Containers[0].Args; !slices.Equal(args, []string{"--mode=cluster", "--image", oldRLark, "--metrics-bind-address=127.0.0.1:10381"}) {
		t.Errorf("the office agent's arguments: %v", args)
	}
	if limit := agent.Spec.Template.Spec.Containers[0].Resources.Limits.Memory().String(); limit != "4Gi" {
		t.Errorf("the office agent's memory limit: %s", limit)
	}
	lab, _ := s.members["lab"].AppsV1().Deployments(agentNamespace).Get(context.Background(), "rlark-agent", metav1.GetOptions{})
	if args := lab.Spec.Template.Spec.Containers[0].Args; !slices.Equal(args, []string{"--mode", "cluster", "--image=" + oldRLark, "--metrics-bind-address", "127.0.0.1:10381"}) {
		t.Errorf("the lab agent's arguments: %v", args)
	}
	if probe := agent.Spec.Template.Spec.Containers[0].ReadinessProbe; probe == nil || probe.HTTPGet.Port.IntVal != 10382 || agent.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("the agent's Deployment: %+v %+v", probe, agent.Spec.Strategy)
	}
	for _, line := range []string{"the state before is recorded in", "cluster-agents: done in", "Pods made anew: lab rlark-system/rlark-agent(1)", "every stage done"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the record lacks %q:\n%s", line, out.String())
		}
	}

	// A second run finds nothing to do and writes nothing.
	s.writes = nil
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.writes) != 0 {
		t.Errorf("a second run wrote %v", s.writes)
	}

	// Back to the record of the state before: the server goes back before the agents.
	records, _ := filepath.Glob(filepath.Join(environment.State, "*-before.json"))
	slices.Sort(records)
	data, err := os.ReadFile(records[0])
	if err != nil {
		t.Fatal(err)
	}
	var before State
	if err := json.Unmarshal(data, &before); err != nil {
		t.Fatal(err)
	}
	back := newRun(t, s, environment, before, &out)
	back.Back, back.Tree = true, nil
	s.writes = nil
	if err := back.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if at("compose rlark-server") >= at("office deployment rlark-cluster-agent") || at("addon lab/s1u-robot v1.1.0") >= at("compose rlark-server") {
		t.Errorf("going back is not in reverse: %v", s.writes)
	}
	if current, _ = back.Site.Read(context.Background()); current.Clusters["lab"].Agent != oldRLark || current.ControlPlane["rlark-gateway"] != oldRLark {
		t.Errorf("not back: %+v", current)
	}
}

func TestApplyWaitsForAGatewayThatIsStarting(t *testing.T) {
	s := newFakeSite(t)
	s.resets, s.conflicts = 2, 1
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	// Exercise both retries even when coverage tests in other packages are busy.
	run.Timeout = 2 * time.Second
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// A Station container that runs the release's image by a registry's address (the cloud's wireguard by
// 10.254.240.1:5443, the tunnel's entry to be removed) is given the release's name, and the run settles on it.
func TestApplyGivesStationContainersTheReleasesName(t *testing.T) {
	s := newFakeSite(t)
	daemonSets := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}
	byAddress := strings.Replace(wg, "registry.rlark.internal:5443", "10.254.240.1:5443", 1)
	object, _ := s.members["lab"].Tracker().Get(daemonSets, stationNamespace, "station-agent-network")
	network := object.(*appsv1.DaemonSet)
	for i, container := range network.Spec.Template.Spec.Containers {
		if container.Name == "wireguard" {
			network.Spec.Template.Spec.Containers[i].Image = byAddress
		}
	}
	_ = s.members["lab"].Tracker().Update(daemonSets, network, stationNamespace)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "lab station-wireguard: "+byAddress[:len(byAddress)-52]) {
		t.Errorf("the plan does not change the name:\n%s", out.String())
	}
	object, _ = s.members["lab"].Tracker().Get(daemonSets, stationNamespace, "station-agent-network")
	for _, container := range object.(*appsv1.DaemonSet).Spec.Template.Spec.Containers {
		if container.Name == "wireguard" && container.Image != wg {
			t.Errorf("wireguard runs %s, not %s", container.Image, wg)
		}
	}
	if plan, err := run.Plan(context.Background(), mustRead(t, run.Site)); err != nil || len(plan) != 0 {
		t.Errorf("after the run: %v %v", plan, err)
	}
}

func mustRead(t *testing.T, site *Site) State {
	state, err := site.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// A member with a document whose gateway states no level (a robot that is off) stops the controller only where the
// release raises the level, or where the running controller does not say its own.
func TestAGatewayWithoutALevelStopsOnlyARaise(t *testing.T) {
	stages, err := LoadStages(StagesYAML)
	if err != nil {
		t.Fatal(err)
	}
	level := stages[slices.IndexFunc(stages, func(stage Stage) bool { return stage.Name == "controller" })].Gate[0].Level
	for running, passes := range map[int32]bool{level: true, level - 1: false, 0: false} {
		s := newFakeSite(t)
		s.documentLevel = running
		off := object("station.rlark.io/v1alpha1", "NetworkEnrollment", "lab", "s1u-off", map[string]any{"status": map[string]any{"phase": "Enrolled", "configHash": "aaaa"}})
		if err := s.management.Tracker().Create(stationidentity.NetworkEnrollmentGVR, off, "lab"); err != nil {
			t.Fatal(err)
		}
		_, environment, release := writeFiles(t)
		var out bytes.Buffer
		err := newRun(t, s, environment, environment.Desired(release, testClusters), &out).Apply(context.Background())
		var stopped *StageError
		if passes && err != nil || !passes && (!errors.As(err, &stopped) || !strings.Contains(stopped.Reading, "lab/s1u-off gateway states no level")) {
			t.Errorf("running level %d: %v\n%s", running, err, out.String())
		}
	}
}

func TestApplyStopsAtAStageThatDoesNotSettle(t *testing.T) {
	s := newFakeSite(t)
	s.stuck = "lab/rlark-agent"
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	err := newRun(t, s, environment, desired, &out).Apply(context.Background())
	var stopped *StageError
	if !errors.As(err, &stopped) || stopped.Stage != "cluster-agents" || !strings.Contains(stopped.Reading, "0 ready") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "cluster-agents: cluster lab: waiting (until ") {
		t.Errorf("the wait does not say what it waits for:\n%s", out.String())
	}
	if slices.ContainsFunc(s.writes, func(write string) bool {
		return strings.HasPrefix(write, "office deployment rlark-cluster-agent") || strings.HasPrefix(write, "compose rlark-server")
	}) {
		t.Errorf("went on after the stage stopped: %v", s.writes)
	}
	if !strings.Contains(out.String(), "--to "+stopped.Before+" --back") {
		t.Errorf("no way back printed:\n%s", out.String())
	}
}

func TestApplyGoesOnWhereARunStopped(t *testing.T) {
	s := newFakeSite(t)
	s.stuck = stationAPI
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err == nil {
		t.Fatal("a Station API that does not come up did not stop the run")
	}
	// What stopped it is mended; the same command again: it goes on after the stage that is as stated.
	s.stuck, s.writes = "", nil
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "station-api: as the release states, nothing to do") || !slices.Contains(s.writes, "compose station-controller "+newRLark) {
		t.Errorf("the run did not go on at the controller: %v %v\n%s", s.put, s.writes, out.String())
	}
}

func (s *fakeSite) setAddon(cluster, name, value string, field ...string) {
	object, err := s.management.Tracker().Get(objects.AddonGVR, cluster, name)
	if err != nil {
		s.t.Fatal(err)
	}
	addon := object.(*unstructured.Unstructured).DeepCopy()
	_ = unstructured.SetNestedField(addon.Object, value, field...)
	if err := s.management.Tracker().Update(objects.AddonGVR, addon, cluster); err != nil {
		s.t.Fatal(err)
	}
}

// A run that stopped with everything written and an Addon not Ready leaves an empty plan: the same command again
// still waits for that Addon, and is done only once it is Ready.
func TestARunAfterOneThatStoppedWaitsForWhatThatOneWrote(t *testing.T) {
	s := newFakeSite(t)
	s.stuckAddon = "lab/s1u-robot"
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	desired.Record = map[string]string{"release": "candidate"}
	for i := range 2 {
		var out bytes.Buffer
		err := newRun(t, s, environment, desired, &out).Apply(context.Background())
		var stopped *StageError
		if !errors.As(err, &stopped) || stopped.Stage != "addons" || !strings.Contains(stopped.Reading, "lab/s1u-robot: Upgrading") {
			t.Fatalf("run %d: %v\n%s", i, err, out.String())
		}
		if i == 1 && !strings.Contains(out.String(), "environment live: 0 changes") {
			t.Fatalf("the plan is not empty:\n%s", out.String())
		}
	}
	if record, _ := readRecord(context.Background(), s.mcore); record != nil {
		t.Fatalf("a release that did not settle is recorded: %v", record)
	}
	s.setAddon("lab", "s1u-robot", "Ready", "status", "phase")
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(environment.State, "not-ready-addons.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run that is done left what the next one must not read: %v", err)
	}
}

// An Addon the new cluster agent broke comes up only once the agent is taken back, stages after the Addons' own.
func TestARunBackIsNotHeldUpByAnAddonTheNewAgentBroke(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	s.members["lab"].PrependReactor("update", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		phase := "Ready"
		if action.(k8stesting.UpdateAction).GetObject().(*appsv1.Deployment).Spec.Template.Spec.Containers[0].Image == newRLark {
			phase = "Failed"
		}
		s.setAddon("lab", "s1u-robot", phase, "status", "phase")
		return false, nil, nil
	})
	var out bytes.Buffer
	run := newRun(t, s, environment, environment.Desired(release, testClusters), &out)
	before := mustRead(t, run.Site)
	var stopped *StageError
	if err := run.Apply(context.Background()); !errors.As(err, &stopped) || stopped.Stage != "cluster-agents" {
		t.Fatalf("%v\n%s", err, out.String())
	}
	back := newRun(t, s, environment, before, &out)
	back.Back, back.Tree = true, nil
	if err := back.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if agent := mustRead(t, back.Site).Clusters["lab"].Agent; agent != oldRLark {
		t.Errorf("the agent is not back: %s", agent)
	}
	if _, err := os.Stat(filepath.Join(environment.State, "not-ready-addons.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run back that is done left what the next one must not read: %v", err)
	}
}

// An Addon version that did not come up is taken back, and the run back is done only once the earlier one is Ready.
func TestARunBackWaitsForTheAddonItTakesBack(t *testing.T) {
	s := newFakeSite(t)
	s.stuckAddon = "lab/s1u-robot"
	_, environment, release := writeFiles(t)
	var out bytes.Buffer
	run := newRun(t, s, environment, environment.Desired(release, testClusters), &out)
	before := mustRead(t, run.Site)
	var stopped *StageError
	if err := run.Apply(context.Background()); !errors.As(err, &stopped) || stopped.Stage != "addons" {
		t.Fatalf("%v\n%s", err, out.String())
	}
	back := newRun(t, s, environment, before, &out)
	back.Back, back.Tree = true, nil
	if err := back.Apply(context.Background()); !errors.As(err, &stopped) || stopped.Stage != "addons" || !strings.Contains(stopped.Reading, "lab/s1u-robot") {
		t.Fatalf("the run back with the Addon not Ready: %v\n%s", err, out.String())
	}
	s.setAddon("lab", "s1u-robot", "Ready", "status", "phase")
	again := newRun(t, s, environment, before, &out)
	again.Back, again.Tree = true, nil
	if err := again.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// An Addon that was not Ready before the run is written and not waited for, and those after it are written too.
func TestAnAddonNotReadyBeforeTheRunHoldsNothingUp(t *testing.T) {
	s := newFakeSite(t)
	s.stuckAddon = "lab/site-registry"
	s.setAddon("lab", "site-registry", "Installing", "status", "phase")
	_, environment, release := writeFiles(t)
	var out bytes.Buffer
	if err := newRun(t, s, environment, environment.Desired(release, testClusters), &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !slices.Contains(s.writes, "addon lab/s1u-robot v1.3.9") {
		t.Errorf("the Addon after it is not written: %v", s.writes)
	}
}

// Which Addons a run waits for, by what was not Ready before it, before the run it goes on from, and what it writes.
func TestTheAddonsARunWaitsFor(t *testing.T) {
	baseline := Snapshot{Addons: map[string]Addon{"lab/old": {Phase: "Failed"}, "lab/new": {Phase: "Upgrading"}, "lab/ready": {Phase: "Ready"}}}
	for name, test := range map[string]struct {
		kept             string
		back             bool
		before, written  []string
		keptAfterReading string
	}{
		"a first run":            {before: []string{"lab/ready"}, written: []string{"lab/ready"}, keptAfterReading: `["lab/new","lab/old"]`},
		"a run that goes on":     {kept: `["lab/old"]`, before: []string{"lab/new", "lab/ready"}, written: []string{"lab/new", "lab/ready"}, keptAfterReading: `["lab/old"]`},
		"a run back":             {kept: `["lab/old"]`, back: true, before: []string{"lab/ready"}, written: []string{"lab/new", "lab/ready"}, keptAfterReading: `["lab/old"]`},
		"a run back of one done": {back: true, before: []string{"lab/ready"}, written: []string{"lab/new", "lab/old", "lab/ready"}, keptAfterReading: `["lab/new","lab/old"]`},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "not-ready-addons.json")
			if test.kept != "" {
				if err := os.WriteFile(path, []byte(test.kept), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			run := &Run{Back: test.back, log: logTo{out: io.Discard}, progress: newProgress()}
			if err := run.keepNotReadyAddons(path, baseline); err != nil {
				t.Fatal(err)
			}
			awaited := func() []string {
				return slices.DeleteFunc([]string{"lab/new", "lab/old", "lab/ready"}, func(id string) bool { return !run.progress.awaits(id) })
			}
			if got := awaited(); !slices.Equal(got, test.before) {
				t.Errorf("before its writes it waits for %v", got)
			}
			clear(run.progress.notAwaitedUntilWritten)
			if got := awaited(); !slices.Equal(got, test.written) {
				t.Errorf("after its writes it waits for %v", got)
			}
			if kept := mustReadFile(t, path); kept != test.keptAfterReading {
				t.Errorf("kept for the next run: %s", kept)
			}
		})
	}
}

// A value the release does not state, set while an earlier Addon settles, stays.
func TestAnAddonKeepsAValueSetDuringTheRun(t *testing.T) {
	s := newFakeSite(t)
	s.meanwhile = func() { s.setAddon("lab", "s1u-robot", "now", "spec", "values", "reboot") }
	_, environment, release := writeFiles(t)
	var out bytes.Buffer
	run := newRun(t, s, environment, environment.Desired(release, testClusters), &out)
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if values := mustRead(t, run.Site).Clusters["lab"].Addons["s1u-robot"].Values; values["reboot"] != "now" || values["image"] != newRobot {
		t.Errorf("the values: %v", values)
	}
}

// leaseLosingStation loses the run's lease while Station is asked whether it is ready.
type leaseLosingStation struct {
	*fakeSite
	lose func()
}

func (s leaseLosingStation) Ready(ctx context.Context, _ string) error {
	s.lose()
	return ctx.Err()
}

func TestARunThatLostItsLeaseSaysSo(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	ctx, stop := context.WithCancelCause(context.Background())
	var out bytes.Buffer
	run := newRun(t, s, environment, environment.Desired(release, testClusters), &out)
	run.Timeout = time.Minute
	run.Site.Station = leaseLosingStation{s, func() { stop(fmt.Errorf("%w: %q", errSiteLeaseReplaced, "someone else")) }}
	if err := run.Apply(ctx); err == nil || !strings.Contains(out.String(), `STOPPED at station-api: site release lease was taken by another holder: "someone else"`) {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// A Pod a Job makes meanwhile (a CronJob's: datatools-postgres-backup-hourly) is not one a stage made.
func TestAJobsPodIsNoneOfAStages(t *testing.T) {
	s := newFakeSite(t)
	s.cronJob = "datatools-postgres-backup-hourly"
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

func TestApplyStopsWhenAStageReplacesPodsItDoesNotOwn(t *testing.T) {
	s := newFakeSite(t)
	s.alsoRecreate = "s1u-robot"
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	err := newRun(t, s, environment, desired, &out).Apply(context.Background())
	var stopped *StageError
	if !errors.As(err, &stopped) || stopped.Stage != "cluster-agents" || !strings.Contains(stopped.Reading, "lab rlark-system/s1u-robot") {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// A stage is stopped by a Pod that took another's place, not by one that is only new.
func TestOnlyAReplacedPodStopsAStage(t *testing.T) {
	pod := func(uid, kind, owner string, deleting bool) *corev1.Pod {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant", Name: uid, UID: types.UID(uid), OwnerReferences: []metav1.OwnerReference{{Kind: kind, Name: owner}}}}
		if deleting {
			pod.DeletionTimestamp, pod.Finalizers = &metav1.Time{Time: time.Now()}, []string{"test/held"}
		}
		return pod
	}
	for name, c := range map[string]struct {
		before, after []runtime.Object
		stopped       bool
	}{
		"a Run submitted meanwhile":        {nil, []runtime.Object{pod("new", "StatefulSet", "run", false)}, false},
		"a DaemonSet's Pod on a new node":  {[]runtime.Object{pod("old", "DaemonSet", "driver", false)}, []runtime.Object{pod("old", "DaemonSet", "driver", false), pod("new", "DaemonSet", "driver", false)}, false},
		"a running Run's Pod remade":       {[]runtime.Object{pod("old", "StatefulSet", "run", false)}, []runtime.Object{pod("new", "StatefulSet", "run", false)}, true},
		"the old Pod still being deleted":  {[]runtime.Object{pod("old", "DaemonSet", "driver", false)}, []runtime.Object{pod("old", "DaemonSet", "driver", true), pod("new", "DaemonSet", "driver", false)}, true},
		"a Deployment rolled, old Pod yet": {[]runtime.Object{pod("old", "ReplicaSet", "run-5d8f", false)}, []runtime.Object{pod("old", "ReplicaSet", "run-5d8f", false), pod("new", "ReplicaSet", "run-7c9b", false)}, true},
	} {
		before, err := (&Site{Members: map[string]kubernetes.Interface{"lab": fake.NewClientset(c.before...)}}).Pods(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		run := &Run{Site: &Site{Members: map[string]kubernetes.Interface{"lab": fake.NewClientset(c.after...)}}, log: logTo{out: &out}}
		err = run.checkRecreated(t.Context(), Stage{Name: "server"}, State{}, before, time.Now())
		if (err != nil) != c.stopped || !strings.Contains(out.String(), "Pods made anew: lab tenant/") {
			t.Errorf("%s: %v\n%s", name, err, out.String())
		}
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	run.DryRun = true
	if err := run.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.writes) != 0 || len(s.management.Actions()) == 0 && false {
		t.Errorf("a dry run wrote %v", s.writes)
	}
	for _, line := range []string{
		"cluster-agents   lab agent: registry.rlark.internal:5443/rlark/agent@sha256:111111111111 -> registry.rlark.internal:5443/rlark/agent@sha256:222222222222",
		"addons           lab/s1u-robot version: v1.1.0 -> v1.3.9",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the plan lacks %q:\n%s", line, out.String())
		}
	}
	if entries, _ := os.ReadDir(environment.State); len(entries) != 0 {
		t.Errorf("a dry run left records")
	}
}

func TestOneRunAtATime(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Namespace: leaseNamespace, Name: leaseName}, Spec: coordinationv1.LeaseSpec{
		HolderIdentity: ptr.To("someone else"), RenewTime: ptr.To(metav1.NowMicro()), LeaseDurationSeconds: ptr.To(int32(leaseSeconds))}}
	if _, err := s.mcore.CoordinationV1().Leases(leaseNamespace).Create(context.Background(), lease, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err == nil || !strings.Contains(err.Error(), `held by "someone else"`) {
		t.Errorf("%v", err)
	}
	if len(s.writes) != 0 {
		t.Errorf("wrote while another held the site: %v", s.writes)
	}
}

func TestMemberLeaseConflictStopsBeforeReleaseWrites(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	ctx := t.Context()
	office := s.members["office"].CoordinationV1().Leases("rlark-system")
	lease, err := office.Get(ctx, "rlark-agent-upgrade", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lease.Spec.HolderIdentity = ptr.To("upgrade-job/office")
	lease.Spec.RenewTime = ptr.To(metav1.NowMicro())
	lease.Spec.LeaseDurationSeconds = ptr.To(int32(300))
	if _, err := office.Update(ctx, lease, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(ctx); err == nil || !strings.Contains(err.Error(), "upgrade-job/office") {
		t.Fatalf("did not refuse the conflicting release: %v", err)
	}
	if len(s.writes) != 0 {
		t.Fatalf("wrote before holding all targets: %v", s.writes)
	}
	lab, err := s.members["lab"].CoordinationV1().Leases("rlark-system").Get(ctx, "rlark-agent-upgrade", metav1.GetOptions{})
	if err != nil || lab.Spec.HolderIdentity != nil {
		t.Fatalf("partial acquisition was not cleared: %v, %v", lab, err)
	}
}

// The releases and environments in the repository are what the command reads.
func TestShippedReleases(t *testing.T) {
	releases, _ := filepath.Glob("../../../../astribot/release/releases/*.yaml")
	environments, _ := filepath.Glob("../../../../astribot/release/environments/*.yaml")
	if len(releases) < 1 || len(environments) < 1 {
		t.Fatalf("releases %v, environments %v", releases, environments)
	}
	for _, path := range environments {
		if _, _, err := LoadEnvironment(path); err != nil {
			t.Error(err)
		}
	}
	// What the tree pins renders over every release.
	var pinned Pinned
	if err := readYAML("../../../../"+pinnedFile, &pinned); err != nil {
		t.Fatal(err)
	}
	for _, releasePath := range releases {
		release, err := LoadRelease(releasePath)
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(release.Images, pinned.Images)
		for name, addon := range pinned.Addons {
			if _, err := release.render(addon.Values); err != nil {
				t.Errorf("%s over %s: Addon %s: %v", pinnedFile, releasePath, name, err)
			}
		}
	}
}

// An Addon is written as the Gateway writes one: its Package published first, a required value missing refused at
// once (not asked again until the stage's time is up).
func TestAnAddonIsRefusedAsTheGatewayRefusesIt(t *testing.T) {
	s := newFakeSite(t)
	_, environment, _ := writeFiles(t)
	var out bytes.Buffer
	run := newRun(t, s, environment, State{}, &out)
	run.Timeout = time.Minute
	started := time.Now()
	err := run.retryWrite(context.Background(), func() error {
		return run.Site.PutAddon(context.Background(), "lab", "s1u-robot", AddonState{Version: "v1.3.9", Values: map[string]string{"image": newRobot}}, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.mcore.CoreV1().ConfigMaps("lab").Get(context.Background(), addons.PackageName("s1u-robot", "v1.3.9"), metav1.GetOptions{}); err != nil {
		t.Errorf("the Package was not published: %v", err)
	}
	builtIn, _ := addons.Catalog.Get("s1u-robot")
	err = run.retryWrite(context.Background(), func() error {
		return run.Site.PutAddon(context.Background(), "lab", "s1u-robot", AddonState{Version: builtIn.Meta().Version}, false)
	})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "required parameters are missing") || time.Since(started) > 10*time.Second {
		t.Errorf("%v after %s", err, time.Since(started))
	}
}

// The cluster agent is the Deployment of rlark-system that runs the agent with --mode=cluster, whatever its name,
// labels and container: rlark-cluster-agent (container agent) in one, rlark-agent (container rlark-agent) in another.
func TestTheClusterAgentIsFoundByWhatItRuns(t *testing.T) {
	member := fake.NewClientset(
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: "something-else"}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "x", Args: []string{"--mode=node"}}}}}}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: "rlark-cluster-agent"}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sidecar"}, {Name: "agent", Args: []string{"--mode=cluster"}}}}}}},
	)
	agent, at, err := clusterupgrade.ClusterAgent(context.Background(), member.AppsV1().Deployments(agentNamespace))
	if err != nil || agent.Name != "rlark-cluster-agent" || at != 1 {
		t.Errorf("%v %d %v", agent, at, err)
	}
	if _, _, err := clusterupgrade.ClusterAgent(context.Background(), fake.NewClientset().AppsV1().Deployments(agentNamespace)); err == nil || !strings.Contains(err.Error(), "0 Deployments") {
		t.Errorf("no agent: %v", err)
	}
	for want, args := range map[string][]string{"cluster": {"/agent", "--mode", "cluster"}, "": {"--mode"}, "node": {"--mode", "node"}} {
		if mode := clusterupgrade.Argument(args, "--mode"); mode != want {
			t.Errorf("the mode of %v is read as %q", args, mode)
		}
	}
}

// The host's gateway program runs the release's station-wireguard, by name, unless the environment states the
// cluster's own: what the cluster runs is then no change, and what the tree makes of the DaemonSet keeps it.
func TestAGatewayProgramOfTheClustersOwn(t *testing.T) {
	s := newFakeSite(t)
	member := s.members["lab"]
	daemonSets := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}
	object, _ := member.Tracker().Get(daemonSets, stationNamespace, "station-agent-host")
	host := object.(*appsv1.DaemonSet)
	host.Spec.Template.Spec.Containers = append(host.Spec.Template.Spec.Containers, corev1.Container{Name: "gateway-program"})
	_, environment, release := writeFiles(t)
	gatewayChanged := func(change Change) bool { return change.What == "lab gateway-program" }
	// The same digest by a registry's address is a change too: a
	// node pulls the name, and the address is no registry of the site's.
	for _, image := range []string{wg + "-older", strings.Replace(wg, "registry.rlark.internal:5443", "10.11.14.128:5443", 1)} {
		host.Spec.Template.Spec.Containers[len(host.Spec.Template.Spec.Containers)-1].Image = image
		_ = member.Tracker().Update(daemonSets, host, stationNamespace)
		environment.Station.GatewayPrograms = nil
		if changes := stationImageChanges(mustRead(t, s.site(environment)), environment.Desired(release, testClusters)); !slices.ContainsFunc(changes, gatewayChanged) {
			t.Errorf("%s in place of the release's: %v", image, changes)
		}
		environment.Station.GatewayPrograms = map[string]string{"lab": image}
		run := newRun(t, s, environment, environment.Desired(release, testClusters), &bytes.Buffer{})
		if changes := stationImageChanges(mustRead(t, s.site(environment)), run.Desired); slices.ContainsFunc(changes, gatewayChanged) {
			t.Errorf("%s as the environment states: %v", image, changes)
		}
		_, made, err := run.stationDaemonSet(context.Background(), "lab", "station-agent-host")
		if err != nil || !slices.ContainsFunc(made.Spec.Template.Spec.Containers, func(container corev1.Container) bool {
			return container.Name == "gateway-program" && container.Image == image
		}) {
			t.Errorf("the tree's DaemonSet does not run %s: %v", image, err)
		}
	}
}

// One image of the control plane by another name (the live control plane's machine pulls from its own registry) is no
// change; a change writes the name the machine pulls by, and is pulled first.
func TestImagesAreTheirDigests(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	environment.ControlPlane.Images = map[string]string{"registry.rlark.internal:5443/rlark/agent": "localhost:5555/rlark"}
	desired := environment.Desired(release, testClusters)
	_, digest, _ := strings.Cut(newRLark, "@")
	if desired.ControlPlane["rlark-server"] != "localhost:5555/rlark@"+digest || desired.ControlPlane["rlark-ui"] != newUI {
		t.Errorf("the control plane's names: %v", desired.ControlPlane)
	}
	current := mustRead(t, s.site(environment))
	current.ControlPlane["rlark-gateway"] = "10.254.240.1:5443/rlark/agent@" + digest
	var changes []Change
	if changedService("gateway", "rlark-gateway", current, desired, &changes); len(changes) != 0 {
		t.Errorf("the same digest by another name: %v", changes)
	}
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	run.Desired.ControlPlane["rlark-ui"] = "localhost:5555/rlark-ui@sha256:" + strings.Repeat("e", 52) + "missing00000"
	err := run.Apply(context.Background())
	var stopped *StageError
	if !errors.As(err, &stopped) || stopped.Stage != "prewarm" || !strings.Contains(stopped.Reading, "rlark-ui") || len(s.writes) != 0 {
		t.Errorf("an image the machine cannot pull: %v, wrote %v", err, s.writes)
	}
}

func TestNodesOutOfServiceHoldNoRolloutUp(t *testing.T) {
	ready := []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	member := fake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "serving"}, Status: corev1.NodeStatus{Conditions: ready}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cordoned"}, Spec: corev1.NodeSpec{Unschedulable: true}, Status: corev1.NodeStatus{Conditions: ready}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "down"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown}}}},
		// The Pod left on the node that is down is one the DaemonSet no longer takes.
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: nodeAgentDaemon}, Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": nodeAgentDaemon}}},
			Status: appsv1.DaemonSetStatus{NumberMisscheduled: 1}},
	)
	pod := func(node, image string, ready corev1.ConditionStatus) {
		if _, err := member.CoreV1().Pods(agentNamespace).Create(context.Background(), &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: "agent-" + node, Labels: map[string]string{"app": nodeAgentDaemon}},
			Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "agent", Image: image}}},
			Status:     corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
		}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	pod("serving", newRLark, corev1.ConditionTrue)
	pod("cordoned", newRLark, corev1.ConditionFalse) // ContainerCreating on a node whose network is broken
	pod("down", oldRLark, corev1.ConditionTrue)
	ofTheRelease := func(container corev1.Container) bool { return container.Image == newRLark }
	reading, err := daemonSetSettled(context.Background(), member, agentNamespace, nodeAgentDaemon, ofTheRelease)
	if err != nil || reading != "" {
		t.Fatalf("%q %v", reading, err)
	}
	// A third node of the DaemonSet, whose Pod was deleted and is not made again yet.
	daemonSets := member.AppsV1().DaemonSets(agentNamespace)
	daemonSet, _ := daemonSets.Get(context.Background(), nodeAgentDaemon, metav1.GetOptions{})
	for desired, want := range map[int32]string{2: "", 3: "rlark-system/rlark-agent-node: 1 nodes have no Pod yet"} {
		daemonSet.Status.DesiredNumberScheduled = desired
		if _, err := daemonSets.UpdateStatus(context.Background(), daemonSet, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if reading, err := daemonSetSettled(context.Background(), member, agentNamespace, nodeAgentDaemon, ofTheRelease); err != nil || reading != want {
			t.Fatalf("%d nodes desired: %q %v", desired, reading, err)
		}
	}
	// Pods the scheduler found no room for, made for the node in service and for the cordoned one.
	for _, node := range []string{"serving", "cordoned"} {
		if _, err := member.CoreV1().Pods(agentNamespace).Create(context.Background(), &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespace, Name: "unplaced-" + node, Labels: map[string]string{"app": nodeAgentDaemon}},
			Spec: corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{node}}}}}}}}},
		}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if reading, err := daemonSetSettled(context.Background(), member, agentNamespace, nodeAgentDaemon, ofTheRelease); err != nil || !strings.HasSuffix(reading, "ready on serving (not placed)") {
		t.Fatalf("a Pod not placed: %q %v", reading, err)
	}

	s := newFakeSite(t)
	s.create(s.members["lab"], &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "lab-2"}, Spec: corev1.NodeSpec{Unschedulable: true}, Status: corev1.NodeStatus{Conditions: ready}})
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	run.DryRun = true
	if err := run.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "lab/lab-2 is cordoned: left out of the read-back") {
		t.Errorf("the cordoned node is not named:\n%s", out.String())
	}
}

func TestEveryMemberClusterGetsTheTreesMemberDefinitions(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	role := object("rbac.authorization.k8s.io/v1", "ClusterRole", "", "station-node-operator", map[string]any{
		"rules": []any{map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{"list", "delete"}}}})
	reset := object("rbac.authorization.k8s.io/v1", "Role", "rlark-system", "station-node-reset", map[string]any{
		"rules": []any{map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{"get", "create"}}}})
	stationAgents, err := os.ReadFile("../../../../astribot/station/deploy/station-agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tree := &Tree{Commit: "1111111111111111111111111111111111111111", MemberDefinitions: []*unstructured.Unstructured{role, reset}, Files: map[string]string{"station-agent.yaml": string(stationAgents)}}
	// The office cluster holds the ClusterRole as it was put there before: without delete.
	old := role.DeepCopy()
	_ = unstructured.SetNestedSlice(old.Object, []any{map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{"list"}}}, "rules")
	if _, err := declared.Client(s.memberDefinitions["office"], old).Create(context.Background(), old, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	dry := newRun(t, s, environment, desired, &out)
	dry.Tree, dry.DryRun = tree, true
	if err := dry.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"crds-rbac        lab ClusterRole /station-node-operator", "crds-rbac        lab Role rlark-system/station-node-reset",
		"crds-rbac        office ClusterRole /station-node-operator: differs at rules[0].verbs", "crds-rbac        office Role rlark-system/station-node-reset"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the plan lacks %q:\n%s", line, out.String())
		}
	}
	if len(s.writes) != 0 {
		t.Fatalf("a dry run wrote %v", s.writes)
	}

	run := newRun(t, s, environment, desired, &out)
	run.Tree = tree
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, write := range []string{"lab definition clusterroles station-node-operator", "lab definition roles station-node-reset",
		"office definition clusterroles station-node-operator", "office definition roles station-node-reset"} {
		if !slices.Contains(s.writes, write) {
			t.Errorf("no write %q in %v", write, s.writes)
		}
	}
	current, err := run.Site.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changes, err := run.changes(context.Background(), "crds-rbac", current); err != nil || len(changes) != 0 {
		t.Errorf("after the run: %v %v", changes, err)
	}

	// A second run writes nothing; going back leaves the definitions.
	s.writes = nil
	again := newRun(t, s, environment, desired, &out)
	again.Tree = tree
	if err := again.Apply(context.Background()); err != nil || slices.ContainsFunc(s.writes, func(write string) bool { return strings.Contains(write, " definition ") }) {
		t.Errorf("a second run: %v %v", err, s.writes)
	}
	records, _ := filepath.Glob(filepath.Join(environment.State, "*-before.json"))
	slices.Sort(records)
	data, _ := os.ReadFile(records[0])
	var before State
	if err := json.Unmarshal(data, &before); err != nil {
		t.Fatal(err)
	}
	back := newRun(t, s, environment, before, &out)
	back.Back, back.Tree = true, nil
	for _, member := range s.memberDefinitions {
		member.ClearActions()
	}
	if err := back.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for cluster, member := range s.memberDefinitions {
		if len(member.Actions()) != 0 {
			t.Errorf("going back touched %s: %v", cluster, member.Actions())
		}
	}
}

// A rule that no longer names its resources grants more: the plane's narrower one is a difference.
func TestAWidenedRuleIsAChange(t *testing.T) {
	s := newFakeSite(t)
	rule := func(fields map[string]any) *unstructured.Unstructured {
		maps.Copy(fields, map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "verbs": []any{"get"}})
		return object("rbac.authorization.k8s.io/v1", "Role", "rlark-system", "station-node-reset", map[string]any{"rules": []any{fields}})
	}
	plane := s.memberDefinitions["office"]
	narrower := rule(map[string]any{"resourceNames": []any{"one"}})
	if _, err := declared.Client(plane, narrower).Create(t.Context(), narrower, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	changes, err := definitionChanges(t.Context(), plane, []*unstructured.Unstructured{rule(map[string]any{})}, "office", "1111111")
	if err != nil || len(changes) != 1 || !strings.Contains(changes[0].From, "rules[0].resourceNames") {
		t.Errorf("%v %v", changes, err)
	}
}

// A run that is done records the release the site runs; a run back writes back the record there was.
func TestTheReleaseASiteRunsIsRecorded(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	desired.Record = map[string]string{"release": "candidate", "commit": "1111111111111111111111111111111111111111"}
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	current, err := s.mcore.CoreV1().ConfigMaps("rlark-system").Get(context.Background(), "rlark-release-current", metav1.GetOptions{})
	if err != nil || current.Data["release"] != "candidate" {
		t.Fatalf("%v %v\n%s", current, err, out.String())
	}
	before := regexp.MustCompile(`the state before is recorded in (\S+)`).FindStringSubmatch(out.String())[1]
	data, _ := os.ReadFile(before)
	var was State
	if err := json.Unmarshal(data, &was); err != nil || was.Record != nil {
		t.Fatalf("the state before: %v %v", was.Record, err)
	}

	// A second run, of another release with nothing else to change; then back to the record before it.
	s.mcore.ClearActions()
	desired.Record = map[string]string{"release": "next"}
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "the record rlark-system/rlark-release-current is release next") {
		t.Errorf("the record is not written when nothing else changes:\n%s", out.String())
	}
	back := environment.Desired(release, testClusters)
	back.Record = map[string]string{"release": "candidate", "commit": "1111111111111111111111111111111111111111"}
	run := newRun(t, s, environment, back, &out)
	run.Back = true
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if current, _ := s.mcore.CoreV1().ConfigMaps("rlark-system").Get(context.Background(), "rlark-release-current", metav1.GetOptions{}); current.Data["release"] != "candidate" {
		t.Errorf("going back left the record at %v", current.Data)
	}
	// A run without a tree states none: the record stays.
	back.Record = nil
	out.Reset()
	if err := newRun(t, s, environment, back, &out).Apply(context.Background()); err != nil || !strings.Contains(out.String(), "is left as it is: the run has no tree") {
		t.Errorf("%v\n%s", err, out.String())
	}
}

// The release's credential for a member cluster: its permissions written there, its token kept in the management
// plane as a kubeconfig at the address the SiteNetwork's names give the cluster's API (or as its administrator
// reaches it, where they give none); the release reaches every cluster of the management plane by it.
func TestTheReleaseReachesAMemberByItsCredential(t *testing.T) {
	s := newFakeSite(t)
	network, _ := s.management.Resource(stationidentity.SiteNetworkGVR).Namespace("station-system").Get(context.Background(), "default", metav1.GetOptions{})
	_ = unstructured.SetNestedSlice(network.Object, []any{map[string]any{"name": "cp.lab.rlark.internal", "address": "10.254.240.5"}}, "spec", "names")
	if _, err := s.management.Resource(stationidentity.SiteNetworkGVR).Namespace("station-system").Update(context.Background(), network, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	server, serverName, err := ReachedAs(context.Background(), s.management, &rest.Config{Host: "https://cp.lab.rlark.internal:6443"})
	if err != nil || server != "https://10.254.240.5:6443" || serverName != "cp.lab.rlark.internal" {
		t.Fatalf("%s %s %v", server, serverName, err)
	}
	// A cluster whose API the site does not name: as its administrator reaches it.
	if server, serverName, err := ReachedAs(context.Background(), s.management, &rest.Config{Host: "https://10.11.14.128:6443", TLSClientConfig: rest.TLSClientConfig{ServerName: "office"}}); err != nil || server != "https://10.11.14.128:6443" || serverName != "office" {
		t.Errorf("%s %s %v", server, serverName, err)
	}

	rbac, err := os.ReadFile("../../../../" + releaseMemberRBAC)
	if err != nil {
		t.Fatal(err)
	}
	// The token the cluster fills in for the ServiceAccount.
	s.create(s.members["lab"], &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "rlark-system", Name: "rlark-release-token"},
		Data: map[string][]byte{"token": []byte("the-token"), "ca.crt": []byte("the-ca")}})
	lab := ReachedMember{Cluster: "lab", Client: s.members["lab"], Definitions: s.memberDefinitions["lab"], Server: server, ServerName: serverName}
	if err := IssueMemberCredential(context.Background(), s.mcore, lab, rbac); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.writes, "lab definition clusterroles rlark-release") || !slices.Contains(s.writes, "lab definition secrets rlark-release-token") {
		t.Errorf("the permissions are not written: %v", s.writes)
	}
	secret, err := s.mcore.CoreV1().Secrets(CredentialNamespace).Get(context.Background(), "release-lab", metav1.GetOptions{})
	if err != nil || secret.Labels[ClusterLabel] != "lab" {
		t.Fatalf("%v %v", secret, err)
	}
	config, err := clientcmd.Load(secret.Data["kubeconfig"])
	if err != nil {
		t.Fatal(err)
	}
	if api := config.Clusters["lab"]; api.Server != server || api.TLSServerName != "cp.lab.rlark.internal" || string(api.CertificateAuthorityData) != "the-ca" || config.AuthInfos["rlark-release"].Token != "the-token" {
		t.Errorf("the credential: %+v %+v", api, config.AuthInfos)
	}
	// Issued again (a token replaced): the same Secret, updated.
	if err := IssueMemberCredential(context.Background(), s.mcore, lab, rbac); err != nil {
		t.Fatal(err)
	}

	if _, _, err := MemberConfigs(context.Background(), s.management, s.mcore); err == nil || !strings.Contains(err.Error(), "cluster office has no credential of the release") {
		t.Errorf("a cluster without its credential: %v", err)
	}
	reachedOffice := ReachedMember{Cluster: "office", Client: s.members["lab"], Definitions: s.memberDefinitions["lab"], Server: "https://10.11.14.128:6443"}
	if err := IssueMemberCredential(context.Background(), s.mcore, reachedOffice, rbac); err != nil {
		t.Fatal(err)
	}
	configs, _, err := MemberConfigs(context.Background(), s.management, s.mcore)
	if err != nil || len(configs) != 2 || configs["lab"].Host != server || configs["lab"].ServerName != "cp.lab.rlark.internal" || configs["lab"].BearerToken != "the-token" {
		t.Errorf("%+v %v", configs, err)
	}

	// Offline (its heartbeat lost) is reached like any other; only a delisted cluster is left out, and named.
	office, _ := s.management.Resource(objects.ClusterGVR).Get(context.Background(), "office", metav1.GetOptions{})
	_ = unstructured.SetNestedField(office.Object, "Offline", "status", "phase")
	if office, err = s.management.Resource(objects.ClusterGVR).Update(context.Background(), office, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if configs, delisted, err := MemberConfigs(context.Background(), s.management, s.mcore); err != nil || len(configs) != 2 || delisted != nil {
		t.Errorf("with office Offline: %+v %v %v", configs, delisted, err)
	}
	_ = unstructured.SetNestedField(office.Object, true, "spec", "delisted")
	if _, err := s.management.Resource(objects.ClusterGVR).Update(context.Background(), office, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if configs, delisted, err := MemberConfigs(context.Background(), s.management, s.mcore); err != nil || len(configs) != 1 || configs["lab"] == nil || !slices.Equal(delisted, []string{"office"}) {
		t.Errorf("with office delisted: %+v %v %v", configs, delisted, err)
	}
}

// Every Station DaemonSet pulls with the cluster's account of the site's registry and no other (the
// office's station-agent had none, and a node that joined could not pull its image; station-agent-network
// named the temporary station-registry besides); a cluster that states its own takes it.
func TestStationDaemonSetsPullWithTheClustersAccount(t *testing.T) {
	s := newFakeSite(t)
	daemonSets := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}
	object, _ := s.members["lab"].Tracker().Get(daemonSets, stationNamespace, "station-agent-host")
	host := object.(*appsv1.DaemonSet)
	host.Spec.Template.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "station-registry"}, {Name: "ir-0123456789abcdef"}}
	_ = s.members["lab"].Tracker().Update(daemonSets, host, stationNamespace)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	var out bytes.Buffer
	dry := newRun(t, s, environment, desired, &out)
	dry.DryRun = true
	if err := dry.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"station-agents   lab Station DaemonSets' pull secret:  | station-registry,ir-0123456789abcdef -> ir-0123456789abcdef",
		"station-agents   office Station DaemonSets' pull secret: (none) -> ir-0123456789abcdef"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the plan lacks %q:\n%s", line, out.String())
		}
	}
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, cluster := range []string{"lab", "office"} {
		want := "ir-0123456789abcdef"
		for _, name := range StationDaemonSets {
			object, err := s.members[cluster].Tracker().Get(daemonSets, stationNamespace, name)
			if err != nil {
				continue
			}
			if pulls := object.(*appsv1.DaemonSet).Spec.Template.Spec.ImagePullSecrets; !slices.Equal(pulls, []corev1.LocalObjectReference{{Name: want}}) {
				t.Errorf("%s %s pulls with %v", cluster, name, pulls)
			}
		}
	}
}

// The control plane's compose file and values are the tree's and the environment's: written once, before the first
// service the run starts anew, and each service is started anew where its definition changed though its image did
// not. Going back writes the ones the machine had.
func TestTheControlPlaneRunsTheTreesComposeFile(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	environment.ControlPlane.Variables = map[string]string{"R": "/var/lib/rlark", "STATION_API_ADDRESS": "https://10.254.240.1:18443", "GATEWAY_TOKEN_TTL": "168h"}
	environment.Station.BootstrapURL, environment.Station.BootstrapDir, environment.AddonCatalog = "https://192.168.60.173:18443", "/var/lib/rlark/station-bootstrap", "/var/lib/rlark/addons"
	release.Images["installer-"+environment.Name] = newInstaller
	desired := environment.Desired(release, testClusters)
	// The release's images are the ones running: only the definitions change.
	desired.ControlPlane = maps.Clone(s.plane)
	desired.ControlPlane["astribot-iam"] = oldRLark
	desired.Compose = environment.Compose(Tree{Compose: "services: {gateway: {}}\n"}, release)
	if want := map[string]string{"R": "/var/lib/rlark", "STATION_API_ADDRESS": "https://10.254.240.1:18443", "GATEWAY_TOKEN_TTL": "168h",
		"STATION_API_BOOTSTRAP_URL": "https://192.168.60.173:18443", "STATION_BOOTSTRAP_DIR": "/var/lib/rlark/station-bootstrap",
		installerVariable: newInstaller, "ADDONS": "/var/lib/rlark/addons"}; !maps.Equal(desired.Compose.Variables, want) {
		t.Fatalf("the compose values: %v", desired.Compose.Variables)
	}
	machine := s.compose
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	current, _ := run.Site.Read(context.Background())
	plan, err := run.Plan(context.Background(), current)
	if err != nil {
		t.Fatal(err)
	}
	var planned []string
	for _, change := range plan {
		if slices.Contains([]string{"gateway", "station-api", "controller", "server", "console"}, change.Stage) {
			planned = append(planned, change.Stage+" "+change.What)
		}
	}
	if want := []string{"gateway control plane compose file", "gateway control plane ADDONS", "gateway control plane GATEWAY_TOKEN_TTL",
		"gateway control plane STATION_API_ADDRESS", "gateway control plane STATION_API_BOOTSTRAP_URL", "gateway control plane STATION_BOOTSTRAP_DIR",
		"gateway control plane STATION_INSTALLER", "gateway rlark-gateway definition", "station-api station-api definition", "controller station-controller definition",
		"server rlark-server definition", "server rlark-controller-manager definition", "console astribot-iam", "console rlark-ui definition"}; !slices.Equal(planned, want) {
		t.Errorf("the plan: %v", planned)
	}
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	var plane []string
	for _, write := range s.writes {
		if strings.HasPrefix(write, "compose") {
			plane = append(plane, strings.Fields(write)[1])
		}
	}
	if want := []string{"files", "rlark-gateway", stationAPI, stationController, "rlark-server", "rlark-controller-manager", "astribot-iam", "rlark-ui"}; !slices.Equal(plane, want) {
		t.Errorf("the control plane's writes: %v", plane)
	}
	if s.compose.File != desired.Compose.File || !maps.Equal(s.compose.Variables, desired.Compose.Variables) {
		t.Errorf("the machine's compose: %+v", s.compose)
	}

	records, _ := filepath.Glob(filepath.Join(environment.State, "*-before.json"))
	data, _ := os.ReadFile(records[0])
	var before State
	if err := json.Unmarshal(data, &before); err != nil {
		t.Fatal(err)
	}
	back := newRun(t, s, environment, before, &out)
	back.Back, back.Tree = true, nil
	s.writes = nil
	if err := back.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// Going back the console is the first service started anew: the machine's files are written before it.
	files := slices.Index(s.writes, "compose files")
	iam := slices.IndexFunc(s.writes, func(write string) bool { return strings.HasPrefix(write, "compose astribot-iam") })
	console := slices.IndexFunc(s.writes, func(write string) bool { return strings.HasPrefix(write, "compose rlark-ui") })
	if s.compose.File != machine.File || !maps.Equal(s.compose.Variables, machine.Variables) || files < 0 || files > iam || iam > console {
		t.Errorf("back: the machine's compose %+v, writes %v", s.compose, s.writes)
	}
}

func TestDockersOwnErrorIsReported(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte("#!/bin/sh\necho 'permission denied on the daemon socket' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := (Compose{}).Configs(t.Context()); err == nil || !strings.Contains(err.Error(), "permission denied on the daemon socket") {
		t.Errorf("%v", err)
	}
}

// A service that is stopped or has no container still has an image, which the state before a run records, and no
// running definition, so that a run starts it.
func TestComposeReadsTheImageOfAServiceThatDoesNotRun(t *testing.T) {
	directory := t.TempDir()
	script := `#!/bin/sh
case "$3 $4" in
  *State.Running*rlark-gateway) echo 'false hash' ;;
  *State.Running*rlark-ui) echo 'true hash' ;;
  *rlark-gateway) echo stopped-image ;;
  *rlark-ui) echo running-image ;;
  *) echo 'Error: No such object' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	compose := Compose{Env: filepath.Join(directory, "env")}
	if err := os.WriteFile(compose.Env, []byte("RLARK_GATEWAY_IMAGE=next-image\nRLARK_SERVER_IMAGE=env-image\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	images, err := compose.Images(t.Context())
	if want := map[string]string{"rlark-gateway": "stopped-image", "rlark-ui": "running-image", "rlark-server": "env-image"}; err != nil || !maps.Equal(images, want) {
		t.Errorf("images %v, %v", images, err)
	}
	configs, err := compose.Configs(t.Context())
	if want := map[string]string{"rlark-ui": "hash"}; err != nil || !maps.Equal(configs, want) {
		t.Errorf("configs %v, %v", configs, err)
	}
}

func TestComposeSetRemovesOnlyOwnedOrphans(t *testing.T) {
	directory := t.TempDir()
	composeFile := filepath.Join(directory, "compose.yaml")
	envFile := filepath.Join(directory, "env")
	if err := os.WriteFile(composeFile, []byte("services:\n  rlark-ui: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("ASTRIBOT_IAM_IMAGE=iam\nR=/tmp/rlark\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	docker := filepath.Join(directory, "docker")
	logFile := filepath.Join(directory, "docker.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
case "$1" in
  compose) printf 'rlark-ui\n' ;;
  inspect) printf '%s astribot-iam\n' "$FAKE_DOCKER_PROJECT" ;;
  rm) exit 0 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(docker, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", logFile)
	compose := Compose{Project: "rlark", File: composeFile, Env: envFile}

	t.Setenv("FAKE_DOCKER_PROJECT", "rlark")
	if err := compose.Set(context.Background(), "astribot-iam", "unused-image"); err != nil {
		t.Fatalf("remove owned orphan: %v", err)
	}
	log, err := os.ReadFile(logFile)
	if err != nil || !strings.Contains(string(log), "rm -f astribot-iam") {
		t.Fatalf("owned orphan was not removed, docker log %q, err %v", log, err)
	}
	if env, err := os.ReadFile(envFile); err != nil || string(env) != "R=/tmp/rlark\n" {
		t.Fatalf("the removed service's image is still in the env file: %q, %v", env, err)
	}

	if err := os.WriteFile(logFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DOCKER_PROJECT", "another-project")
	if err := compose.Set(context.Background(), "astribot-iam", "unused-image"); err == nil || !strings.Contains(err.Error(), "refuse to remove container") {
		t.Fatalf("foreign container removal error = %v", err)
	}
	log, err = os.ReadFile(logFile)
	if err != nil || strings.Contains(string(log), "rm -f astribot-iam") {
		t.Fatalf("foreign container removal was attempted, docker log %q, err %v", log, err)
	}
}

// A service is started with its image in the env file, then the services that depend on it are restarted, and no other.
func TestComposeSetStartsTheServiceAndRestartsItsDependents(t *testing.T) {
	directory := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "${*##*--env-file "$FAKE_ENV" }" >> "$FAKE_DOCKER_LOG"
case "$*" in
  *"config --services") echo rlark-gateway ;;
  *"config --format json") echo '{"services":{"rlark-gateway":{},"rlark-ui":{"depends_on":{"rlark-gateway":{}}},"station-api":{}}}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	compose := Compose{Project: "rlark", File: filepath.Join(directory, "compose.yaml"), Env: filepath.Join(directory, "env")}
	logFile := filepath.Join(directory, "docker.log")
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", logFile)
	t.Setenv("FAKE_ENV", compose.Env)
	if err := os.WriteFile(compose.Env, []byte("R=/tmp/rlark\nRLARK_GATEWAY_IMAGE=old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := compose.Set(t.Context(), "rlark-gateway", "new"); err != nil {
		t.Fatal(err)
	}
	if env, want := mustReadFile(t, compose.Env), "R=/tmp/rlark\nRLARK_GATEWAY_IMAGE=new\n"; env != want {
		t.Errorf("the env file: %q", env)
	}
	want := "config --services\nup -d --quiet-pull --no-deps rlark-gateway\nconfig --format json\nrestart rlark-ui\n"
	if log := mustReadFile(t, logFile); log != want {
		t.Errorf("docker compose ran %q", log)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A Station DaemonSet a cluster has is made what the tree states (station-agent.yaml) by the stage that sets its
// images: one that kept what the tree dropped (the wireguard-config ConfigMap's volume, its mount and
// STATION_GATEWAY_CONFIG) loses it, the plan names each field, one that is as stated (what the API server fills in
// aside) is no change, and the stage waits for the Pods of the template before.
func TestStationDaemonSetsAreMadeWhatTheTreeStates(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	desired := environment.Desired(release, testClusters)
	ctx := context.Background()
	var out bytes.Buffer
	if err := newRun(t, s, environment, desired, &out).Apply(ctx); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	daemonSets := s.members["lab"].AppsV1().DaemonSets(stationNamespace)
	stated, _ := daemonSets.Get(ctx, "station-agent-network", metav1.GetOptions{})
	if stated.Spec.UpdateStrategy.Type != appsv1.OnDeleteDaemonSetStrategyType || stated.Annotations[rlark.RolloutAnnotation] != "{}" || stated.Spec.Template.Spec.Affinity == nil ||
		stated.Spec.Template.Spec.Containers[1].Image != wg || len(stated.Spec.Template.Spec.Volumes) != 7 {
		t.Fatalf("station-agent-network is not as the tree states it: %+v", stated)
	}
	plan := func() []string {
		run := newRun(t, s, environment, desired, &out)
		current, _ := run.Site.Read(ctx)
		changes, err := run.Plan(ctx, current)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, change := range changes {
			lines = append(lines, strings.Join(strings.Fields(change.String()), " "))
		}
		return lines
	}
	if lines := plan(); len(lines) > 0 {
		t.Fatalf("a site as the release states has changes: %v", lines)
	}

	kept := stated.DeepCopy()
	kept.Spec.Template.Spec.Volumes = append(kept.Spec.Template.Spec.Volumes, corev1.Volume{Name: "wireguard-config",
		VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "station-wireguard-config"}}}})
	wireguard := &kept.Spec.Template.Spec.Containers[1]
	wireguard.VolumeMounts = append(wireguard.VolumeMounts, corev1.VolumeMount{Name: "wireguard-config", MountPath: "/etc/station"})
	wireguard.Env = append(wireguard.Env, corev1.EnvVar{Name: "STATION_GATEWAY_CONFIG", Value: "/etc/station/config.json"})
	if _, err := daemonSets.Update(ctx, kept, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"station-agents lab DaemonSet station-agent-network spec.template.spec.containers[wireguard].env[STATION_GATEWAY_CONFIG]: {\"name\":\"STATION_GATEWAY_CONFIG\",\"value\":\"/etc/station/config.json\"} -> (none)",
		"station-agents lab DaemonSet station-agent-network spec.template.spec.containers[wireguard].volumeMounts[wireguard-config]: {\"mountPath\":\"/etc/station\",\"name\":\"wireguard-config\"} -> (none)",
		"station-agents lab DaemonSet station-agent-network spec.template.spec.volumes[wireguard-config]: {\"configMap\":{\"name\":\"station-wireguard-config\"},\"name\":\"wireguard-config\"} -> (none)",
	}
	if lines := plan(); !slices.Equal(lines, want) {
		t.Fatalf("the plan is\n%s", strings.Join(lines, "\n"))
	}
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(ctx); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if lines := plan(); len(lines) > 0 {
		t.Errorf("after the run: %v", lines)
	}
	if made, _ := daemonSets.Get(ctx, "station-agent-network", metav1.GetOptions{}); !equality.Semantic.DeepEqual(made.Spec, stated.Spec) {
		t.Errorf("station-agent-network is not as the tree states it again: %+v", made.Spec)
	}

	// The cluster agent has not come to replace the Pods of the template before: the stage is not done.
	if _, err := daemonSets.Update(ctx, kept, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	s.unrolled = "lab/station-agent-network"
	if err := newRun(t, s, environment, desired, &out).Apply(ctx); err == nil || !strings.Contains(err.Error(), "station-system/station-agent-network not yet replaced and ready on lab-1") {
		t.Errorf("a run whose Station agents were not replaced: %v", err)
	}
}

func TestSiteLeaseRenewalRetriesUntilOwnershipChanges(t *testing.T) {
	var attempts int
	transient := errors.New("API temporarily unavailable")
	renew := func(context.Context) error {
		attempts++
		switch attempts {
		case 1:
			return transient
		case 2:
			return nil
		default:
			return errSiteLeaseReplaced
		}
	}
	renewal := clusterupgrade.LeaseRenewal{Duration: time.Second, RetryDelay: time.Millisecond, Renew: renew, Lost: siteLeaseLost}
	err := renewal.Keep(t.Context(), time.Now())
	if attempts != 3 || !errors.Is(err, errSiteLeaseReplaced) {
		t.Fatalf("renewal attempts: %d, error: %v", attempts, err)
	}
}
