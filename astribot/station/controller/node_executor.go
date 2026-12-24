package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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

func memberClient(ctx context.Context, members NodeMemberClientSource, op *stationv1alpha1.NodeOperation) (kubernetes.Interface, error) {
	member, err := members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("connect member cluster: %w", err)
	}
	return member, nil
}

// findNode reads the Node of the operation's name in its member cluster; nil
// when the cluster has none.
func findNode(
	ctx context.Context, members NodeMemberClientSource, op *stationv1alpha1.NodeOperation,
) (kubernetes.Interface, *corev1.Node, error) {
	member, err := memberClient(ctx, members, op)
	if err != nil {
		return nil, nil, err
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
func memberNode(
	ctx context.Context, members NodeMemberClientSource, op *stationv1alpha1.NodeOperation, what string,
) (kubernetes.Interface, *corev1.Node, error) {
	member, err := memberClient(ctx, members, op)
	if err != nil {
		return nil, nil, err
	}
	node, err := exactNode(ctx, member, op.Spec.NodeName, types.UID(op.Spec.NodeUID), "read "+what)
	return member, node, err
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
	// Management holds the management plane's Node of a node removed, and the NodeAdmission of a robot returned.
	Management client.Client
	// Reader reads the management plane itself, not a cache of it.
	Reader client.Reader
	Now    func() time.Time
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

// nodeStages act on the Node itself. A removal of a name its cluster has no Node of (Preflight found none) has nothing
// there to quiet: a machine that joins again under the name is reset by its installer.
var nodeStages = []string{stagePowerOff, stageDrain, stageReset}

// Execute only completes stages whose effects are verified by current state.
// The kind of the operation (kindOf) says which stages run. Those that are not
// of the clusters' records are the installer's, on the machine.
func (e *NodeLifecycleExecutor) Execute(
	ctx context.Context, op *stationv1alpha1.NodeOperation, stage string,
) (done bool, nodeUID string, err error) {
	if op.Spec.NodeUID == "" && slices.Contains(nodeStages, stage) {
		return true, "", nil
	}
	switch stage {
	case stagePreflight:
		if op.Spec.Action == stationv1alpha1.NodeOperationJoin {
			return e.Installer.Execute(ctx, op, stage)
		}
		nodeUID, err = e.removalPreflight(ctx, op)
		return err == nil, nodeUID, err
	case stagePowerOff:
		done, err = e.Power.PowerOff(ctx, op)
	case stageDrain:
		done, err = e.drain(ctx, op)
	case stageRemovePeer:
		done, err = e.PeerCleaner.Remove(ctx, op)
	case stageReset:
		done, err = e.ResetDriver.Reset(ctx, op)
	case stageDeleteNode:
		done, err = e.deleteNode(ctx, op)
	case stageVerifyRemoval:
		done, err = e.verifyRemoval(ctx, op)
	case stageVerifyNode:
		return e.verifyNode(ctx, op)
	case stageVerifyRLark:
		return e.verifyRLark(ctx, op)
	case stageSchedulable:
		return e.schedulable(ctx, op)
	case stageHold:
		done, err = e.hold(ctx, op)
	default:
		return e.Installer.Execute(ctx, op, stage)
	}
	return done, op.Spec.NodeUID, err
}

// removalPreflight checks that the Node can be removed and answers its UID, empty when its cluster has no Node of the
// name. Nothing logs in to the machine: a reporting node is reset from inside its cluster.
func (e *NodeLifecycleExecutor) removalPreflight(ctx context.Context, op *stationv1alpha1.NodeOperation) (nodeUID string, err error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return "", err
	}
	if node == nil && op.Spec.NodeUID != "" {
		return "", fmt.Errorf("cluster %s has no node %s to remove", op.Spec.ClusterID, op.Spec.NodeName)
	}
	if node != nil && !isInstance(node, cmp.Or(op.Spec.NodeUID, string(node.UID))) {
		return "", ErrNodeIdentityChanged
	}
	if err := e.PeerCleaner.Check(ctx, op); err != nil {
		return "", fmt.Errorf("verify removal prerequisites: %w", err)
	}
	if node == nil {
		return "", nil
	}
	if metav1.HasLabel(node.ObjectMeta, controlPlaneLabel) {
		return "", fmt.Errorf("%w: control-plane node", ErrNodeDrainBlocked)
	}
	return string(node.UID), nil
}

// drain takes the node's pods off it, by eviction where a kubelet confirms one:
// none does on a node that no longer reports, or on a returned robot's, which has stopped (Park).
func (e *NodeLifecycleExecutor) drain(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	if err := e.PeerCleaner.Check(ctx, op); err != nil {
		return false, fmt.Errorf("verify removal prerequisites: %w", err)
	}
	// Read last: this very Node is cordoned and emptied.
	member, node, err := memberNode(ctx, e.Members, op, "node before drain")
	if err != nil {
		return false, err
	}
	// Preflight refused one too, some passes ago: here the label is of the Node that is drained now.
	if metav1.HasLabel(node.ObjectMeta, controlPlaneLabel) {
		return false, fmt.Errorf("%w: control-plane node", ErrNodeDrainBlocked)
	}
	if !nodeReady(node) || op.Spec.Action == stationv1alpha1.NodeOperationReturn {
		return ForceDrainWorker(ctx, member, node)
	}
	return DrainWorker(ctx, member, node)
}

// verifyNode is done when the joined Node is Ready. A robot taken over by its
// kept components registers by itself, and its return deleted the Node it was
// before: the operation has no UID yet and gets this Node's.
func (e *NodeLifecycleExecutor) verifyNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node == nil {
		return false, op.Status.NodeUID, nil
	}
	if !isInstance(node, cmp.Or(op.Status.NodeUID, string(node.UID))) {
		return false, "", ErrNodeIdentityChanged
	}
	return nodeReady(node), string(node.UID), nil
}

// verifyRLark is done when RLark has the joined Node, that very instance, as Ready.
func (e *NodeLifecycleExecutor) verifyRLark(ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, "", err
	}
	if node == nil || !isInstance(node, op.Status.NodeUID) {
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
func (e *NodeLifecycleExecutor) schedulable(ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error) {
	open := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"unschedulable":false}}`))
	if err := e.Management.Patch(ctx, managementNode(op.Namespace, op.Spec.NodeName), open); err != nil {
		return false, "", fmt.Errorf("open the node to work: %w", err)
	}
	return true, op.Status.NodeUID, nil
}

// deleteNode deletes the member Node of the operation's UID, then the
// management plane's Node of it, which the node list shows and nothing else
// removes. One without finalizers is gone with its delete: the stage goes on
// in the same pass instead of a poll later.
func (e *NodeLifecycleExecutor) deleteNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	if gone, err := e.deleteMemberNode(ctx, op); !gone || err != nil {
		return false, err
	}
	return e.deleteListedNode(ctx, op)
}

func (e *NodeLifecycleExecutor) deleteMemberNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (gone bool, err error) {
	member, node, err := findNode(ctx, e.Members, op)
	switch {
	case err != nil:
		return false, err
	case node == nil:
		return true, nil
	case string(node.UID) != op.Spec.NodeUID:
		return false, ErrNodeIdentityChanged
	}
	nodes := member.CoreV1().Nodes()
	return deleteAndReadAgain(node, "node", func() error {
		return nodes.Delete(ctx, node.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &node.UID}})
	}, func() error {
		_, err := nodes.Get(ctx, node.Name, metav1.GetOptions{})
		return err
	})
}

func (e *NodeLifecycleExecutor) deleteListedNode(ctx context.Context, op *stationv1alpha1.NodeOperation) (gone bool, err error) {
	listed, err := e.listedNode(ctx, op)
	if listed == nil || err != nil {
		return err == nil, err
	}
	return deleteAndReadAgain(listed, "Node of the management plane", func() error {
		return e.Management.Delete(ctx, listed, client.Preconditions{UID: &listed.UID, ResourceVersion: &listed.ResourceVersion})
	}, func() error {
		return e.Management.Get(ctx, client.ObjectKeyFromObject(listed), listed)
	})
}

// deleteAndReadAgain deletes an object that is not going yet, and says whether a read after that finds none.
func deleteAndReadAgain(object metav1.Object, what string, remove, read func() error) (gone bool, err error) {
	if object.GetDeletionTimestamp() != nil {
		return false, nil
	}
	if err := remove(); err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("delete the %s: %w", what, err)
	}
	err = read()
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("read the deleted %s: %w", what, err)
	}
	return err != nil, nil
}

// verifyRemoval is done when neither cluster has the Node. Its
// NetworkEnrollment goes last, when nothing of the node is left to report under it.
func (e *NodeLifecycleExecutor) verifyRemoval(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	_, node, err := findNode(ctx, e.Members, op)
	if err != nil {
		return false, err
	}
	if node != nil && string(node.UID) != op.Spec.NodeUID {
		return false, ErrNodeIdentityChanged
	}
	if node != nil {
		return false, nil
	}
	if listed, err := e.listedNode(ctx, op); listed != nil || err != nil {
		return false, err
	}
	err = e.removeEnrollment(ctx, op)
	return err == nil, err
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
	echo := nativeUID == "" && op.Spec.Action == stationv1alpha1.NodeOperationReturn
	if op.Spec.NodeUID != "" && nativeUID != op.Spec.NodeUID && !echo {
		return nil, ErrNodeIdentityChanged
	}
	return listed, nil
}

func (e *NodeLifecycleExecutor) removeEnrollment(ctx context.Context, op *stationv1alpha1.NodeOperation) error {
	enrollment, err := readEnrollment(ctx, e.Management, op.Namespace, op.Spec.NodeName)
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if op.Spec.NodeUID != "" && enrollment.Spec.NodeUID != op.Spec.NodeUID {
		return ErrNodeIdentityChanged
	}
	asRead := client.Preconditions{UID: &enrollment.UID, ResourceVersion: &enrollment.ResourceVersion}
	if err := e.Management.Delete(ctx, enrollment, asRead); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete the node's NetworkEnrollment: %w", err)
	}
	return nil
}
