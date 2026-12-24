// Package imageupgrade changes only the images of a member's cluster Agent and managed node Agents.
package imageupgrade

import (
	"context"
	"errors"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/nodeimage"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Request is what the Agent's Job asks of its executor.
type Request struct {
	clusterupgrade.ExecutorIdentity
	Mode, Cluster, Deployment string
	DeployConfig              string
	AutoRollback              bool
	HealthTimeout             time.Duration
}

// Run executes the mode approved by the member policy.
func Run(ctx context.Context, member kubernetes.Interface, reader client.Reader, request Request) error {
	policy, err := clusterupgrade.ResolveJobPolicy(ctx, reader)
	if err != nil {
		return clusterupgrade.ExecutorInterrupted(ctx, err)
	}
	if policy == nil || policy.Deployment != request.Deployment || policy.Mode != request.Mode {
		return errors.New("no matching image-only upgrade executor policy")
	}
	plan, err := clusterupgrade.ParseImagePlan(request.DeployConfig, request.Mode)
	if err != nil {
		return err
	}
	lease, err := clusterupgrade.AcquireExecutorLease(ctx, member, request.ExecutorIdentity, *policy)
	if err != nil {
		return err
	}
	err = runAttempt(lease, reader, request, plan)
	cause := context.Cause(lease.Work)
	if lease.Finish(lease.Work, err, "release member upgrade lease") {
		return errors.Join(err, clusterupgrade.ErrExecutorInterrupted, cause)
	}
	return err
}

func runAttempt(lease *clusterupgrade.ExecutorLease, reader client.Reader, request Request,
	plan clusterupgrade.ImagePlan) error {
	checkpoints := ConfigMapCheckpoint{
		ConfigMaps: lease.Member.CoreV1().ConfigMaps(clusterupgrade.Namespace),
		JobUID:     request.ChildUID, CheckLease: lease.Check,
	}
	// Under the held Lease, topology and grants are rechecked on every recovery.
	nodes, err := clusterupgrade.ReadMemberAPI(lease.Work, func(call context.Context) (NodeAgentImages, error) {
		if request.Mode == clusterupgrade.ClusterOnlyMode {
			return noNodeAgents{}, clusterupgrade.ValidateClusterOnly(call, reader)
		}
		saved, err := checkpoints.Load(call)
		if err != nil {
			return nil, err
		}
		broker := nodeimage.NewClient(lease.Policy.Broker, request.Cluster, request.ExecutorIdentity, plan, lease.Check)
		if saved != nil {
			err = broker.VerifyRecovery(call, saved.NodeAgent, saved.RollingBack)
		}
		return broker, err
	})
	if err != nil {
		return clusterupgrade.ExecutorInterrupted(lease.Work, err)
	}
	executor := Executor{
		Deployments: lease.Member.AppsV1().Deployments(clusterupgrade.Namespace), ExpectedDeployment: request.Deployment,
		HealthTimeout: request.HealthTimeout, Checkpoints: checkpoints, NodeAgents: nodes,
	}
	return executor.Run(lease.Work, plan, request.AutoRollback)
}
