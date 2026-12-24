package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	apps "k8s.io/client-go/kubernetes/typed/apps/v1"
)

// Checkpoint identifies one immutable upgrade attempt. The actual Job must
// persist it before changing either workload so a replacement can resume.
type Checkpoint struct {
	Deployment  DeploymentTarget
	Target      Images
	NodeImage   string
	NodeAgent   NodeAgentTarget
	RollingBack bool
	Completed   bool
}

type NodeAgentTarget struct {
	ClusterUID string
	Before     string
}

// NodeAgentImages is the restricted management-plane adapter for the
// Cluster.spec.nodeAgents.image declaration. An empty Cluster UID means there are no
// managed node Agents. The implementation must also fence writes by Cluster UID.
type NodeAgentImages interface {
	Read(context.Context) (NodeAgentTarget, error)
	CompareAndSet(ctx context.Context, snapshot NodeAgentTarget, from, to string, rollback bool) error
	WaitReady(context.Context, NodeAgentTarget, string) error
}

// Checkpoints persists the current attempt by ClusterUpgradeJob UID.
type Checkpoints interface {
	Load(context.Context) (Checkpoint, bool, error)
	Save(context.Context, Checkpoint) error
}

type Executor struct {
	Deployments        apps.DeploymentInterface
	ExpectedDeployment string
	NodeAgents         NodeAgentImages
	Checkpoints        Checkpoints
	CheckLease         func(context.Context) error
	HealthTimeout      time.Duration
}

var ErrRolledBack = errors.New("upgrade failed and the previous images were restored")
var ErrRollbackFailed = errors.New("upgrade failed and rollback did not complete")

func (e Executor) Run(ctx context.Context, target Images, nodeImage string, autoRollback bool) error {
	var checkpoint Checkpoint
	var exists bool
	err := retryMemberAPI(ctx, func(call context.Context) (err error) {
		checkpoint, exists, err = e.Checkpoints.Load(call)
		return err
	})
	if err != nil {
		return fmt.Errorf("load upgrade checkpoint: %w", executorInterrupted(ctx, err))
	}
	if !exists {
		if checkpoint, err = e.newCheckpoint(ctx, target, nodeImage); err != nil {
			return executorInterrupted(ctx, err)
		}
	} else if checkpoint.Target != target || checkpoint.NodeImage != nodeImage || checkpoint.Deployment.Name != e.ExpectedDeployment {
		return errors.New("upgrade request differs from the persisted checkpoint")
	}
	switch {
	case checkpoint.RollingBack:
		return e.rollback(ctx, checkpoint, nil)
	case checkpoint.Completed:
		return e.verifyCompleted(ctx, checkpoint)
	}
	if err = e.apply(ctx, checkpoint, false); err == nil {
		return e.recordCompletion(ctx, checkpoint)
	}
	if cause := context.Cause(ctx); cause != nil {
		return errors.Join(err, cause)
	}
	if !autoRollback || errors.Is(err, ErrExecutorInterrupted) || errors.Is(err, ErrLeaseLost) {
		return err
	}
	if leaseErr := retryMemberAPI(ctx, e.CheckLease); leaseErr != nil {
		return errors.Join(err, ErrRollbackFailed, leaseErr)
	}
	checkpoint.RollingBack = true
	if saveErr := e.saveCheckpoint(ctx, checkpoint); saveErr != nil {
		return errors.Join(err, ErrRollbackFailed, saveErr)
	}
	return e.rollback(ctx, checkpoint, err)
}

func (e Executor) recordCompletion(ctx context.Context, checkpoint Checkpoint) error {
	checkpoint.Completed = true
	err := e.saveCheckpoint(ctx, checkpoint)
	if TemporaryAPIError(err) {
		// The rollout has already converged. Retain the original
		// baseline and let the same Job verify and record it again.
		err = errors.Join(ErrExecutorInterrupted, err)
	}
	if err != nil {
		return fmt.Errorf("record completed upgrade: %w", err)
	}
	return nil
}

