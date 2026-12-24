package imageupgrade

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/nodeimage"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	apps "k8s.io/client-go/kubernetes/typed/apps/v1"
)

// Checkpoint identifies one immutable upgrade attempt. The actual Job must
// persist it before changing either workload so a replacement can resume.
type Checkpoint struct {
	clusterupgrade.ImagePlan
	Deployment  DeploymentTarget
	NodeAgent   nodeimage.NodeAgentTarget
	RollingBack bool
	Completed   bool
}

// NodeAgentImages is the restricted management-plane adapter for the
// Cluster.spec.nodeAgents.image declaration. It must fence writes by Cluster UID.
type NodeAgentImages interface {
	Read(context.Context) (nodeimage.NodeAgentTarget, error)
	// Apply declares the attempt's target image and Restore the snapshot's own.
	// Both check the member Lease right before they write.
	Apply(ctx context.Context, snapshot nodeimage.NodeAgentTarget) error
	Restore(ctx context.Context, snapshot nodeimage.NodeAgentTarget) error
	WaitReady(context.Context, nodeimage.NodeAgentTarget, string) error
}

// noNodeAgents is the adapter of a member without managed node Agents.
type noNodeAgents struct{}

func (noNodeAgents) Read(context.Context) (nodeimage.NodeAgentTarget, error) {
	return nodeimage.NodeAgentTarget{}, nil
}
func (noNodeAgents) Apply(context.Context, nodeimage.NodeAgentTarget) error             { return nil }
func (noNodeAgents) Restore(context.Context, nodeimage.NodeAgentTarget) error           { return nil }
func (noNodeAgents) WaitReady(context.Context, nodeimage.NodeAgentTarget, string) error { return nil }

type Executor struct {
	Deployments        apps.DeploymentInterface
	ExpectedDeployment string
	NodeAgents         NodeAgentImages
	Checkpoints        ConfigMapCheckpoint
	HealthTimeout      time.Duration
	CheckLease         func(context.Context) error
}

// Run marks as final what went wrong in a rollout or a rollback. Any other outage of the member API leaves the
// attempt to the Job's next Pod.
func (e Executor) Run(ctx context.Context, plan clusterupgrade.ImagePlan, autoRollback bool) error {
	checkpoint, err := e.openCheckpoint(ctx, plan)
	if err != nil {
		return err
	}
	switch {
	case checkpoint.RollingBack:
		return e.rollback(ctx, checkpoint, nil)
	case checkpoint.Completed:
		return e.verifyCompleted(ctx, checkpoint)
	}
	err = e.upgrade(ctx, checkpoint)
	if err == nil {
		checkpoint.Completed = true
		if err := e.saveCheckpoint(ctx, checkpoint); err != nil {
			// Not final: the rollout has converged, and the same Job may verify and record it again.
			return fmt.Errorf("record completed upgrade: %w", err)
		}
		return nil
	}
	if memberlease.Interrupted(ctx, err) || !autoRollback {
		return errors.Join(memberlease.ErrFinal, err)
	}
	checkpoint.RollingBack = true
	if saveErr := e.saveCheckpoint(ctx, checkpoint); saveErr != nil {
		return errors.Join(memberlease.ErrFinal, err, clusterupgrade.ErrRollbackFailed, saveErr)
	}
	return e.rollback(ctx, checkpoint, err)
}

// openCheckpoint is the checkpoint that an earlier Pod of this Job left, or a new one.
func (e Executor) openCheckpoint(ctx context.Context, plan clusterupgrade.ImagePlan) (Checkpoint, error) {
	saved, err := memberlease.ReadMemberAPI(ctx, e.Checkpoints.Load)
	if err != nil {
		return Checkpoint{}, fmt.Errorf("load upgrade checkpoint: %w", err)
	}
	if saved == nil {
		return e.newCheckpoint(ctx, plan)
	}
	if saved.ImagePlan != plan || saved.Deployment.Name != e.ExpectedDeployment {
		return Checkpoint{}, errors.New("upgrade request differs from the persisted checkpoint")
	}
	return *saved, nil
}

