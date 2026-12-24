package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	// acceleratorLabel marks a node with NVIDIA GPUs; the nvidia-gpu Addon selects it.
	acceleratorLabel = "rlark.io/accelerator"
	// gpuModelAnnotation is the GPU model an administrator may also set in the console's node management.
	gpuModelAnnotation = "rlark.io/gpu-model"
)

// nodeNameTaken is the cluster that holds the node name already, by a node or a declaration in the SiteNetwork, and how it
// does; both are empty for a free name.
func (g *Service) nodeNameTaken(ctx context.Context, name string) (cluster, how string, err error) {
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", "", fmt.Errorf("list nodes: %w", err)
	}
	for _, node := range nodes.Items {
		if node.Name == name {
			return node.Namespace, "a node of " + node.Namespace, nil
		}
	}
	network, err := g.siteNetwork(ctx)
	if err != nil {
		return "", "", err
	}
	for _, node := range network.Spec.Nodes {
		if node.NodeName == name {
			return node.ClusterID, "declared in the SiteNetwork for " + node.ClusterID, nil
		}
	}
	return "", "", nil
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
	nodes := g.kubeClient.RlinfV1alpha1().Nodes(cluster)
	if _, err := nodes.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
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
	late := func() string {
		return fmt.Sprintf("node %s offers %d nvidia.com/gpu after 5 min; the machine has %d", name, got, want)
	}
	err := g.await(5*time.Minute, late, func() (bool, error) {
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
