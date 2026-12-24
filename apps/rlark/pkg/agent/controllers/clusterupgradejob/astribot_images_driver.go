package clusterupgradejob

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/imageupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/nodeimage"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// imagesDriver only changes the Agents' images. The Job reads its rollback baseline from the live objects and leaves a
// checkpoint of its own; rlark-state is neither read nor written.
type imagesDriver struct {
	*policyDriver
	management client.Reader
}

func (*imagesDriver) StateStore() StateStore { return noState{} }

func (d *imagesDriver) StartUpgrade(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, rollbackImage, configRef string) (string, error) {
	job := d.policyJob(child, rollbackImage, configRef)
	clusterupgrade.ConfigureExecutor(job, d.policy, string(child.UID), child.Name, d.managementCluster)
	return d.startJob(ctx, job)
}

// CheckJobResult judges an attempt whose Job is gone by its checkpoint: there is no recorded state to look at.
func (d *imagesDriver) CheckJobResult(ctx context.Context, jobName string) (*JobResult, error) {
	result, err := d.policyDriver.CheckJobResult(ctx, jobName)
	if err != nil || result.Status != JobStatusNotFound {
		return result, err
	}
	log.FromContext(ctx).Info("upgrade job not found, determining result from spec image", "name", d.child.Name)
	completed, err := d.completedByCheckpoint(ctx)
	if err != nil {
		return nil, err
	}
	if completed {
		return &JobResult{Status: JobStatusSucceeded}, nil
	}
	return &JobResult{
		Status: JobStatusFailed, ExitCode: -1,
		Message: "the upgrade Job disappeared and its outcome could not be verified for this attempt",
	}, nil
}

// completedByCheckpoint checks the checkpoint the Job left against the live objects.
func (d *imagesDriver) completedByCheckpoint(ctx context.Context) (bool, error) {
	var object corev1.ConfigMap
	if err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: imageupgrade.CheckpointConfigMap}, &object); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	checkpoint, found, err := imageupgrade.ReadCheckpoint(&object, string(d.child.UID))
	if err != nil {
		return false, fmt.Errorf("read upgrade checkpoint: %w", err)
	}
	if !found || !recordsCompletion(checkpoint, d.child) {
		return false, nil
	}
	var deployment appsv1.Deployment
	if err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: checkpoint.Deployment.Name}, &deployment); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	ready, err := imageupgrade.DeploymentAtTarget(&deployment, checkpoint.Deployment, checkpoint.Target)
	if errors.Is(err, clusterupgrade.ErrTargetChanged) {
		return false, nil
	}
	if !ready || err != nil || !changedNodeAgents(checkpoint) {
		return ready, err
	}
	return d.nodeAgentsCompleted(ctx, checkpoint)
}

// changedNodeAgents reports whether the attempt also changed the managed node Agents' image.
func changedNodeAgents(checkpoint imageupgrade.Checkpoint) bool {
	return checkpoint.NodeAgent.ClusterUID != ""
}

// recordsCompletion reports whether the attempt's checkpoint says that it finished without rolling back and, when it
// changed the cluster Agent alone, that it installed the requested images.
func recordsCompletion(checkpoint imageupgrade.Checkpoint, child *rlarkv1alpha1.ClusterUpgradeJob) bool {
	if !checkpoint.Completed || checkpoint.RollingBack {
		return false
	}
	if changedNodeAgents(checkpoint) {
		return true
	}
	plan, err := clusterupgrade.ParseImagePlan(child.Spec.ConfigPatch, clusterupgrade.ClusterOnlyMode)
	return err == nil && checkpoint.ImagePlan == plan
}

func (d *imagesDriver) nodeAgentsCompleted(ctx context.Context, checkpoint imageupgrade.Checkpoint) (bool, error) {
	var cluster rlarkv1alpha1.Cluster
	if err := d.management.Get(ctx, client.ObjectKey{Name: d.managementCluster}, &cluster); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	var daemonSet appsv1.DaemonSet
	if err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: nodeagent.Name}, &daemonSet); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return nodeimage.VerifyCompletion(&cluster, &daemonSet, d.child, checkpoint.ImagePlan, checkpoint.NodeAgent), nil
}

// noState stands for an rlark-state that an attempt has no part in.
type noState struct{}

func (noState) Get(context.Context) (*ClusterState, error) { return &ClusterState{}, nil }

func (noState) Save(context.Context, *ClusterState) error { return nil }
