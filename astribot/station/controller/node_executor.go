package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type NodeMemberClientSource interface {
	Client(context.Context, string) (kubernetes.Interface, error)
}

// findNode reads the Node of the operation's name in its member cluster; nil
// when the cluster has none.
func findNode(ctx context.Context, members NodeMemberClientSource, op *stationv1alpha1.NodeOperation) (kubernetes.Interface, *corev1.Node, error) {
	member, err := members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return nil, nil, fmt.Errorf("connect member cluster: %w", err)
	}
	node, err := member.CoreV1().Nodes().Get(ctx, op.Spec.NodeName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return member, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read member node: %w", err)
	}
	return member, node, nil
}

// memberNode reads the operation's Node in its member cluster. A Node that is
// not the one the operation is of (another UID, or going) is ErrNodeIdentityChanged.
func memberNode(ctx context.Context, members NodeMemberClientSource, op *stationv1alpha1.NodeOperation, what string) (kubernetes.Interface, *corev1.Node, error) {
	member, err := members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return nil, nil, fmt.Errorf("connect member cluster: %w", err)
	}
	node, err := member.CoreV1().Nodes().Get(ctx, op.Spec.NodeName, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", what, err)
	}
	if string(node.UID) != op.Spec.NodeUID || node.DeletionTimestamp != nil {
		return nil, nil, ErrNodeIdentityChanged
	}
	return member, node, nil
}

// JoinedNodeReadiness verifies RLark's observation belongs to the specified
// member Node instance, rather than accepting a same-named stale record.
type JoinedNodeReadiness interface {
	Ready(ctx context.Context, namespace, nodeName, nodeUID string) (bool, error)
}

// NodeWireGuardPeerCleaner takes a removed node out of the tunnel: Check
// before drain, Remove until it is done.
type NodeWireGuardPeerCleaner interface {
	Check(context.Context, *stationv1alpha1.NodeOperation) error
	Remove(context.Context, *stationv1alpha1.NodeOperation) (bool, error)
}

type NodeLifecycleExecutor struct {
	Members     NodeMemberClientSource
	ResetDriver InClusterNodeReset
	// Management holds the management plane's Node of a node removed.
	Management client.Client
	// Power powers a robot off before it is removed.
	Power interface {
		PowerOff(context.Context, *stationv1alpha1.NodeOperation) (bool, error)
	}
	PeerCleaner     NodeWireGuardPeerCleaner
	JoinedReadiness JoinedNodeReadiness
	// Installer runs the stages of a Join, which redeems a NodeAdmission, and those of a Return on the robot.
	Installer NodeOperationExecutor
}

var ErrNodeStageUnavailable = errors.New("node operation stage is not implemented")

// Execute only completes stages whose effects are verified by current state.
// The stage list of each action (operationStages) says which stages run.
func (e *NodeLifecycleExecutor) Execute(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string) (bool, string, error) {
	switch stage {
	case stageVerifyNode:
		return e.verifyNode(ctx, op)
	case stageVerifyRLark:
		return e.verifyRLark(ctx, op)
	case stageSchedulable:
		return e.schedulable(ctx, op)
	}
	if op.Spec.Action == "Join" || stage == stagePark || stage == stageHold {
		return e.Installer.Execute(ctx, op, stage)
	}
	// A removal of a name its cluster has no Node of (Preflight found none):
	// nothing in the cluster is powered off, drained or reset. A machine that
	// joins again under the name is reset by its installer.
	if op.Spec.NodeUID == "" && (stage == stagePowerOff || stage == stageDrain || stage == stageReset) {
		return true, "", nil
	}
	switch stage {
	case stagePreflight:
		return e.preflight(ctx, op)
	case stagePowerOff:
		done, err := e.Power.PowerOff(ctx, op)
		return done, op.Spec.NodeUID, err
	case stageDrain:
		done, err := e.drain(ctx, op)
		return done, op.Spec.NodeUID, err
	case stageReset:
		done, err := e.ResetDriver.Reset(ctx, op)
		return done, op.Spec.NodeUID, err
	case stageRemovePeer:
		done, err := e.PeerCleaner.Remove(ctx, op)
		return done, op.Spec.NodeUID, err
	case stageDeleteNode:
		return e.deleteNode(ctx, op)
	case stageVerifyRemoval:
		return e.verifyRemoval(ctx, op)
	}
	return false, "", fmt.Errorf("%w: %s", ErrNodeStageUnavailable, stage)
}

