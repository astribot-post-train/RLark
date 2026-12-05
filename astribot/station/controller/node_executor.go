package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type NodeMemberClientSource interface {
	Client(context.Context, string) (kubernetes.Interface, error)
}

// JoinedNodeReadiness verifies RLark's observation belongs to the specified
// member Node instance, rather than accepting a same-named stale record.
type JoinedNodeReadiness interface {
	Ready(context.Context, string, string, string, string) (bool, error)
}

// NodeWireGuardPeerCleaner takes a removed node out of the tunnel: Check
// before drain, Remove until it is done.
type NodeWireGuardPeerCleaner interface {
	Check(context.Context, *stationv1alpha1.NodeOperation) error
	Remove(context.Context, *stationv1alpha1.NodeOperation) (bool, error)
}

type NodeLifecycleExecutor struct {
	Members     NodeMemberClientSource
	ResetDriver NodeResetDriver
	// Management holds the management plane's Node of a node removed.
	Management client.Client
	// Power powers a robot off before it is removed.
	Power interface {
		PowerOff(context.Context, *stationv1alpha1.NodeOperation) (bool, error)
	}
	PeerCleaner     NodeWireGuardPeerCleaner
	JoinedReadiness JoinedNodeReadiness
	// Installer runs the stages of a Join, which redeems a NodeAdmission.
	Installer NodeOperationExecutor
	// RemovalReady checks that reset and peer cleanup are available before drain.
	RemovalReady func(context.Context, *stationv1alpha1.NodeOperation) error
}

var ErrNodeStageUnavailable = errors.New("node operation stage is not implemented")

