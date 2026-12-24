package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ErrNodeDeclaredInSiteNetwork stops the removal of a node the SiteNetwork
// declares with its key: that declaration is the administrator's to change.
var ErrNodeDeclaredInSiteNetwork = errors.New("the SiteNetwork declares this node with its key")

// RemovedNodeAnnotation is, on a NodeAdmission, the UID of the node of its
// name that was removed last, or the removal's own UID when the name had no
// Node in its cluster any more. With no key on the admission, its machine is
// not that node any more.
const RemovedNodeAnnotation = "station.rlark.io/removed-node-uid"

// AdmissionNodeRemoved says whether the node an admission made was removed
// and no machine has redeemed it since.
func AdmissionNodeRemoved(admission *stationv1alpha1.NodeAdmission) bool {
	return admission.Spec.PublicKey == "" && admission.Annotations[RemovedNodeAnnotation] != ""
}

// StationTunnelRelease takes a removed node out of the SiteNetwork's tunnel.
// Its NetworkEnrollment is retired, which rejects it, and its admission
// forgets the machine's key: then nothing puts the machine among the peers.
// A machine admitted again under the name redeems a new code with its key
// and takes the record over.
type StationTunnelRelease struct {
	Reader  client.Reader
	Writer  client.Client
	Members NodeMemberClientSource
	// Network is the SiteNetwork.
	Network types.NamespacedName
}

func (s StationTunnelRelease) Check(ctx context.Context, op *stationv1alpha1.NodeOperation) error {
	network := &stationv1alpha1.SiteNetwork{}
	if err := s.Reader.Get(ctx, s.Network, network); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read SiteNetwork: %w", err)
	}
	for _, node := range network.Spec.Nodes {
		if node.ClusterID == op.Spec.ClusterID && node.NodeName == op.Spec.NodeName && node.PublicKey != "" {
			return fmt.Errorf("%w: SiteNetwork %s declares %s/%s with its key; take it out there first",
				ErrNodeDeclaredInSiteNetwork, s.Network.Name, node.ClusterID, node.NodeName)
		}
	}
	return nil
}

// Remove is done once the node's enrollment, if it has one, is no longer
// answered with a place in the tunnel and its network DaemonSet pod is gone.
func (s StationTunnelRelease) Remove(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	if err := s.Check(ctx, op); err != nil {
		return false, err
	}
	enrollment, err := readEnrollment(ctx, s.Reader, op.Namespace, op.Spec.NodeName)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	if op.Annotations[stationv1alpha1.SSHJoinUIDAnnotation] != "" {
		if err := s.checkSSHJoinNode(ctx, op, enrollment); err != nil {
			return false, err
		}
	}
	answered, err := s.retireEnrollment(ctx, op, enrollment)
	if err != nil {
		return false, err
	}
	if err := s.releaseAdmission(ctx, op); err != nil {
		return false, err
	}
	if op.Spec.NodeUID != "" {
		if stopped, err := s.stopNetworkPod(ctx, op); !stopped || err != nil {
			return false, err
		}
	}
	return !answered, nil
}

// checkSSHJoinNode refuses to clear up after an SSH join whose Node is not, in the enrollment (nil when there is none)
// and in the cluster, the very one the join made. Nothing has been written yet; stopNetworkPod looks again after.
func (s StationTunnelRelease) checkSSHJoinNode(
	ctx context.Context, op *stationv1alpha1.NodeOperation, enrollment *stationv1alpha1.NetworkEnrollment,
) error {
	if op.Spec.NodeUID == "" || enrollment != nil && enrollment.Spec.NodeUID != op.Spec.NodeUID {
		return ErrNodeIdentityChanged
	}
	_, _, err := memberNode(ctx, s.Members, op, "member node for peer cleanup")
	return err
}

// retireEnrollment retires the node's enrollment, nil when it has none, and
// says whether the network still answers it with a place in the tunnel. An
// enrollment of another Node of the name is left as it is; one of a name with
// no Node in its cluster is of no live node.
func (s StationTunnelRelease) retireEnrollment(
	ctx context.Context, op *stationv1alpha1.NodeOperation, enrollment *stationv1alpha1.NetworkEnrollment,
) (answered bool, err error) {
	if enrollment == nil || op.Spec.NodeUID != "" && enrollment.Spec.NodeUID != op.Spec.NodeUID {
		return false, nil
	}
	if !enrollment.Spec.Retired {
		retired := enrollment.DeepCopy()
		retired.Spec.Retired = true
		if err := s.Writer.Patch(ctx, retired, client.MergeFromWithOptions(enrollment, client.MergeFromWithOptimisticLock{})); err != nil {
			return false, fmt.Errorf("retire NetworkEnrollment %s: %w", enrollment.Name, err)
		}
	}
	return enrollment.Status.Phase == stationv1alpha1.NetworkEnrollmentEnrolled, nil
}

