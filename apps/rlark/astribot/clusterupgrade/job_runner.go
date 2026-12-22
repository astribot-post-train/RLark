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

// ErrExecutorInterrupted is retryable by the same Job. It denotes a Pod
// being removed or replaced while an upgrade is in progress.
var ErrExecutorInterrupted = errors.New("upgrade executor Pod was interrupted")

type JobRequest struct {
	JobUID, PodName, PodUID, Deployment string
	DeployConfig                        string
	Mode, Cluster, ChildName            string
	AutoRollback                        bool
	HealthTimeout                       time.Duration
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
	if request.JobUID == "" || request.PodName == "" || request.PodUID == "" || request.Deployment == "" || request.HealthTimeout <= 0 {
		return errors.New("invalid image-only upgrade executor identity or timeout")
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
	identity := ExecutorIdentity{ChildUID: request.JobUID, ChildName: request.ChildName, PodName: request.PodName, PodUID: request.PodUID}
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
		leaseLost := errors.Is(result, ErrLeaseLost) || errors.Is(context.Cause(lease.work), ErrLeaseLost)
		interrupted := ctx.Err() != nil || errors.Is(result, ErrExecutorInterrupted) || leaseLost
		if interrupted {
			result = errors.Join(result, ErrExecutorInterrupted, context.Cause(lease.work))
			lease.guard.stopRenewing()
			return
		}
		lease.release(ctx, "release member upgrade lease")
	}()
	checkpoint := ConfigMapCheckpoint{ConfigMaps: member.CoreV1().ConfigMaps(Namespace), JobUID: request.JobUID, CheckLease: lease.check}
	var nodes NodeAgentImages
	if err := retryMemberAPI(lease.work, func(call context.Context) (err error) {
		nodes, err = nodeAgentImages(call, reader, policy, request.Cluster, identity, target, nodeImage, checkpoint)
		return err
	}); err != nil {
		return executorInterrupted(lease.work, err)
	}
	executor := Executor{
		Deployments: member.AppsV1().Deployments(Namespace), ExpectedDeployment: request.Deployment,
		HealthTimeout: request.HealthTimeout, Checkpoints: checkpoint, CheckLease: lease.check, NodeAgents: nodes,
	}
	return executor.Run(lease.work, target, nodeImage, request.AutoRollback)
}

// nodeAgentImages returns the node Agent adapter of the policy's mode. It runs
// under the held Lease, so topology and grants are rechecked on every recovery.
func nodeAgentImages(ctx context.Context, reader client.Reader, policy *JobPolicy, cluster string, identity ExecutorIdentity, target Images, nodeImage string, checkpoint ConfigMapCheckpoint) (NodeAgentImages, error) {
	if policy.Mode != ManagedNodeMode {
		return clusterOnlyNodeImages{reader: reader}, ValidateClusterOnly(ctx, reader)
	}
	if cluster == "" {
		return nil, errors.New("managed node upgrade requires the member cluster identity")
	}
	httpClient, err := brokerTLSClient(policy.BrokerOrigin, policy.BrokerCA)
	if err != nil {
		return nil, err
	}
	adapter, err := NewBrokerNodeImages(policy.BrokerOrigin, cluster, nodeImage, target, identity, readBrokerToken, httpClient)
	if err != nil {
		return nil, err
	}
	saved, exists, err := checkpoint.Load(ctx)
	if err != nil || !exists {
		return adapter, err
	}
	// A replacement Pod must prove the original grant still exists before it
	// can perform any further Deployment writes.
	grant, err := adapter.call(ctx, ReadNodeImage)
	if err != nil {
		return nil, err
	}
	if !matchesNodeSnapshot(grant, saved.NodeAgent) || (grant.Phase == NodeImageRolledBack && !saved.RollingBack) {
		return nil, ErrNodeImageGrant
	}
	return adapter, nil
}

type clusterOnlyNodeImages struct{ reader client.Reader }

func (n clusterOnlyNodeImages) Read(ctx context.Context) (NodeAgentTarget, error) {
	return NodeAgentTarget{}, ValidateClusterOnly(ctx, n.reader)
}
func (clusterOnlyNodeImages) CompareAndSet(context.Context, NodeAgentTarget, string, string, bool) error {
	return errors.New("node Agents are outside cluster-only upgrade mode")
}
func (clusterOnlyNodeImages) WaitReady(context.Context, NodeAgentTarget, string) error {
	return errors.New("node Agents are outside cluster-only upgrade mode")
}