// preflight records the Node the removal is of and checks it can be removed.
// Nothing logs in to the machine: a reporting node is reset from inside its cluster.
func (e *NodeLifecycleExecutor) preflight(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node == nil && op.Spec.NodeUID != "" {
		return false, "", fmt.Errorf("cluster %s has no node %s to remove", op.Spec.ClusterID, op.Spec.NodeName)
	}
	if node != nil {
		op.Spec.NodeUID = cmp.Or(op.Spec.NodeUID, string(node.UID))
		if string(node.UID) != op.Spec.NodeUID || node.DeletionTimestamp != nil {
			return false, "", ErrNodeIdentityChanged
		}
	}
	if err := e.PeerCleaner.Check(ctx, op); err != nil {
		return false, "", fmt.Errorf("verify removal prerequisites: %w", err)
	}
	if node != nil && metav1.HasLabel(node.ObjectMeta, controlPlaneLabel) {
		return false, "", fmt.Errorf("%w: control-plane node", ErrNodeDrainBlocked)
	}
	return true, op.Spec.NodeUID, nil
}

// drain takes the node's pods off it, by eviction where a kubelet confirms one:
// none does on a node that no longer reports, or on a returned robot's, which has stopped (Park).
func (e *NodeLifecycleExecutor) drain(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	member, node, err := memberNode(ctx, e.Members, op, "node before drain")
	if err != nil {
		return false, err
	}
	if err := e.PeerCleaner.Check(ctx, op); err != nil {
		return false, fmt.Errorf("verify removal prerequisites: %w", err)
	}
	if !nodeReady(node) || op.Spec.Action == "Return" {
		return ForceDrainWorker(ctx, member, node.Name, node.UID)
	}
	return DrainWorker(ctx, member, node.Name, node.UID)
}

// verifyNode is done when the joined Node is Ready. A robot taken over by its
// kept components registers by itself, and its return deleted the Node it was
// before: the operation has no UID yet and gets this Node's.
func (e *NodeLifecycleExecutor) verifyNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node == nil {
		return false, op.Status.NodeUID, nil
	}
	if node.DeletionTimestamp != nil || op.Status.NodeUID != "" && string(node.UID) != op.Status.NodeUID {
		return false, "", ErrNodeIdentityChanged
	}
	return nodeReady(node), string(node.UID), nil
}

// verifyRLark is done when RLark has the joined Node, that very instance, as Ready.
func (e *NodeLifecycleExecutor) verifyRLark(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node == nil || string(node.UID) != op.Status.NodeUID || node.DeletionTimestamp != nil {
		return false, "", ErrNodeIdentityChanged
	}
	ready, err := e.JoinedReadiness.Ready(ctx, op.Namespace, op.Spec.NodeName, op.Status.NodeUID)
	if err != nil {
		return false, "", fmt.Errorf("verify RLark node: %w", err)
	}
	return ready, op.Status.NodeUID, nil
}

