package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageconfig"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
)

const (
	// acceleratorLabel marks a node with NVIDIA GPUs; the nvidia-gpu Addon selects it.
	acceleratorLabel = "rlark.io/accelerator"
	// gpuModelAnnotation is the GPU model an administrator may also set in the console's node management.
	gpuModelAnnotation = "rlark.io/gpu-model"
	// siteRegistrySecret is RLark's secret object the site registries pull from their upstream with.
	siteRegistrySecret = "site-registry"
)

// provisionAddon is one Addon of a new cluster: the newest version with the release's values, and the values that are
// the new site's own.
type provisionAddon struct {
	name  string
	sited map[string]string
}

// installProvisionAddon installs an Addon at the newest version, the catalog's or the release's, or brings an installed
// one to it, and waits until it is Ready. An installed one that is newer still keeps its own.
func (g *Service) installProvisionAddon(ctx context.Context, cluster string, release provisionRelease, addon provisionAddon) (string, error) {
	brought, found := release.Addons[addon.name]
	if !found {
		return "", fmt.Errorf("the release %s has no Addon %s", release.Name, addon.name)
	}
	values := map[string]string{}
	maps.Copy(values, brought.Values)
	maps.Copy(values, addon.sited)
	// The catalog moves on between releases: a fix of an Addon is in it before a release states it.
	version := brought.Version
	for _, offered := range addons.Catalog.List() {
		if offered.Name == addon.name && addons.VersionLess(version, offered.Version) {
			version = offered.Version
		}
	}
	meta, _, err := g.hooks.PublishAddonPackage(ctx, cluster, addon.name, version)
	if err != nil {
		return "", fmt.Errorf("publish %s %s: %w", addon.name, version, err)
	}
	if missing := addons.MissingRequired(meta, values); len(missing) > 0 {
		return "", fmt.Errorf("the release %s states no %s of Addon %s", release.Name, strings.Join(missing, ", "), addon.name)
	}
	client := g.kubeClient.RlinfV1alpha1().Addons(cluster)
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := client.Get(ctx, addon.name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = client.Create(ctx, &rlarkv1alpha1.Addon{
				ObjectMeta: metav1.ObjectMeta{Name: addon.name, Namespace: cluster},
				Spec:       rlarkv1alpha1.AddonSpec{AddonName: addon.name, Version: meta.Version, Values: values},
			}, metav1.CreateOptions{})
			return err
		}
		if err != nil {
			return err
		}
		if addons.VersionLess(meta.Version, current.Spec.Version) {
			meta.Version = current.Spec.Version
		}
		if current.Spec.Version == meta.Version && maps.Equal(current.Spec.Values, values) {
			return nil
		}
		current.Spec.Version, current.Spec.Values = meta.Version, values
		_, err = client.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
	if err != nil {
		return "", fmt.Errorf("install %s: %w", addon.name, err)
	}
	// An Addon that still moves on (its status says something new, as site-registry's first prewarm does, image by
	// image, over a slow site link) is waited for; one whose status stays the same for 10 min stops the stage.
	phase, message := "", ""
	var readErr error
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); time.Sleep(joinWaitStep) {
		var current *rlarkv1alpha1.Addon
		if current, readErr = client.Get(ctx, addon.name, metav1.GetOptions{}); readErr != nil {
			continue
		}
		if string(current.Status.Phase) != phase || current.Status.Message != message {
			deadline = time.Now().Add(10 * time.Minute)
		}
		phase, message = string(current.Status.Phase), current.Status.Message
		if current.Status.ObservedGeneration >= current.Generation && current.Status.Phase == rlarkv1alpha1.AddonPhaseReady {
			return fmt.Sprintf("%s %s Ready", addon.name, meta.Version), nil
		}
	}
	if readErr != nil {
		return "", fmt.Errorf("addon %s was last seen %s (%s) and has not been read since: %w", addon.name, phase, message, readErr)
	}
	return "", fmt.Errorf("addon %s has stayed %s for 10 min: %s", addon.name, phase, message)
}

