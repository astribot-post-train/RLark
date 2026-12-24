package job

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
)

const (
	rdmaAddon   = "rdma-device-plugin"
	gpuResource = corev1.ResourceName("nvidia.com/gpu")
)

// resolveTemplate returns the template as the Task's cluster (namespace) runs
// it: its storages resolved, and its GPUs given the cluster's RDMA cards when
// the Job has GPUs in several instances. A Job with a domain has RLark's
// cross-cluster network: its Tasks talk to each other through their sidecars,
// which no RDMA card reaches.
func (r *Reconciler) resolveTemplate(ctx context.Context, job *rlarkv1alpha1.Job, t rlarkv1alpha1.JobTaskTemplate, namespace string) (rlarkv1alpha1.JobTaskTemplate, error) {
	t, err := r.resolveTemplateStorage(ctx, t, namespace)
	if err != nil || !templateHasGPUs(t) || gpuInstances(job) < 2 || job.Spec.Domain != "" {
		return t, err
	}
	var installed rlarkv1alpha1.AddonList
	if err := r.List(ctx, &installed, client.InNamespace(namespace)); err != nil {
		return t, fmt.Errorf("list Addons of cluster %q: %w", namespace, err)
	}
	for _, addon := range installed.Items {
		if addon.Spec.AddonName == rdmaAddon && addon.DeletionTimestamp.IsZero() {
			item, _ := addons.Catalog.Get(rdmaAddon)
			return templateWithRDMA(t, item.Meta().WithDefaults(addon.Spec.Values)), nil
		}
	}
	return t, nil
}

func requestsGPUs(container corev1.Container) bool {
	quantity := container.Resources.Limits[gpuResource]
	return !quantity.IsZero()
}

func templateHasGPUs(t rlarkv1alpha1.JobTaskTemplate) bool {
	return t.Workload.Template != nil && slices.ContainsFunc(t.Workload.Template.Spec.Containers, requestsGPUs)
}

// gpuInstances counts the instances of a Job that have GPUs.
func gpuInstances(job *rlarkv1alpha1.Job) int32 {
	var instances int32
	for _, t := range job.Spec.Tasks {
		if templateHasGPUs(t) {
			instances += taskReplicas(t)
		}
	}
	return instances
}

// templateWithRDMA gives each container with GPUs the cluster's RDMA cards, the
// capability to register memory with them and the Addon's environment, which
// makes NCCL use them or fail rather than fall back to TCP, on the node's network. What the Job itself
// declares stays. Only the Addon's declaration counts, never its health: a
// Task's template must not change (and restart it) as the plugin comes and goes.
func templateWithRDMA(t rlarkv1alpha1.JobTaskTemplate, values map[string]string) rlarkv1alpha1.JobTaskTemplate {
	hca := corev1.ResourceName("rdma/" + values["resourceName"])
	t = *t.DeepCopy()
	spec := &t.Workload.Template.Spec
	// A RoCE card's addresses are the node's: a Pod's own network has none of them.
	spec.HostNetwork = true
	spec.DNSPolicy = corev1.DNSClusterFirstWithHostNet
	for i := range spec.Containers {
		if requestsGPUs(spec.Containers[i]) {
			giveRDMA(&spec.Containers[i], hca, strings.Fields(values["environment"]))
		}
	}
	return t
}

// giveRDMA adds to container what it does not declare itself: one of the RDMA resource, the IPC_LOCK capability and
// the environment's name=value entries.
func giveRDMA(container *corev1.Container, hca corev1.ResourceName, environment []string) {
	for _, resources := range []*corev1.ResourceList{&container.Resources.Requests, &container.Resources.Limits} {
		if *resources == nil {
			*resources = corev1.ResourceList{}
		}
		if _, declared := (*resources)[hca]; !declared {
			(*resources)[hca] = resource.MustParse("1")
		}
	}
	if container.SecurityContext == nil {
		container.SecurityContext = &corev1.SecurityContext{}
	}
	if container.SecurityContext.Capabilities == nil {
		container.SecurityContext.Capabilities = &corev1.Capabilities{}
	}
	capabilities := container.SecurityContext.Capabilities
	if !slices.Contains(capabilities.Add, "IPC_LOCK") {
		capabilities.Add = append(capabilities.Add, "IPC_LOCK")
	}
	for _, variable := range environment {
		key, value, _ := strings.Cut(variable, "=")
		if !slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool { return env.Name == key }) {
			container.Env = append(container.Env, corev1.EnvVar{Name: key, Value: value})
		}
	}
}