// schedulable opens a robot RLark has taken over to its work: held by its
// vendor it took none.
func (e *NodeLifecycleExecutor) schedulable(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	if err := e.Management.Patch(ctx, managementNode(op.Namespace, op.Spec.NodeName), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"unschedulable":false}}`))); err != nil {
		return false, "", fmt.Errorf("open the node to work: %w", err)
	}
	return true, op.Status.NodeUID, nil
}

// deleteNode deletes the member Node of the operation's UID, then the
// management plane's Node of it, which the node list shows and nothing else
// removes. One without finalizers is gone with its delete: the stage goes on
// in the same pass instead of a poll later.
func (e *NodeLifecycleExecutor) deleteNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	member, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node != nil {
		if string(node.UID) != op.Spec.NodeUID {
			return false, "", ErrNodeIdentityChanged
		}
		if node.DeletionTimestamp != nil {
			return false, op.Spec.NodeUID, nil
		}
		nodes := member.CoreV1().Nodes()
		if err := nodes.Delete(ctx, node.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &node.UID}}); err != nil && !apierrors.IsNotFound(err) {
			return false, "", fmt.Errorf("delete node: %w", err)
		}
		if _, err := nodes.Get(ctx, node.Name, metav1.GetOptions{}); err == nil {
			return false, op.Spec.NodeUID, nil
		} else if !apierrors.IsNotFound(err) {
			return false, "", fmt.Errorf("read the deleted node: %w", err)
		}
	}
	listed, err := e.listedNode(ctx, op)
	if err != nil {
		return false, "", err
	}
	if listed == nil {
		return true, op.Spec.NodeUID, nil
	}
	if listed.DeletionTimestamp != nil {
		return false, op.Spec.NodeUID, nil
	}
	if err := e.Management.Delete(ctx, listed, client.Preconditions{UID: &listed.UID, ResourceVersion: &listed.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
		return false, "", fmt.Errorf("delete the management plane's Node: %w", err)
	}
	if err := e.Management.Get(ctx, client.ObjectKeyFromObject(listed), listed); err == nil {
		return false, op.Spec.NodeUID, nil
	} else if !apierrors.IsNotFound(err) {
		return false, "", fmt.Errorf("read the management plane's Node: %w", err)
	}
	return true, op.Spec.NodeUID, nil
}

// verifyRemoval is done when neither cluster has the Node. Its
// NetworkEnrollment goes last, when nothing of the node is left to report under it.
func (e *NodeLifecycleExecutor) verifyRemoval(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node != nil && string(node.UID) != op.Spec.NodeUID {
		return false, "", ErrNodeIdentityChanged
	}
	if node != nil {
		return false, op.Spec.NodeUID, nil
	}
	listed, err := e.listedNode(ctx, op)
	if err != nil {
		return false, "", err
	}
	if listed != nil {
		return false, op.Spec.NodeUID, nil
	}
	return e.removeEnrollment(ctx, op)
}

// listedNode is the management plane's Node of the operation's Node; nil when
// it has none, and an error when it is another Node's.
func (e *NodeLifecycleExecutor) listedNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (*rlarkv1alpha1.Node, error) {
	listed := managementNode(op.Namespace, op.Spec.NodeName)
	if err := e.Management.Get(ctx, client.ObjectKeyFromObject(listed), listed); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("read the management plane's Node: %w", err)
	}
	// A returned robot's Node without a UID yet is one the cluster agent is
	// making again from a read of it before it went (its status is written
	// right after it): the robot's name is its own.
	nativeUID := string(listed.Status.KubernetesNodeUID)
	echo := nativeUID == "" && op.Spec.Action == "Return"
	if op.Spec.NodeUID != "" && nativeUID != op.Spec.NodeUID && !echo {
		return nil, ErrNodeIdentityChanged
	}
	return listed, nil
}

func (e *NodeLifecycleExecutor) removeEnrollment(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := e.Management.Get(ctx, client.ObjectKey{Namespace: op.Namespace, Name: op.Spec.NodeName}, enrollment); apierrors.IsNotFound(err) {
		return true, op.Spec.NodeUID, nil
	} else if err != nil {
		return false, "", fmt.Errorf("read the node's NetworkEnrollment: %w", err)
	}
	if op.Spec.NodeUID != "" && enrollment.Spec.NodeUID != op.Spec.NodeUID {
		return false, "", ErrNodeIdentityChanged
	}
	if err := e.Management.Delete(ctx, enrollment, client.Preconditions{UID: &enrollment.UID, ResourceVersion: &enrollment.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
		return false, "", fmt.Errorf("delete the node's NetworkEnrollment: %w", err)
	}
	return true, op.Spec.NodeUID, nil
}