// Execute only completes stages whose effects are verified by current state.
// The stage list of each action (nodeOperationStages) says which stages run.
func (e *NodeLifecycleExecutor) Execute(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string) (bool, string, error) {
	if op.Spec.Action == "Join" && strings.HasPrefix(op.Spec.RequestID, "rejoin-") && stage == "Preflight" {
		return e.Installer.Execute(ctx, op, stage)
	}
	if op.Spec.Action == "Join" && !strings.HasPrefix(op.Spec.RequestID, "rejoin-") && stage != "VerifyNode" && stage != "VerifyRLark" && stage != "Schedulable" {
		return e.Installer.Execute(ctx, op, stage)
	}
	if op.Spec.Action == "Return" && (stage == "Park" || stage == "Hold") {
		return e.Installer.Execute(ctx, op, stage)
	}
	// A removal of a name its cluster has no Node of (Preflight found none):
	// nothing in the cluster is powered off, drained or reset. A machine that
	// joins again under the name is reset by its installer.
	if op.Spec.Action != "Join" && op.Spec.NodeUID == "" && (stage == "PowerOff" || stage == "Drain" || stage == "Reset") {
		return true, "", nil
	}
	switch stage {
	case "Schedulable":
		return e.schedulable(ctx, op)
	case "PowerOff":
		done, err := e.Power.PowerOff(ctx, op)
		return done, op.Spec.NodeUID, err
	case "Reset":
		done, err := e.ResetDriver.Reset(ctx, op)
		return done, op.Spec.NodeUID, err
	case "RemovePeer":
		done, err := e.PeerCleaner.Remove(ctx, op)
		return done, op.Spec.NodeUID, err
	}
	member, err := e.Members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return false, "", fmt.Errorf("connect member cluster: %w", err)
	}
	node, err := member.CoreV1().Nodes().Get(ctx, op.Spec.NodeName, metav1.GetOptions{})
	switch stage {
	case "Preflight":
		// Nothing logs in to the machine: a reporting node is reset from inside its cluster.
		if apierrors.IsNotFound(err) && op.Spec.NodeUID == "" {
			if err := e.RemovalReady(ctx, op); err != nil {
				return false, "", fmt.Errorf("verify removal prerequisites: %w", err)
			}
			return true, "", nil
		}
		if err != nil {
			return false, "", fmt.Errorf("read node before removal: %w", err)
		}
		if op.Spec.NodeUID == "" {
			op.Spec.NodeUID = string(node.UID)
		}
		if string(node.UID) != op.Spec.NodeUID || node.DeletionTimestamp != nil {
			return false, "", ErrNodeIdentityChanged
		}
		if err := e.RemovalReady(ctx, op); err != nil {
			return false, "", fmt.Errorf("verify removal prerequisites: %w", err)
		}
		if _, found := node.Labels["node-role.kubernetes.io/control-plane"]; found {
			return false, "", fmt.Errorf("%w: control-plane node", ErrNodeDrainBlocked)
		}
		return true, op.Spec.NodeUID, nil
	case "Drain":
		if err := e.RemovalReady(ctx, op); err != nil {
			return false, "", fmt.Errorf("verify removal prerequisites: %w", err)
		}
		if err != nil {
			return false, "", fmt.Errorf("read node before drain: %w", err)
		}
		// No kubelet confirms an eviction on a node that no longer reports.
		drain := DrainWorker
		if !nodeReady(node) || op.Spec.Action == "Return" { // its kubelet stopped (Park)
			drain = ForceDrainWorker
		}
		done, err := drain(ctx, member, op.Spec.NodeName, types.UID(op.Spec.NodeUID))
		return done, op.Spec.NodeUID, err
	case "VerifyNode":
		if apierrors.IsNotFound(err) {
			return false, op.Status.NodeUID, nil
		}
		if err != nil {
			return false, "", fmt.Errorf("read joined node: %w", err)
		}
		// A robot taken over by its kept components registers by itself: its return deleted the Node it was before.
		if op.Status.NodeUID == "" && node.DeletionTimestamp == nil {
			return nodeReady(node), string(node.UID), nil
		}
		if string(node.UID) != op.Status.NodeUID || node.DeletionTimestamp != nil {
			return false, "", ErrNodeIdentityChanged
		}
		return nodeReady(node), op.Status.NodeUID, nil
	case "VerifyRLark":
		if apierrors.IsNotFound(err) {
			return false, "", ErrNodeIdentityChanged
		}
		if err != nil {
			return false, "", fmt.Errorf("read joined node: %w", err)
		}
		if string(node.UID) != op.Status.NodeUID || node.DeletionTimestamp != nil {
			return false, "", ErrNodeIdentityChanged
		}
		ready, err := e.JoinedReadiness.Ready(ctx, op.Spec.ClusterID, op.Namespace, op.Spec.NodeName, op.Status.NodeUID)
		if err != nil {
			return false, "", fmt.Errorf("verify RLark node: %w", err)
		}
		return ready, op.Status.NodeUID, nil
	case "DeleteNode", "VerifyRemoval":
		if err == nil {
			if string(node.UID) != op.Spec.NodeUID {
				return false, "", ErrNodeIdentityChanged
			}
			if stage == "VerifyRemoval" || node.DeletionTimestamp != nil {
				return false, op.Spec.NodeUID, nil
			}
			uid := types.UID(op.Spec.NodeUID)
			if err := member.CoreV1().Nodes().Delete(ctx, op.Spec.NodeName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
				return false, "", fmt.Errorf("delete node: %w", err)
			}
			// A Node without finalizers is gone with its delete: the management
			// plane's Node goes in the same pass instead of a poll later.
			if _, err = member.CoreV1().Nodes().Get(ctx, op.Spec.NodeName, metav1.GetOptions{}); err == nil {
				return false, op.Spec.NodeUID, nil
			}
		}
		if apierrors.IsNotFound(err) {
			// The management plane's Node of it goes after it: nothing
			// else removes it, and the node list shows those.
			listed := &unstructured.Unstructured{}
			listed.SetGroupVersionKind(rlarkNodeGVK)
			listed.SetNamespace(op.Namespace)
			listed.SetName(op.Spec.NodeName)
			if err := e.Management.Get(ctx, client.ObjectKeyFromObject(listed), listed); apierrors.IsNotFound(err) {
				// The node's record goes last: nothing of the node is left to report under it.
				if stage == "VerifyRemoval" {
					enrollment := &stationv1alpha1.NetworkEnrollment{}
					key := client.ObjectKey{Namespace: op.Namespace, Name: op.Spec.NodeName}
					if err := e.Management.Get(ctx, key, enrollment); apierrors.IsNotFound(err) {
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
				}
				return true, op.Spec.NodeUID, nil
			} else if err != nil {
				return false, "", fmt.Errorf("read the management plane's Node: %w", err)
			}
			if op.Spec.NodeUID != "" {
				// A returned robot's Node without a UID yet is one the cluster
				// agent made again from a read of it before it went (its status
				// comes with the next push): the robot's name is its own.
				nativeUID, _, _ := unstructured.NestedString(listed.Object, "status", "kubernetesNodeUID")
				echo := nativeUID == "" && op.Spec.Action == "Return"
				if nativeUID != op.Spec.NodeUID && !echo {
					return false, "", ErrNodeIdentityChanged
				}
			}
			if stage == "DeleteNode" && listed.GetDeletionTimestamp() == nil {
				uid, version := listed.GetUID(), listed.GetResourceVersion()
				if err := e.Management.Delete(ctx, listed, client.Preconditions{UID: &uid, ResourceVersion: &version}); apierrors.IsConflict(err) {
					return false, op.Spec.NodeUID, nil // its agent wrote it meanwhile: read again
				} else if err != nil && !apierrors.IsNotFound(err) {
					return false, "", fmt.Errorf("delete the management plane's Node: %w", err)
				}
				// Likewise, one without finalizers ends the stage now.
				if err := e.Management.Get(ctx, client.ObjectKeyFromObject(listed), listed); apierrors.IsNotFound(err) {
					return true, op.Spec.NodeUID, nil
				} else if err != nil {
					return false, "", fmt.Errorf("read the management plane's Node: %w", err)
				}
			}
			return false, op.Spec.NodeUID, nil
		}
		return false, "", fmt.Errorf("read node before removal: %w", err)
	default:
		return false, "", fmt.Errorf("%w: %s", ErrNodeStageUnavailable, stage)
	}
}

// schedulable opens a robot RLark has taken over to its work: held by its
// vendor it took none.
func (e *NodeLifecycleExecutor) schedulable(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	node := &unstructured.Unstructured{}
	node.SetGroupVersionKind(rlarkNodeGVK)
	node.SetNamespace(op.Namespace)
	node.SetName(op.Spec.NodeName)
	if err := e.Management.Patch(ctx, node, client.RawPatch(types.MergePatchType, []byte(`{"spec":{"unschedulable":false}}`))); err != nil {
		return false, "", fmt.Errorf("open the node to work: %w", err)
	}
	return true, op.Status.NodeUID, nil
}