func (r *provisionRun) addons(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	if err := r.g.checkProvisionCluster(ctx, p, types.UID(p.Annotations[provisionClusterReceipt])); err != nil {
		return "", err
	}
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	facts := p.Status.Facts
	var readback []string
	registry := []provisionAddon{
		// registry-trust's own images are the release's; the machine trusts the registry from its installer already.
		{name: "registry-trust", sited: map[string]string{"hosts": release.Registry, "caCert": facts.RegistryCA,
			"image": release.Images["registry-trust"], "kubectlImage": release.Images["registry-trust-kubectl"]}},
		{name: "csi-driver-rclone"},
	}
	if len(facts.GPUs) > 0 {
		if err := r.g.markGPUNode(ctx, p.Name, facts.NodeName, facts.GPUs); err != nil {
			return "", err
		}
		registry = append(registry, provisionAddon{name: "nvidia-gpu", sited: map[string]string{"nodeSelector": acceleratorLabel + "=nvidia"}})
	}
	for _, addon := range registry {
		done, err := r.g.installProvisionAddon(ctx, p.Name, release, addon)
		if err != nil {
			return strings.Join(readback, "; "), err
		}
		readback = append(readback, done)
	}
	if len(facts.GPUs) > 0 {
		got, err := r.g.nodeGPUs(ctx, p.Name, facts.NodeName, facts.GPUs)
		readback = append(readback, fmt.Sprintf("%s nvidia.com/gpu %d", facts.NodeName, got))
		if err != nil {
			return strings.Join(readback, "; "), err
		}
	}
	if facts.CacheVolume {
		done, err := r.siteCache(ctx, p, release)
		if err != nil {
			return strings.Join(readback, "; "), err
		}
		readback = append(readback, done)
	}
	// A storage goes to a cluster with its credential: to a machine RLark does not log in to, an administrator gives it.
	if p.Spec.Machine == nil {
		return strings.Join(append(readback, "no storage was given to the cluster: its machine joined by a code"), "; "), nil
	}
	storages, err := r.g.addClusterToSiteStorage(ctx, p.Name)
	if err != nil {
		return strings.Join(readback, "; "), err
	}
	readback = append(readback, storages)
	return strings.Join(readback, "; "), nil
}

// markGPUNode gives the node the label the nvidia-gpu Addon selects and the GPU model the console shows.
func (g *Service) markGPUNode(ctx context.Context, cluster, name string, gpus []rlarkv1alpha1.ClusterProvisionGPU) error {
	models := make([]string, 0, len(gpus))
	for _, gpu := range gpus {
		models = append(models, gpu.Model)
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"labels":      map[string]string{acceleratorLabel: "nvidia"},
		"annotations": map[string]string{gpuModelAnnotation: strings.Join(models, " / ")},
	}})
	if _, err := g.kubeClient.RlinfV1alpha1().Nodes(cluster).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("mark node %s with its GPUs (%s=nvidia): %w", name, acceleratorLabel, err)
	}
	return nil
}

// nodeGPUs waits until the node offers the GPUs the machine has.
func (g *Service) nodeGPUs(ctx context.Context, cluster, name string, gpus []rlarkv1alpha1.ClusterProvisionGPU) (int64, error) {
	var got, want int64
	for _, gpu := range gpus {
		want += int64(gpu.Count)
	}
	err := await(5*time.Minute, func() string {
		return fmt.Sprintf("node %s offers %d nvidia.com/gpu after 5 min; the machine has %d", name, got, want)
	}, func() (bool, error) {
		node, err := g.kubeClient.RlinfV1alpha1().Nodes(cluster).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if quantity, found := node.Status.Capacity["nvidia.com/gpu"]; found {
			got = quantity.Value()
		}
		return got == want, nil
	})
	return got, err
}

