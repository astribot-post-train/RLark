package workflow

import (
	"context"
	"fmt"
	"slices"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (r *nodeJoinRun) nodeReady(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	phase, readback := "", ""
	err := await(5*time.Minute, func() string {
		return fmt.Sprintf("node %s is not Ready/Online after 5 min (phase %q): see its kubelet and node-agent", j.Spec.NodeName, phase)
	}, func() (bool, error) {
		node, err := r.g.kubeClient.RlinfV1alpha1().Nodes(j.Spec.ClusterID).Get(ctx, j.Spec.NodeName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		// The join has no Node UID when the installer's log ended without its receipt, and the Node none before it reports.
		recorded, reported := j.Annotations[nodeJoinNodeUID], string(node.Status.KubernetesNodeUID)
		if recorded != "" && reported != "" && reported != recorded {
			return true, fmt.Errorf("the joined Node UID changed")
		}
		phase = string(node.Status.Phase)
		info, capacity := node.Status.NodeInfo, node.Status.Capacity
		readback = fmt.Sprintf("Ready, %s; %s, kernel %s; %s CPU / %s memory",
			phase, info.OperatingSystem, info.KernelVersion, capacity.Cpu().String(), capacity.Memory().String())
		ready := slices.ContainsFunc(node.Status.Conditions, func(c metav1.Condition) bool {
			return c.Type == rlarkv1alpha1.ConditionTypeReady && c.Status == metav1.ConditionTrue
		})
		return ready && node.Status.Phase == rlarkv1alpha1.NodeOnline, nil
	})
	if err != nil {
		return "", err
	}
	return readback, nil
}

func (r *nodeJoinRun) station(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	node := j.Spec.NodeName
	var phase stationv1alpha1.NetworkEnrollmentPhase
	address, state := "", ""
	if err := await(3*time.Minute, func() string {
		return fmt.Sprintf("after 3 min the network enrollment is %q and the admission %q (see station-agent's log on the node)", phase, state)
	}, func() (bool, error) {
		enrollment, err := r.g.networkEnrollment(ctx, r.namespace, node)
		if err != nil {
			return false, err
		}
		if enrollment != nil {
			phase, address = enrollment.Status.Phase, enrollment.Status.Address
		}
		admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, r.g.admissions(r.namespace), node)
		if err != nil {
			return false, err
		}
		state = nodeadmission.ViewOf(&admission, time.Now()).State
		return phase == stationv1alpha1.NetworkEnrollmentEnrolled && state == nodeadmission.StateJoined, nil
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Enrolled %s; admission Joined", address), nil
}

func (r *nodeJoinRun) gpu(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	facts := j.Status.Facts
	if len(facts.GPUs) == 0 {
		return "", skipped("the precheck saw no NVIDIA GPU")
	}
	cluster, node := j.Spec.ClusterID, j.Spec.NodeName
	addons := r.g.kubeClient.RlinfV1alpha1().Addons(cluster)
	if _, err := addons.Get(ctx, "nvidia-gpu", metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return "", fmt.Errorf("cluster %s has no nvidia-gpu addon: install it on the cluster, then retry", cluster)
	} else if err != nil {
		return "", err
	}
	if err := r.g.markGPUNode(ctx, cluster, node, facts.GPUs); err != nil {
		return "", err
	}
	got, err := r.g.nodeGPUs(ctx, cluster, node, facts.GPUs)
	if err != nil {
		return fmt.Sprintf("%s=nvidia; %d nvidia.com/gpu", acceleratorLabel, got), err
	}
	return fmt.Sprintf("%s=nvidia; %d nvidia.com/gpu allocatable (%s)", acceleratorLabel, got, provisioning.DescribeGPUs(facts.GPUs)), nil
}
