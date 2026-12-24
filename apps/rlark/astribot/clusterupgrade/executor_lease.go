package clusterupgrade

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// executorLease is the member Lease held by one verified executor Pod. read
// re-verifies that Pod and its Job.
type executorLease struct {
	guard *Guard
	work  context.Context
	job   *batchv1.Job
	read  func(context.Context) (*corev1.Pod, *batchv1.Job, error)
}

// acquireExecutorLease waits for an earlier Pod of the same Job to hand over
// the Lease. On timeout it reports the last real error instead of the deadline.
func acquireExecutorLease(ctx context.Context, member kubernetes.Interface, childUID string, read func(context.Context) (*corev1.Pod, *batchv1.Job, error)) (*executorLease, error) {
	lease := &executorLease{read: read}
	holder := "upgrade-job/" + childUID
	var lastErr error
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, time.Duration(executorHandoffSeconds)*time.Second, true, func(call context.Context) (bool, error) {
		pod, job, err := read(call)
		if err != nil {
			lastErr = err
			if TemporaryAPIError(err) {
				return false, nil
			}
			return false, err
		}
		lease.job = job
		// The guard belongs to the Job lifetime, not the polling deadline.
		lease.guard, lease.work, err = Acquire(ctx, member.CoordinationV1().Leases(Namespace), holder, leaseExecutor(pod),
			func(call context.Context, previousHolder, executor string) (bool, error) {
				return ExecutorExited(call, member, previousHolder, executor, holder, string(job.UID))
			})
		lastErr = err
		var conflict *LeaseConflict
		if (errors.As(err, &conflict) && conflict.Holder == holder) || apierrors.IsConflict(err) || TemporaryAPIError(err) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) && lastErr != nil {
		err = lastErr
	}
	return lease, err
}

// check fences each write. A force-deleted Pod can still have a running
// process, so its original live Pod and Job must exist besides the Lease.
func (l *executorLease) check(ctx context.Context) error {
	if _, _, err := l.read(ctx); err != nil {
		if apierrors.IsNotFound(err) || errors.Is(err, ErrUnverifiedExecutor) {
			return errors.Join(ErrExecutorInterrupted, err)
		}
		return err
	}
	return l.guard.Check(ctx)
}

func (l *executorLease) release(ctx context.Context, message string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := l.guard.Release(cleanup); err != nil {
		log.FromContext(ctx).Error(err, message)
	}
}

// ExecutorExited lets a new holder take over an expired Lease. The Lease keeps
// the exact old Pod identity; the old Job must also be unable to launch another
// writer. A release passes an empty holder and jobUID.
func ExecutorExited(ctx context.Context, member kubernetes.Interface, previousHolder, previous, holder, jobUID string) (bool, error) {
	parts := strings.Split(previous, "/")
	child, ok := strings.CutPrefix(previousHolder, "upgrade-job/")
	if !ok || child == "" || len(parts) < 2 || len(parts) > 3 || slices.Contains(parts, "") {
		return false, nil
	}
	podUID := types.UID(parts[1])
	// A two-part "pod/uid" executor predates Job UIDs in the Lease. Its
	// branches stay while a member may still hold such a Lease.
	var originalJobUID string
	if len(parts) == 3 {
		originalJobUID = parts[2]
	}
	old, err := member.CoreV1().Pods(Namespace).Get(ctx, parts[0], metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	names := []string{JobName(child), LockedStockJobName(child)}
	if err == nil && old.UID == podUID {
		if originalJobUID, names, ok = podProvesJob(old, names, originalJobUID); !ok {
			return false, nil
		}
	}
	job, unique, err := identifyJob(ctx, member, names, child, podUID, originalJobUID)
	if err != nil || !unique {
		return false, err
	}
	if job == nil {
		// A proven original Job UID no longer exists. Without UID
		// evidence, keep the Lease untouched.
		return originalJobUID != "", nil
	}
	if previousHolder == holder && string(job.UID) == jobUID && job.DeletionTimestamp == nil {
		return true, nil
	}
	return JobTerminal(job), nil
}

// podProvesJob binds a still-present, finished old Pod to its controlling Job
// and returns that Job's UID and name.
func podProvesJob(old *corev1.Pod, names []string, originalJobUID string) (string, []string, bool) {
	owner := metav1.GetControllerOf(old)
	ownedByUpgradeJob := owner != nil && slices.Contains(names, owner.Name) &&
		owner.Kind == "Job" && owner.APIVersion == batchv1.SchemeGroupVersion.String()
	if !ownedByUpgradeJob || (originalJobUID != "" && string(owner.UID) != originalJobUID) {
		return "", nil, false
	}
	finished := old.Status.Phase == corev1.PodSucceeded || old.Status.Phase == corev1.PodFailed
	return string(owner.UID), []string{owner.Name}, finished
}

// identifyJob finds the one executor Job of child matching the original Job
// UID or, for a two-part executor, accounting for the old Pod UID. unique is
// false when a candidate carries another child's label or two candidates match.
func identifyJob(ctx context.Context, member kubernetes.Interface, names []string, child string, podUID types.UID, originalJobUID string) (identified *batchv1.Job, unique bool, err error) {
	for _, name := range names {
		job, err := member.BatchV1().Jobs(Namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if originalJobUID != "" && string(job.UID) != originalJobUID {
			continue
		}
		if originalJobUID == "" {
			// Only controller accounting for the exact old Pod UID can bind
			// a missing two-part executor's Pod to this Job.
			pods := job.Status.UncountedTerminatedPods
			if pods == nil || (!slices.Contains(pods.Succeeded, podUID) && !slices.Contains(pods.Failed, podUID)) {
				continue
			}
		}
		if job.Labels[ChildUIDLabel] != child || identified != nil {
			return nil, false, nil
		}
		identified = job
	}
	return identified, true, nil
}

// JobTerminal: the Job has completed or failed for good.
func JobTerminal(job *batchv1.Job) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Status == corev1.ConditionTrue && (condition.Type == batchv1.JobComplete || condition.Type == batchv1.JobFailed) {
			return true
		}
	}
	return false
}