// newCheckpoint records the live baseline before the first write.
func (e Executor) newCheckpoint(ctx context.Context, target Images, nodeImage string) (Checkpoint, error) {
	if err := retryMemberAPI(ctx, e.CheckLease); err != nil {
		return Checkpoint{}, err
	}
	deployment, err := readMemberAPI(ctx, func(call context.Context) (DeploymentTarget, error) {
		return ReadDeploymentTarget(call, e.Deployments)
	})
	if err != nil {
		return Checkpoint{}, err
	}
	if e.ExpectedDeployment != deployment.Name {
		return Checkpoint{}, ErrTargetChanged
	}
	nodes, err := readMemberAPI(ctx, e.NodeAgents.Read)
	if err != nil {
		return Checkpoint{}, err
	}
	if (nodes.ClusterUID == "") != (nodeImage == "") {
		return Checkpoint{}, errors.New("an explicit node Agent target is required exactly when managed node Agents are present")
	}
	checkpoint := Checkpoint{Deployment: deployment, Target: target, NodeImage: nodeImage, NodeAgent: nodes}
	if err := e.saveCheckpoint(ctx, checkpoint); err != nil {
		return Checkpoint{}, fmt.Errorf("persist upgrade checkpoint: %w", err)
	}
	return checkpoint, nil
}

// verifyCompleted lets a replacement Pod confirm a recorded completion
// without writing again.
func (e Executor) verifyCompleted(ctx context.Context, checkpoint Checkpoint) error {
	deployment, err := readMemberAPI(ctx, func(call context.Context) (*appsv1.Deployment, error) {
		return e.Deployments.Get(call, checkpoint.Deployment.Name, metav1.GetOptions{})
	})
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	ready, err := DeploymentAtTarget(deployment, checkpoint.Deployment, checkpoint.Target)
	if err != nil {
		return err
	}
	if !ready {
		return ErrTargetChanged
	}
	if checkpoint.NodeAgent.ClusterUID == "" {
		return nil
	}
	health, cancel := context.WithTimeout(ctx, e.HealthTimeout)
	defer cancel()
	return e.NodeAgents.WaitReady(health, checkpoint.NodeAgent, checkpoint.NodeImage)
}

func (e Executor) saveCheckpoint(ctx context.Context, checkpoint Checkpoint) error {
	return retryMemberAPI(ctx, func(call context.Context) error { return e.Checkpoints.Save(call, checkpoint) })
}

func (e Executor) rollback(ctx context.Context, checkpoint Checkpoint, upgradeErr error) error {
	if err := e.apply(ctx, checkpoint, true); err != nil {
		return errors.Join(ErrRollbackFailed, upgradeErr, err)
	}
	return errors.Join(ErrRolledBack, upgradeErr)
}

// apply moves the cluster Agent and the managed node Agents to the checkpoint's
// target, or back to its baseline.
func (e Executor) apply(ctx context.Context, checkpoint Checkpoint, rollback bool) error {
	from, to := checkpoint.Deployment.Before, checkpoint.Target
	fromNode, toNode := checkpoint.NodeAgent.Before, checkpoint.NodeImage
	if rollback {
		from, to, fromNode, toNode = to, from, toNode, fromNode
	}
	managedNodes := checkpoint.NodeAgent.ClusterUID != ""
	setNodeImage := func(ctx context.Context) error {
		return retryMemberAPI(ctx, func(call context.Context) error {
			if err := e.CheckLease(call); err != nil {
				return err
			}
			return e.NodeAgents.CompareAndSet(call, checkpoint.NodeAgent, fromNode, toNode, rollback)
		})
	}
	// Restore the managed declaration before waiting for the Deployment.
	// A degraded cluster Agent must not prevent the second image rollback.
	var nodeRollbackErr error
	if rollback && managedNodes {
		nodeRollbackErr = setNodeImage(ctx)
	}
	if err := retryMemberAPI(ctx, func(call context.Context) error {
		return WriteDeploymentImages(call, e.Deployments, checkpoint.Deployment, from, to, e.CheckLease)
	}); err != nil {
		return errors.Join(nodeRollbackErr, err)
	}
	if nodeRollbackErr != nil {
		return nodeRollbackErr
	}
	health, cancel := context.WithTimeout(ctx, e.HealthTimeout)
	defer cancel()
	if err := e.waitDeployment(health, checkpoint.Deployment, to); err != nil {
		return fmt.Errorf("wait for cluster Agent rollout: %w", err)
	}
	if !managedNodes {
		return nil
	}
	if !rollback {
		if err := setNodeImage(health); err != nil {
			return err
		}
	}
	return e.NodeAgents.WaitReady(health, checkpoint.NodeAgent, toNode)
}

func (e Executor) waitDeployment(ctx context.Context, target DeploymentTarget, images Images) error {
	return wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		if err := retryMemberAPI(ctx, e.CheckLease); err != nil {
			return false, err
		}
		deployment, err := e.Deployments.Get(ctx, target.Name, metav1.GetOptions{})
		if TemporaryAPIError(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return DeploymentAtTarget(deployment, target, images)
	})
}
