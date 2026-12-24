// Package imageupgrade changes only the images of a member's cluster Agent and managed node Agents.
package imageupgrade

import (
	"context"
	"errors"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/nodeimage"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type Request struct {
	memberlease.ExecutorIdentity
	Mode, Cluster, Deployment string
	DeployConfig              string
	AutoRollback              bool
	HealthTimeout             time.Duration
}

// Run executes the mode approved by the member policy.
func Run(ctx context.Context, member kubernetes.Interface, reader client.Reader, request Request) error {
	policy, err := clusterupgrade.ResolveJobPolicy(ctx, reader)
	if err != nil {
		return memberlease.ExecutorInterrupted(ctx, err)
	}
	if policy == nil || policy.Deployment != request.Deployment || policy.Mode != request.Mode {
		return errors.New("no matching image-only upgrade executor policy")
	}
	plan, err := clusterupgrade.ParseImagePlan(request.DeployConfig, request.Mode)
	if err != nil {
		return err
	}
	lease, err := memberlease.AcquireExecutorLease(ctx, member, request.ExecutorIdentity, policy.Executor(request.ChildUID))
	if err != nil {
		return err
	}
	return lease.Finish(runAttempt(lease, reader, policy.Broker, request, plan), "release member upgrade lease")
}

func runAttempt(lease *memberlease.ExecutorLease, reader client.Reader, trust clusterupgrade.BrokerTrust,
	request Request, plan clusterupgrade.ImagePlan) error {
	checkpoints := ConfigMapCheckpoint{
		ConfigMaps: lease.Member.CoreV1().ConfigMaps(apis.Namespace),
		JobUID:     request.ChildUID, CheckLease: lease.Check,
	}
	// Under the held Lease, topology and grants are rechecked on every recovery.
	nodes, err := memberlease.ReadMemberAPI(lease.Work, func(call context.Context) (NodeAgentImages, error) {
		if request.Mode == clusterupgrade.ClusterOnlyMode {
			return noNodeAgents{}, clusterupgrade.ValidateClusterOnly(call, reader)
		}
		saved, err := checkpoints.Load(call)
		if err != nil {
			return nil, err
		}
		broker := nodeimage.NewClient(trust, request.Cluster, request.ExecutorIdentity, plan, lease.Check)
		if saved != nil {
			err = broker.VerifyRecovery(call, saved.NodeAgent, saved.RollingBack)
		}
		return broker, err
	})
	if err != nil {
		return err
	}
	executor := Executor{
		Deployments: lease.Member.AppsV1().Deployments(apis.Namespace), ExpectedDeployment: request.Deployment,
		HealthTimeout: request.HealthTimeout, Checkpoints: checkpoints, NodeAgents: nodes, CheckLease: lease.Check,
	}
	return executor.Run(lease.Work, plan, request.AutoRollback)
}