// newCheckpoint records the live baseline before the first write.
func (e Executor) newCheckpoint(ctx context.Context, plan clusterupgrade.ImagePlan) (Checkpoint, error) {
	deployment, err := memberlease.ReadMemberAPI(ctx, func(call context.Context) (DeploymentTarget, error) {
		return ReadDeploymentTarget(call, e.Deployments)
	})
	if err != nil {
		return Checkpoint{}, err
	}
	if e.ExpectedDeployment != deployment.Name {
		return Checkpoint{}, clusterupgrade.ErrTargetChanged
	}
	nodes, err := memberlease.ReadMemberAPI(ctx, e.NodeAgents.Read)
	if err != nil {
		return Checkpoint{}, err
	}
	checkpoint := Checkpoint{ImagePlan: plan, Deployment: deployment, NodeAgent: nodes}
	if err := e.saveCheckpoint(ctx, checkpoint); err != nil {
		return Checkpoint{}, fmt.Errorf("persist upgrade checkpoint: %w", err)
	}
	return checkpoint, nil
}

// verifyCompleted lets a replacement Pod confirm a recorded completion
// without writing again.
func (e Executor) verifyCompleted(ctx context.Context, checkpoint Checkpoint) error {
	deployment, err := memberlease.ReadMemberAPI(ctx, func(call context.Context) (*appsv1.Deployment, error) {
		return e.Deployments.Get(call, checkpoint.Deployment.Name, metav1.GetOptions{})
	})
	if err != nil {
		return err
	}
	if ready, err := DeploymentAtTarget(deployment, checkpoint.Deployment, checkpoint.Target); err != nil || !ready {
		return clusterupgrade.ErrTargetChanged
	}
	health, cancel := context.WithTimeout(ctx, e.HealthTimeout)
	defer cancel()
	if err := e.NodeAgents.WaitReady(health, checkpoint.NodeAgent, checkpoint.NodeImage); err != nil {
		return errors.Join(memberlease.ErrFinal, err)
	}
	return nil
}

func (e Executor) saveCheckpoint(ctx context.Context, checkpoint Checkpoint) error {
	return memberlease.RetryMemberAPI(ctx, func(call context.Context) error {
		return e.Checkpoints.Save(call, checkpoint)
	})
}

func (e Executor) rollback(ctx context.Context, checkpoint Checkpoint, upgradeErr error) error {
	if err := e.restore(ctx, checkpoint); err != nil {
		return errors.Join(memberlease.ErrFinal, clusterupgrade.ErrRollbackFailed, upgradeErr, err)
	}
	return errors.Join(memberlease.ErrFinal, clusterupgrade.ErrRolledBack, upgradeErr)
}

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
	apply := func(call context.Context) error { return e.NodeAgents.Apply(call, nodes) }
	if err := memberlease.RetryMemberAPI(health, apply); err != nil {
		return err
	}
	return e.NodeAgents.WaitReady(health, nodes, checkpoint.NodeImage)
}

// restore returns both workloads to the checkpoint's baseline. The managed
// declaration goes first and does not wait for the Deployment: a degraded
// cluster Agent must not prevent the node image rollback, nor the reverse.
func (e Executor) restore(ctx context.Context, checkpoint Checkpoint) error {
	deployment, nodes := checkpoint.Deployment, checkpoint.NodeAgent
	nodeErr := memberlease.RetryMemberAPI(ctx, func(call context.Context) error {
		return e.NodeAgents.Restore(call, nodes)
	})
	deploymentErr := e.writeDeployment(ctx, deployment, checkpoint.Target, deployment.Before)
	if err := errors.Join(nodeErr, deploymentErr); err != nil {
		return err
	}
	health, cancel := context.WithTimeout(ctx, e.HealthTimeout)
	defer cancel()
	if err := e.waitDeployment(health, deployment, deployment.Before); err != nil {
		return err
	}
	return e.NodeAgents.WaitReady(health, nodes, nodes.Before)
}

func (e Executor) writeDeployment(ctx context.Context, target DeploymentTarget, from, to clusterupgrade.Images) error {
	return memberlease.RetryMemberAPI(ctx, func(call context.Context) error {
		return e.replaceImages(call, target, from, to)
	})
}

func (e Executor) waitDeployment(ctx context.Context, target DeploymentTarget, images clusterupgrade.Images) error {
	err := wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		if err := memberlease.RetryMemberAPI(ctx, e.CheckLease); err != nil {
			return false, err
		}
		deployment, err := e.Deployments.Get(ctx, target.Name, metav1.GetOptions{})
		if memberlease.TemporaryAPIError(err) {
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
