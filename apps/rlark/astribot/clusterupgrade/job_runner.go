package clusterupgrade

import (
	"context"
	"errors"
	"time"

	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type JobRequest struct {
	ExecutorIdentity
	Mode, Cluster, Deployment string
	DeployConfig              string
	AutoRollback              bool
	HealthTimeout             time.Duration
}

// ConnectNodeImages returns the node Agent adapter of a managed attempt, once a
// resumed one has proven that its grant still stands.
type ConnectNodeImages func(ctx context.Context, broker BrokerTrust, request JobRequest, plan ImagePlan, checkpoint ConfigMapCheckpoint) (NodeAgentImages, error)

// RunImageJob executes the mode approved by the member policy.
func RunImageJob(ctx context.Context, member kubernetes.Interface, reader client.Reader, request JobRequest, connect ConnectNodeImages) error {
	policy, err := ResolveJobPolicy(ctx, reader)
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	if policy == nil || policy.Deployment != request.Deployment || policy.Mode != request.Mode {
		return errors.New("no matching image-only upgrade executor policy")
	}
	plan, err := ParseImagePlan(request.DeployConfig, request.Mode)
	if err != nil {
		return err
	}
	lease, err := acquireExecutorLease(ctx, member, request.ExecutorIdentity, imageOnlyExecutor(request.ChildUID, policy.ExecutorImage))
	if err != nil {
		return err
	}
	err = runImagePlan(lease, reader, *policy, request, plan, connect)
	cause := context.Cause(lease.work)
	if lease.Finish(lease.work, err, "release member upgrade lease") {
		return errors.Join(err, ErrExecutorInterrupted, cause)
	}
	return err
}

func runImagePlan(lease *executorLease, reader client.Reader, policy JobPolicy, request JobRequest, plan ImagePlan, connect ConnectNodeImages) error {
	checkpoint := ConfigMapCheckpoint{ConfigMaps: lease.member.CoreV1().ConfigMaps(Namespace), JobUID: request.ChildUID, CheckLease: lease.Check}
	nodes, err := readMemberAPI(lease.work, func(call context.Context) (NodeAgentImages, error) {
		// Under the held Lease, topology and grants are rechecked on every recovery.
		if policy.Mode == ClusterOnlyMode {
			return noNodeAgents{}, ValidateClusterOnly(call, reader)
		}
		return connect(call, policy.Broker, request, plan, checkpoint)
	})
	if err != nil {
		return executorInterrupted(lease.work, err)
	}
	executor := Executor{
		Deployments: lease.member.AppsV1().Deployments(Namespace), ExpectedDeployment: request.Deployment,
		HealthTimeout: request.HealthTimeout, Checkpoints: checkpoint, CheckLease: lease.Check, NodeAgents: nodes,
	}
	return executor.Run(lease.work, plan, request.AutoRollback)
}
