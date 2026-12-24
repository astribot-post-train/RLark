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
	// Apply declares the attempt's target image and Restore the snapshot's own.
	Apply(ctx context.Context, snapshot NodeAgentTarget) error
	Restore(ctx context.Context, snapshot NodeAgentTarget) error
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
	if err = e.upgrade(ctx, checkpoint); err == nil {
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
	if err := e.restore(ctx, checkpoint); err != nil {
		return errors.Join(ErrRollbackFailed, upgradeErr, err)
	}
	return errors.Join(ErrRolledBack, upgradeErr)
}

// upgrade moves the cluster Agent and then the managed node Agents to the
// checkpoint's target.
func (e Executor) upgrade(ctx context.Context, checkpoint Checkpoint) error {
	deployment, nodes := checkpoint.Deployment, checkpoint.NodeAgent
	if err := e.writeDeployment(ctx, deployment, deployment.Before, checkpoint.Target); err != nil {
		return err
	}
	health, cancel := context.WithTimeout(ctx, e.HealthTimeout)
	defer cancel()
	if err := e.waitDeployment(health, deployment, checkpoint.Target); err != nil {
		return err
	}
	if nodes.ClusterUID == "" {
		return nil
	}
	if err := e.writeNodeImage(health, nodes, e.NodeAgents.Apply); err != nil {
		return err
	}
	return e.NodeAgents.WaitReady(health, nodes, checkpoint.NodeImage)
}

// restore returns both workloads to the checkpoint's baseline. The managed
// declaration goes first and does not wait for the Deployment: a degraded
// cluster Agent must not prevent the node image rollback, nor the reverse.
func (e Executor) restore(ctx context.Context, checkpoint Checkpoint) error {
	deployment, nodes := checkpoint.Deployment, checkpoint.NodeAgent
	managedNodes := nodes.ClusterUID != ""
	var nodeErr error
	if managedNodes {
		nodeErr = e.writeNodeImage(ctx, nodes, e.NodeAgents.Restore)
	}
	deploymentErr := e.writeDeployment(ctx, deployment, checkpoint.Target, deployment.Before)
	if err := errors.Join(nodeErr, deploymentErr); err != nil {
		return err
	}
	health, cancel := context.WithTimeout(ctx, e.HealthTimeout)
	defer cancel()
	if err := e.waitDeployment(health, deployment, deployment.Before); err != nil || !managedNodes {
		return err
	}
	return e.NodeAgents.WaitReady(health, nodes, nodes.Before)
}

func (e Executor) writeDeployment(ctx context.Context, target DeploymentTarget, from, to Images) error {
	return retryMemberAPI(ctx, func(call context.Context) error {
		return WriteDeploymentImages(call, e.Deployments, target, from, to, e.CheckLease)
	})
}

func (e Executor) writeNodeImage(ctx context.Context, nodes NodeAgentTarget, write func(context.Context, NodeAgentTarget) error) error {
	return retryMemberAPI(ctx, func(call context.Context) error {
		if err := e.CheckLease(call); err != nil {
			return err
		}
		return write(call, nodes)
	})
}

func (e Executor) waitDeployment(ctx context.Context, target DeploymentTarget, images Images) error {
	err := wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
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
	if err != nil {
		return fmt.Errorf("wait for cluster Agent rollout: %w", err)
	}
	return nil
}