// siteCache makes the new site pull through a cache of its own on the first machine: the cache pulls from the
// origin registry through the tunnel once, and the site's registry name points to it once it is Ready.
func (r *provisionRun) siteCache(ctx context.Context, p *rlarkv1alpha1.ClusterProvision, release provisionRelease) (string, error) {
	facts := p.Status.Facts
	if err := r.g.hooks.DistributeJobSecret(ctx, siteRegistrySecret, p.Name); err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(release.Registry)
	if err != nil {
		return "", err
	}
	done, err := r.g.installProvisionAddon(ctx, p.Name, release, provisionAddon{name: "site-registry", sited: map[string]string{
		"role": "cache", "listen": net.JoinHostPort(facts.PrivateAddress, port),
		"nodeSelector": "kubernetes.io/hostname=" + facts.NodeName,
		"upstream":     "https://" + net.JoinHostPort(provisioning.OriginName, port), "caCert": facts.RegistryCA,
		"secret": siteRegistrySecret,
		// Each site's own (no release states them): a new site's first cache pulls them from the origin, not through itself.
		"image": release.Images["site-registry"], "relayImage": release.Images["site-registry-relay"],
		// The release's prewarm list is the robots' site's images; a new site pulls what its Jobs run on demand.
		"prewarm": "",
	}})
	if err != nil {
		return "", err
	}
	host, _, _ := net.SplitHostPort(release.Registry)
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, err := r.g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		for i := range network.Spec.Sites {
			if site := &network.Spec.Sites[i]; site.Name == p.Spec.Site {
				for j := range site.Names {
					if site.Names[j].Name == host {
						site.Names[j].Address = facts.PrivateAddress
					}
				}
			}
		}
		_, err = r.g.updateSiteNetwork(ctx, network)
		return err
	})
	if err != nil {
		return done, fmt.Errorf("point %s of site %s to its cache: %w", host, p.Spec.Site, err)
	}
	return fmt.Sprintf("%s; %s of site %s → %s", done, host, p.Spec.Site, facts.PrivateAddress), nil
}

// addClusterToSiteStorage gives the new cluster every S3 storage every other cluster has. A storage a cloud's
// clusters mount at an endpoint of their own network is mounted at the Gateway's own endpoint, which is reachable
// from anywhere.
func (g *Service) addClusterToSiteStorage(ctx context.Context, cluster string) (string, error) {
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	var others []string
	for _, c := range clusters.Items {
		if c.Name != cluster {
			others = append(others, c.Name)
		}
	}
	added, err := storageconfig.AddClusterToSiteClasses(ctx, g.rawClient, g.namespace, cluster, others)
	if err != nil {
		return "", err
	}
	if len(added) == 0 {
		return "no storage every cluster has", nil
	}
	return "storages " + strings.Join(added, ", "), nil
}

// checkJob is the Job that checks a new cluster on its node: it prints the node's GPUs, or its host name on a
// machine without; want is what its output must hold.
func checkJob(name, image string, facts rlarkv1alpha1.ClusterProvisionFacts) (*rlarkv1alpha1.Job, string) {
	// A Pod's hostname is its own name: the node it runs on comes from the downward API.
	run, want := "echo node=$NODE_NAME; sleep infinity", "node="+facts.NodeName
	container := corev1.Container{Name: "main", Image: image, ImagePullPolicy: corev1.PullIfNotPresent,
		Env: []corev1.EnvVar{{Name: "NODE_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"}}}}}
	if len(facts.GPUs) > 0 {
		run, want = "nvidia-smi -L; sleep infinity", "GPU 0: "
		container.Resources.Limits = corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("1")}
	}
	parameters, _ := json.Marshal(map[string]any{"run": map[string]string{"inline": run}})
	job := &rlarkv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: rlarkv1alpha1.JobSpec{
			// A tag value is at most 10 characters (the Gateway's Job API).
			Tags: []rlarkv1alpha1.JobTag{{Key: "purpose", Values: []string{"check"}}},
			Tasks: []rlarkv1alpha1.JobTaskTemplate{{Name: "check", TaskSpec: rlarkv1alpha1.TaskSpec{
				Role:      "Worker",
				Placement: rlarkv1alpha1.TaskPlacementSpec{NodeSelector: map[string]string{"kubernetes.io/hostname": facts.NodeName}},
				Runtime:   rlarkv1alpha1.TaskRuntimeSpec{Kind: "Kubernetes"},
				Workload: rlarkv1alpha1.TaskWorkloadSpec{
					Kind: "rlinf.io/ray", Version: "v1", Parameters: apiextensionsv1.JSON{Raw: parameters},
					// A replicated carrier states its parameters; without them the cluster's agent cannot decode the Task.
					Carrier:  rlarkv1alpha1.TaskWorkloadCarrier{Type: "rlinf.io/kubernetes-deployment", Version: "v1", Parameters: apiextensionsv1.JSON{Raw: []byte(`{"replicas":1}`)}},
					Template: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{container}}},
				},
			}}},
		},
	}
	return job, want
}

