package clusterupgrade

import (
	"context"
	"errors"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const StockStateName = "rlark-state"
const StockAttemptKey = "upgrade-attempt-uid"

// LockedStock is a stock upgrade attempt that holds the member Lease.
type LockedStock struct {
	*executorLease
	member                  kubernetes.Interface
	childUID, podUID, image string
}

func (s *LockedStock) readState(ctx context.Context) (*corev1.ConfigMap, error) {
	return s.member.CoreV1().ConfigMaps(Namespace).Get(ctx, StockStateName, metav1.GetOptions{})
}

// Finish releases the Lease, or keeps it for the Job's next Pod when the attempt was interrupted.
func (s *LockedStock) Finish(ctx context.Context, err error) (interrupted bool) {
	return s.finish(ctx, err, "release stock member upgrade lease")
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
	policy, err := readMemberAPI(ctx, func(call context.Context) (*JobPolicy, error) { return ResolveJobPolicy(call, reader) })
	if err != nil {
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
		executorLease: lease, member: member,
		childUID: identity.ChildUID, podUID: identity.PodUID, image: policy.ExecutorImage,
	}, nil
}

// previousJobExited reports whether the stock Job of a saved attempt is
// gone, replaced, or terminal, so it can no longer write.
func (s *LockedStock) previousJobExited(ctx context.Context, saved stockCheckpoint) (bool, error) {
	old, err := s.member.BatchV1().Jobs(Namespace).Get(ctx, LockedStockJobName(saved.ChildUID), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if string(old.UID) != saved.JobUID {
		return true, nil
	}
	return old.Labels[ChildUIDLabel] == saved.ChildUID && JobTerminal(old), nil
}
