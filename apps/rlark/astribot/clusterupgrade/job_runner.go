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

func runImageJob(ctx context.Context, member kubernetes.Interface, reader client.Reader, request JobRequest) error {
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
	attempt := imageAttempt{member: member, reader: reader, request: request, policy: policy, target: target, nodeImage: nodeImage}
	if err := attempt.verifyExecutor(ctx); err != nil {
		return executorInterrupted(ctx, err)
	}
	lease, err := acquireExecutorLease(ctx, member, request.ChildUID, func(ctx context.Context) (*corev1.Pod, *batchv1.Job, error) {
		return readExecutor(ctx, member, request.ExecutorIdentity)
	})
	if err != nil {
		return fmt.Errorf("acquire upgrade executor lease: %w", err)
	}
	err = attempt.run(lease)
	if Interrupted(lease.work, err) {
		// The Lease stays held for the Job's next Pod.
		err = errors.Join(err, ErrExecutorInterrupted, context.Cause(lease.work))
		lease.guard.stopRenewing()
		return err
	}
	lease.release(ctx, "release member upgrade lease")
	return err
}

// imageAttempt is one Pod's run of an image-only request under the member policy.
type imageAttempt struct {
	member    kubernetes.Interface
	reader    client.Reader
	request   JobRequest
	policy    *JobPolicy
	target    Images
	nodeImage string
}

// verifyExecutor refuses, before the member Lease is taken, a Pod that the
// policy does not trust and a topology that cluster-only mode cannot upgrade.
func (a imageAttempt) verifyExecutor(ctx context.Context) error {
	pod, _, err := readExecutor(ctx, a.member, a.request.ExecutorIdentity)
	if err != nil {
		return err
	}
	if executorImage(pod) != a.policy.ExecutorImage {
		return errUntrustedImage
	}
	if a.policy.Mode == ClusterOnlyMode {
		return ValidateClusterOnly(ctx, a.reader)
	}
	return nil
}

func (a imageAttempt) run(lease *executorLease) error {
	checkpoint := ConfigMapCheckpoint{ConfigMaps: a.member.CoreV1().ConfigMaps(Namespace), JobUID: a.request.ChildUID, CheckLease: lease.Check}
	nodes, err := readMemberAPI(lease.work, func(call context.Context) (NodeAgentImages, error) {
		return a.nodeAgentImages(call, checkpoint)
	})
	if err != nil {
		return executorInterrupted(lease.work, err)
	}
	executor := Executor{
		Deployments: a.member.AppsV1().Deployments(Namespace), ExpectedDeployment: a.request.Deployment,
		HealthTimeout: a.request.HealthTimeout, Checkpoints: checkpoint, CheckLease: lease.Check, NodeAgents: nodes,
	}
	return executor.Run(lease.work, a.target, a.nodeImage, a.request.AutoRollback)
}

// nodeAgentImages is the mode's node Agent adapter. Under the held Lease,
// topology and grants are rechecked on every recovery.
func (a imageAttempt) nodeAgentImages(ctx context.Context, checkpoint ConfigMapCheckpoint) (NodeAgentImages, error) {
	if a.policy.Mode == ClusterOnlyMode {
		return clusterOnlyNodeImages{}, ValidateClusterOnly(ctx, a.reader)
	}
	broker := &brokerNodeImages{
		broker: a.policy.broker, cluster: a.request.Cluster, identity: a.request.ExecutorIdentity,
		target: a.nodeImage, deployment: a.target, token: readBrokerToken,
	}
	return broker, broker.verifyRecovery(ctx, checkpoint)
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
