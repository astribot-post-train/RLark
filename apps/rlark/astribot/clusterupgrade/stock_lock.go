package clusterupgrade

import (
	"context"
	"errors"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	core "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const StockStateName = "rlark-state"
const StockAttemptKey = "upgrade-attempt-uid"

type LockedStock struct {
	Context           context.Context
	Check             func(context.Context) error
	Release           func()
	state             core.ConfigMapInterface
	childUID, image   string
	jobUID, podUID    string
	mutationRecorded  bool
	beforeMutation    func(context.Context) error
	previousJobExited func(context.Context, stockCheckpoint) (bool, error)
	stop              func()
}

func (s *LockedStock) ReadState(ctx context.Context) (*corev1.ConfigMap, error) {
	return s.state.Get(ctx, StockStateName, metav1.GetOptions{})
}

// HoldStockInCluster acquires the same member Lease as rlarkctl release.
// The old upstream image cannot opt itself in: the member policy pins the
// actual executor digest, and the stock Job and Pod identities are verified.
func HoldStockInCluster(ctx context.Context, identity ExecutorIdentity) (*LockedStock, error) {
	member, reader, err := inClusterClients()
	if err != nil {
		return nil, err
	}
	return holdStock(ctx, member, reader, identity)
}

func holdStock(ctx context.Context, member kubernetes.Interface, reader client.Reader, identity ExecutorIdentity) (*LockedStock, error) {
	if identity.ChildUID == "" || identity.PodName == "" || identity.PodUID == "" {
		return nil, ErrUnverifiedExecutor
	}
	var policy *JobPolicy
	if err := retryMemberAPI(ctx, func(call context.Context) error {
		var err error
		policy, err = ResolveJobPolicy(call, reader)
		return err
	}); err != nil {
		return nil, executorInterrupted(ctx, err)
	}
	if policy == nil || policy.Mode != DriverStock {
		return nil, errors.New("member has no enabled locked-stock upgrade policy")
	}
	lease, err := acquireExecutorLease(ctx, member, identity.ChildUID, func(ctx context.Context) (*corev1.Pod, *batchv1.Job, error) {
		pod, job, err := readOwnedExecutorJob(ctx, member, identity, LockedStockJobName(identity.ChildUID), StockJobServiceAccount)
		if err == nil && executorImage(pod) != policy.ExecutorImage {
			return nil, nil, ErrUnverifiedExecutor
		}
		return pod, job, err
	})
	if err != nil {
		return nil, executorInterrupted(ctx, err)
	}
	return &LockedStock{
		Context:           lease.work,
		Check:             lease.check,
		Release:           func() { lease.release(ctx, "release stock member upgrade lease") },
		state:             member.CoreV1().ConfigMaps(Namespace),
		childUID:          identity.ChildUID,
		image:             policy.ExecutorImage,
		jobUID:            string(lease.job.UID),
		podUID:            identity.PodUID,
		mutationRecorded:  lease.guard.stockMutationRecorded,
		beforeMutation:    lease.guard.recordStockMutation,
		previousJobExited: previousStockJobExited(member),
		stop:              lease.guard.stopRenewing,
	}, nil
}

// previousStockJobExited reports whether the stock Job of a saved attempt is
// gone, replaced, or terminal, so it can no longer write.
func previousStockJobExited(member kubernetes.Interface) func(context.Context, stockCheckpoint) (bool, error) {
	return func(ctx context.Context, saved stockCheckpoint) (bool, error) {
		old, err := member.BatchV1().Jobs(Namespace).Get(ctx, LockedStockJobName(saved.ChildUID), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if string(old.UID) != saved.JobUID {
			return true, nil
		}
		return old.Labels[ChildUIDLabel] == saved.ChildUID && upgradeJobTerminal(old), nil
	}
}