// accept runs a small Job on the new cluster's node and reads what it printed: the GPUs it was given, or the
// node it ran on. Its image is the release's cluster-check. The Job is deleted once its output is read.
func (r *provisionRun) accept(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	if err := r.g.checkProvisionCluster(ctx, p, types.UID(p.Annotations[provisionClusterReceipt])); err != nil {
		return "", err
	}
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	image := release.Images["cluster-check"]
	if image == "" {
		return "", fmt.Errorf("the release %s states no image cluster-check (a shell, and the C library NVIDIA's tools need) to check a new cluster with", release.Name)
	}
	facts := p.Status.Facts
	name := checkJobName(p.Name)
	jobs := r.g.kubeClient.RlinfV1alpha1().Jobs()
	if err := jobs.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return "", err
	}
	// Its finalizer holds an earlier check's Job until its Pods are gone.
	if err := await(5*time.Minute, func() string { return "the earlier check Job " + name + " is still being deleted after 5 min" }, func() (bool, error) {
		_, err := jobs.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	}); err != nil {
		return "", err
	}
	job, want := checkJob(name, image, facts)
	tenant.SetIdentity(job, tenant.DefaultID, p.Spec.RequestedBy)
	if _, err := jobs.Create(ctx, job, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("submit the check Job: %w", err)
	}
	defer func() { _ = jobs.Delete(context.WithoutCancel(ctx), name, metav1.DeleteOptions{}) }()
	output := ""
	err = await(10*time.Minute, func() string {
		if output == "" {
			job, err := jobs.Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return fmt.Sprintf("the check Job printed no %q in 10 min, and is not read: %s", want, err)
			}
			output = "the Job is " + string(job.Status.Phase)
			for _, task := range job.Status.Tasks {
				output += "; " + task.Name + " " + string(task.Phase) + " " + task.Message
			}
		}
		return fmt.Sprintf("the check Job printed no %q in 10 min: %s", want, strings.TrimSpace(output))
	}, func() (bool, error) {
		var err error
		if output, err = r.g.jobOutput(ctx, name); strings.Contains(output, want) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Job %s on %s printed %q; deleted", name, facts.NodeName, provisioning.LastLine(output, want)), nil
}

func checkJobName(cluster string) string { return "check-" + provisionAgentID(cluster) }

// jobOutput is what the Pods of a Job have printed so far, and why some of it could not be read.
func (g *Service) jobOutput(ctx context.Context, job string) (string, error) {
	tasks, err := g.kubeClient.RlinfV1alpha1().Tasks(metav1.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: "rlinf.io/job=" + job})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	var unread []error
	for _, task := range tasks.Items {
		pods, err := g.kubeClient.RlinfV1alpha1().Pods(task.Namespace).List(ctx, metav1.ListOptions{LabelSelector: rlarkv1alpha1.PodLabelTaskName + "=" + task.Name})
		if err != nil {
			unread = append(unread, err)
			continue
		}
		for _, pod := range pods.Items {
			logs, err := g.hooks.FetchPodLogs(ctx, provisionAgentID(task.Namespace), pod.Spec.PodNamespace, pod.Spec.PodName)
			if err != nil {
				unread = append(unread, fmt.Errorf("read the log of Pod %s: %w", pod.Spec.PodName, err))
			}
			out.WriteString(logs)
		}
	}
	return out.String(), errors.Join(unread...)
}
