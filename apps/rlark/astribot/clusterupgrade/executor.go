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
	checkLease := e.CheckLease
	e.CheckLease = func(ctx context.Context) error { return retryMemberAPI(ctx, checkLease) }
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
	err = e.apply(ctx, checkpoint, checkpoint.Deployment.Before, target, checkpoint.NodeAgent.Before, checkpoint.NodeImage, false)
	if err == nil {
		checkpoint.Completed = true
		if err := e.saveCheckpoint(ctx, checkpoint); err != nil {
			if TemporaryAPIError(err) {
				// The rollout has already converged. Retain the original
				// baseline and let the same Job verify and record it again.
				err = errors.Join(ErrExecutorInterrupted, err)
			}
			return fmt.Errorf("record completed upgrade: %w", err)
		}
		return nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return errors.Join(err, cause)
	}
	if !autoRollback || errors.Is(err, ErrExecutorInterrupted) || errors.Is(err, ErrLeaseLost) {
		return err
	}
	if leaseErr := e.CheckLease(ctx); leaseErr != nil {
		return errors.Join(err, ErrRollbackFailed, leaseErr)
	}
	checkpoint.RollingBack = true
	if saveErr := e.saveCheckpoint(ctx, checkpoint); saveErr != nil {
		return errors.Join(err, ErrRollbackFailed, saveErr)
	}
	return e.rollback(ctx, checkpoint, err)
}

// newCheckpoint records the live baseline before the first write.
func (e Executor) newCheckpoint(ctx context.Context, target Images, nodeImage string) (Checkpoint, error) {
	if err := e.CheckLease(ctx); err != nil {
		return Checkpoint{}, err
	}
	var deployment DeploymentTarget
	if err := retryMemberAPI(ctx, func(call context.Context) (err error) {
		deployment, err = ReadDeploymentTarget(call, e.Deployments)
		return err
	}); err != nil {
		return Checkpoint{}, err
	}
	if e.ExpectedDeployment != deployment.Name {
		return Checkpoint{}, ErrTargetChanged
	}
	var nodes NodeAgentTarget
	if err := retryMemberAPI(ctx, func(call context.Context) (err error) {
		nodes, err = e.NodeAgents.Read(call)
		return err
	}); err != nil {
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
	var deployment *appsv1.Deployment
	if err := retryMemberAPI(ctx, func(call context.Context) (err error) {
		deployment, err = e.Deployments.Get(call, checkpoint.Deployment.Name, metav1.GetOptions{})
		return err
	}); err != nil {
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
	if err := e.apply(ctx, checkpoint, checkpoint.Target, checkpoint.Deployment.Before, checkpoint.NodeImage, checkpoint.NodeAgent.Before, true); err != nil {
		return errors.Join(ErrRollbackFailed, upgradeErr, err)
	}
	return errors.Join(ErrRolledBack, upgradeErr)
}

func (e Executor) apply(ctx context.Context, checkpoint Checkpoint, from, to Images, oldNodeImage, nodeImage string, rollback bool) error {
	// Restore the managed declaration before waiting for the Deployment.
	// A degraded cluster Agent must not prevent the second image rollback.
	setNodeImage := func(ctx context.Context) error {
		return retryMemberAPI(ctx, func(call context.Context) error {
			if err := e.CheckLease(call); err != nil {
				return err
			}
			return e.NodeAgents.CompareAndSet(call, checkpoint.NodeAgent, oldNodeImage, nodeImage, rollback)
		})
	}
	var nodeRollbackErr error
	if rollback && checkpoint.NodeAgent.ClusterUID != "" {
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
	err := wait.PollUntilContextCancel(health, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		if err := e.CheckLease(ctx); err != nil {
			return false, err
		}
		deployment, err := e.Deployments.Get(ctx, checkpoint.Deployment.Name, metav1.GetOptions{})
		if err != nil {
			if TemporaryAPIError(err) {
				return false, nil
			}
			return false, err
		}
		return DeploymentAtTarget(deployment, checkpoint.Deployment, to)
	})
	if err != nil {
		return fmt.Errorf("wait for cluster Agent rollout: %w", err)
	}
	if checkpoint.NodeAgent.ClusterUID == "" {
		return nil
	}
	if !rollback {
		if err := setNodeImage(health); err != nil {
			return err
		}
	}
	return e.NodeAgents.WaitReady(health, checkpoint.NodeAgent, nodeImage)
}