// releaseAdmission has the node's admission forget the machine's key, or
// deletes one that is of no node and no Machine.
func (s StationTunnelRelease) releaseAdmission(ctx context.Context, op *stationv1alpha1.NodeOperation) error {
	admission, err := readAdmission(ctx, s.Reader, op.Namespace, op.Spec.NodeName)
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	joinUID := op.Annotations[stationv1alpha1.SSHJoinUIDAnnotation]
	if ofAnotherJoin := joinUID != "" && admission.Annotations[stationv1alpha1.SSHJoinUIDAnnotation] != joinUID; ofAnotherJoin {
		return nil
	}
	if op.Spec.NodeUID == "" {
		if claimed, err := s.claimedByMachine(ctx, op); err != nil {
			return err
		} else if !claimed {
			return s.deleteAdmission(ctx, admission)
		}
	}
	removed := cmp.Or(op.Spec.NodeUID, string(op.UID))
	if admission.Spec.PublicKey == "" && admission.Annotations[RemovedNodeAnnotation] == removed {
		return nil
	}
	forgotten := admission.DeepCopy()
	forgotten.Spec.PublicKey, forgotten.Spec.RedeemedAt = "", nil
	metav1.SetMetaDataAnnotation(&forgotten.ObjectMeta, RemovedNodeAnnotation, removed)
	if err := s.Writer.Patch(ctx, forgotten, client.MergeFromWithOptions(admission, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("take the machine's key off NodeAdmission %s: %w", admission.Name, err)
	}
	return nil
}

// deleteAdmission clears the admission of a name with no Node and no Machine:
// of a join that never made a node, or of a node long gone (an expired code
// the console still lists). It goes with the key and address it holds. A
// Machine's stays: the Machine reads from it that its node was removed.
func (s StationTunnelRelease) deleteAdmission(ctx context.Context, admission *stationv1alpha1.NodeAdmission) error {
	if err := s.Writer.Delete(ctx, admission, client.Preconditions{UID: &admission.UID}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("clear the NodeAdmission %s of no node: %w", admission.Name, err)
	}
	return nil
}

// claimedByMachine says whether a Machine is the operation's node.
func (s StationTunnelRelease) claimedByMachine(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	machines := &stationv1alpha1.MachineList{}
	if err := s.Reader.List(ctx, machines); err != nil {
		return false, fmt.Errorf("list Machines: %w", err)
	}
	return slices.ContainsFunc(machines.Items, func(machine stationv1alpha1.Machine) bool {
		return machineIsNode(&machine, op.Spec.ClusterID, op.Spec.NodeName)
	}), nil
}

const (
	stationSystemNamespace = "station-system"
	stationNetworkLabel    = "station.rlark.io/network"
)

// stopNetworkPod takes the node out of the network DaemonSet (the label that
// selects it) and is done when no pod of it is left on the node. A node
// whose tunnel is a host service (station.rlark.io/network=host) has none.
func (s StationTunnelRelease) stopNetworkPod(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	member, node, err := memberNode(ctx, s.Members, op, "member node for peer cleanup")
	if err != nil {
		return false, err
	}
	if node.Labels[stationNetworkLabel] == "enabled" {
		delete(node.Labels, stationNetworkLabel)
		if _, err := member.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
			return false, fmt.Errorf("take the node out of the network DaemonSet: %w", err)
		}
	}
	pods, err := member.CoreV1().Pods(stationSystemNamespace).List(ctx, metav1.ListOptions{
		FieldSelector: "spec.nodeName=" + op.Spec.NodeName,
		LabelSelector: "app=station-agent-network",
	})
	if err != nil {
		return false, fmt.Errorf("list the node's network DaemonSet pods: %w", err)
	}
	// No kubelet stops the pod on a node that no longer reports.
	if !nodeReady(node) {
		for _, pod := range pods.Items {
			if err := deleteNow(ctx, member, pod); err != nil {
				return false, fmt.Errorf("delete network DaemonSet pod %s: %w", pod.Name, err)
			}
		}
	}
	return len(pods.Items) == 0, nil
}
