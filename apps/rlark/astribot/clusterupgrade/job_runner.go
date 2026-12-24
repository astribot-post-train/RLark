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

// ImageAttempt is a request that the member policy approved, under the held Lease.
type ImageAttempt struct {
	JobRequest
	Plan        ImagePlan
	Broker      BrokerTrust
	Checkpoints ConfigMapCheckpoint
}

// ConnectNodeImages returns the node Agent adapter of a managed attempt, once a
// resumed one has proven that its grant still stands.
type ConnectNodeImages func(context.Context, ImageAttempt) (NodeAgentImages, error)

// RunImageJob executes the mode approved by the member policy.
func RunImageJob(ctx context.Context, member kubernetes.Interface, reader client.Reader, request JobRequest,
	connect ConnectNodeImages) error {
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
	approved := imageOnlyExecutor(request.ChildUID, policy.ExecutorImage)
	lease, err := acquireExecutorLease(ctx, member, request.ExecutorIdentity, approved)
	if err != nil {
		return err
	}
	err = runImageAttempt(lease, reader, ImageAttempt{
		JobRequest: request, Plan: plan, Broker: policy.Broker,
		Checkpoints: ConfigMapCheckpoint{
			ConfigMaps: member.CoreV1().ConfigMaps(Namespace), JobUID: request.ChildUID, CheckLease: lease.Check,
		},
	}, connect)
	cause := context.Cause(lease.work)
	if lease.Finish(lease.work, err, "release member upgrade lease") {
		return errors.Join(err, ErrExecutorInterrupted, cause)
	}
	return err
}

func runImageAttempt(lease *executorLease, reader client.Reader, attempt ImageAttempt, connect ConnectNodeImages) error {
	nodes, err := readMemberAPI(lease.work, func(call context.Context) (NodeAgentImages, error) {
		// Under the held Lease, topology and grants are rechecked on every recovery.
		if attempt.Mode == ClusterOnlyMode {
			return noNodeAgents{}, ValidateClusterOnly(call, reader)
		}
		return connect(call, attempt)
	})
	if err != nil {
		return executorInterrupted(lease.work, err)
	}
	executor := Executor{
		Deployments: lease.member.AppsV1().Deployments(Namespace), ExpectedDeployment: attempt.Deployment,
		HealthTimeout: attempt.HealthTimeout, Checkpoints: attempt.Checkpoints, NodeAgents: nodes,
	}
	return executor.Run(lease.work, attempt.Plan, attempt.AutoRollback)
}
