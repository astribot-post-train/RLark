package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type JobRequest struct {
	ExecutorIdentity
	Mode, Cluster, Deployment string
	DeployConfig              string
	AutoRollback              bool
	HealthTimeout             time.Duration
}

// RunInCluster executes the mode approved by the member policy.
func RunInCluster(ctx context.Context, request JobRequest) error {
	member, reader, err := inClusterClients()
	if err != nil {
		return err
	}
	return runImageJob(ctx, member, reader, request)
}

func inClusterClients() (kubernetes.Interface, client.Reader, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, nil, err
	}
	config.Timeout = 15 * time.Second
	member, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, nil, err
	}
	reader, err := client.New(config, client.Options{})
	return member, reader, err
}

func runImageJob(ctx context.Context, member kubernetes.Interface, reader client.Reader, request JobRequest) (result error) {
	if request.HealthTimeout <= 0 {
		return errors.New("invalid image-only upgrade executor timeout")
	}
	policy, err := ResolveJobPolicy(ctx, reader)
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	if policy == nil || policy.Deployment != request.Deployment || policy.Mode != request.Mode {
		return errors.New("no matching image-only upgrade executor policy")
	}
	target, nodeImage, err := parseImagePlan(request.DeployConfig, request.Mode == ManagedNodeMode)
	if err != nil {
		return err
	}
	identity := request.ExecutorIdentity
	pod, _, err := readExecutor(ctx, member, identity)
	if err != nil {
		return executorInterrupted(ctx, err)
	}
	if err := policy.Validate(ctx, reader, executorImage(pod), request.DeployConfig); err != nil {
		return executorInterrupted(ctx, err)
	}
	lease, err := acquireExecutorLease(ctx, member, identity.ChildUID, func(ctx context.Context) (*corev1.Pod, *batchv1.Job, error) {
		return readExecutor(ctx, member, identity)
	})
	if err != nil {
		return fmt.Errorf("acquire upgrade executor lease: %w", err)
	}
	defer func() {
		if Interrupted(lease.work, result) {
			result = errors.Join(result, ErrExecutorInterrupted, context.Cause(lease.work))
			lease.guard.stopRenewing()
			return
		}
		lease.release(ctx, "release member upgrade lease")
	}()
	checkpoint := ConfigMapCheckpoint{ConfigMaps: member.CoreV1().ConfigMaps(Namespace), JobUID: identity.ChildUID, CheckLease: lease.Check}
	broker := &brokerNodeImages{
		broker: policy.broker, cluster: request.Cluster, identity: identity,
		target: nodeImage, deployment: target, token: readBrokerToken,
	}
	// Under the held Lease, topology and grants are rechecked on every recovery.
	nodes, err := readMemberAPI(lease.work, func(call context.Context) (NodeAgentImages, error) {
		if policy.Mode == ManagedNodeMode {
			return broker, broker.verifyRecovery(call, checkpoint)
		}
		return clusterOnlyNodeImages{}, ValidateClusterOnly(call, reader)
	})
	if err != nil {
		return executorInterrupted(lease.work, err)
	}
	executor := Executor{
		Deployments: member.AppsV1().Deployments(Namespace), ExpectedDeployment: request.Deployment,
		HealthTimeout: request.HealthTimeout, Checkpoints: checkpoint, CheckLease: lease.Check, NodeAgents: nodes,
	}
	return executor.Run(lease.work, target, nodeImage, request.AutoRollback)
}

var errClusterOnly = errors.New("node Agents are outside cluster-only upgrade mode")

// clusterOnlyNodeImages is the adapter of a member without managed node Agents.
type clusterOnlyNodeImages struct{}

func (clusterOnlyNodeImages) Read(context.Context) (NodeAgentTarget, error) {
	return NodeAgentTarget{}, nil
}
func (clusterOnlyNodeImages) Apply(context.Context, NodeAgentTarget) error   { return errClusterOnly }
func (clusterOnlyNodeImages) Restore(context.Context, NodeAgentTarget) error { return errClusterOnly }
func (clusterOnlyNodeImages) WaitReady(context.Context, NodeAgentTarget, string) error {
	return errClusterOnly
}
