package controller

import (
	"context"
	_ "embed"
	"fmt"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// nodeResetNamespace is where the RLark node agent runs: its image and the
// accounts it pulls with are the reset pod's.
const nodeResetNamespace = "rlark-system"

// containerNodeLabel is on the Node of a container that is a node without a kubelet or systemd (container-node).
const containerNodeLabel = "rlark.io/container-node"

// nodeResetScript runs on the host as a service of its own, so the reset
// outlives the pod that started it: kubeadm reset stops the kubelet and
// removes every container.
//
//go:embed scripts/node-reset.sh
var nodeResetScript string

// kubeadmResetScript ends nodeResetScript and staleNodeResetScript: the reset itself.
//
//go:embed scripts/kubeadm-reset.sh
var kubeadmResetScript string

// InClusterNodeReset resets a removed node from inside its cluster, with no
// login to its machine: a pod Kubernetes places on that very Node starts
// kubeadm reset on the host. A node whose kubelet no longer reports is not
// reset now; its machine clears what it kept when it joins again (the
// installer, and the join of a NodeClass machine).
type InClusterNodeReset struct{ Members NodeMemberClientSource }

func nodeResetPodName(op *stationv1alpha1.NodeOperation) string {
	return "rlark-node-reset-" + string(op.UID)
}

func nodeReady(node *corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// Reset is done once the kubelet has stopped reporting: after the reset pod
// has run, or at once on a node whose kubelet was gone before. A container
// node gets no reset pod: its reports end with its tunnel.
func (r InClusterNodeReset) Reset(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	member, node, err := memberNode(ctx, r.Members, op, "node before reset")
	if err != nil {
		return false, err
	}
	pods := member.CoreV1().Pods(nodeResetNamespace)
	pod, err := pods.Get(ctx, nodeResetPodName(op), metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("read the reset pod: %w", err)
	}
	started := err == nil
	if started && pod.Status.Phase == corev1.PodFailed {
		return false, fmt.Errorf("the reset could not be started on the node: %s %s", pod.Status.Reason, pod.Status.Message)
	}
	// A kubelet that stopped reporting cannot run the reset pod. The machine
	// clears what it kept when it joins again, so a pod left Pending on the
	// node must not hold the operation Running forever.
	if !nodeReady(node) {
		return true, nil
	}
	// A container node has no host to reset. It reports until the hubs have dropped its tunnel, and a Node
	// deleted before that would be registered again by its agent, as another instance.
	if started || node.Labels[containerNodeLabel] == "true" {
		return false, nil // the node still reports: wait for that to end
	}
	agent, err := nodeAgent(ctx, member, op.Spec.ClusterID)
	if err != nil {
		return false, err
	}
	if _, err := pods.Create(ctx, nodeResetPod(op, agent), metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return false, fmt.Errorf("start the reset on the node: %w", err)
	}
	return false, nil
}

// nodeAgent is the pod of the RLark node agent, whose image every node of the cluster has.
func nodeAgent(ctx context.Context, member kubernetes.Interface, clusterID string) (*corev1.PodSpec, error) {
	sets, err := member.AppsV1().DaemonSets(nodeResetNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("find the RLark node agent: %w", err)
	}
	for _, set := range slices.Backward(sets.Items) {
		spec := &set.Spec.Template.Spec
		if len(spec.Containers) > 0 && slices.Contains(spec.Containers[0].Args, "--mode=node") {
			return spec, nil
		}
	}
	return nil, fmt.Errorf("%w: cluster %s runs no RLark node agent in %s", ErrNodeStageUnavailable, clusterID, nodeResetNamespace)
}

// nodeResetPod is a pod on the node, in the host's namespaces, with the
// image and pull accounts of the RLark node agent.
func nodeResetPod(op *stationv1alpha1.NodeOperation, agent *corev1.PodSpec) *corev1.Pod {
	privileged, never := true, false
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nodeResetPodName(op),
			Namespace: nodeResetNamespace,
			Labels:    map[string]string{"app.kubernetes.io/name": "rlark-node-reset", "station.rlark.io/operation-uid": string(op.UID)},
		},
		Spec: corev1.PodSpec{
			NodeName:                     op.Spec.NodeName,
			RestartPolicy:                corev1.RestartPolicyNever,
			HostPID:                      true,
			HostNetwork:                  true,
			AutomountServiceAccountToken: &never,
			ImagePullSecrets:             agent.ImagePullSecrets,
			Tolerations:                  []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Containers: []corev1.Container{{
				Name:  "reset",
				Image: agent.Containers[0].Image,
				Command: []string{"nsenter", "--target", "1", "--mount", "--uts", "--ipc", "--net", "--pid", "--",
					"systemd-run", "--unit", "rlark-node-reset-" + string(op.UID)[:8], "--collect", "--quiet",
					"/bin/sh", "-c", nodeResetScript + kubeadmResetScript},
				SecurityContext: &corev1.SecurityContext{Privileged: &privileged},
			}},
		},
	}
}
