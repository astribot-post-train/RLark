package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// executorLease is the member Lease held by one verified executor Pod. read
// re-verifies that Pod and its Job.
type executorLease struct {
	member kubernetes.Interface
	guard  *Guard
	work   context.Context
	job    *batchv1.Job
	read   func(context.Context) (*corev1.Pod, *batchv1.Job, error)
}

// acquireExecutorLease verifies the approved executor and waits for an earlier
// Pod of the same Job to hand over the Lease. On timeout it reports the last
// real error instead of the deadline.
func acquireExecutorLease(ctx context.Context, member kubernetes.Interface, identity ExecutorIdentity, approved approvedExecutor) (*executorLease, error) {
	holder := upgradeJobHolder + identity.ChildUID
	lease := &executorLease{member: member, read: func(call context.Context) (*corev1.Pod, *batchv1.Job, error) {
		return readExecutor(call, member, identity, approved)
	}}
	var lastErr error
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, time.Duration(executorHandoffSeconds)*time.Second, true, func(call context.Context) (bool, error) {
		if lastErr = lease.acquire(ctx, call, holder); mayStillAcquire(lastErr, holder) {
			return false, nil
		}
		return lastErr == nil, lastErr
	})
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		err = lastErr
	}
	if err != nil {
		return nil, executorInterrupted(ctx, fmt.Errorf("acquire upgrade executor lease: %w", err))
	}
	return lease, nil
}

// acquire makes one attempt. The guard belongs to the Job lifetime ctx, not to
// call, which ends with the polling.
func (l *executorLease) acquire(ctx, call context.Context, holder string) error {
	pod, job, err := l.read(call)
	if err != nil {
		return err
	}
	l.job = job
	l.guard, l.work, err = Acquire(ctx, l.member.CoordinationV1().Leases(Namespace), holder, leaseExecutor(pod),
		func(call context.Context, previousHolder, executor string) (bool, error) {
			return ExecutorExited(call, l.member, previousHolder, executor, job)
		})
	return err
}

// mayStillAcquire reports a failed attempt that passes by itself: the previous
// Pod of this Job still holds the Lease, or the API refused the call.
func mayStillAcquire(err error, holder string) bool {
	var conflict *LeaseConflict
	heldByThisJob := errors.As(err, &conflict) && conflict.Holder == holder
	return heldByThisJob || apierrors.IsConflict(err) || TemporaryAPIError(err)
}

// Check fences each write. A force-deleted Pod can still have a running
// process, so its original live Pod and Job must exist besides the Lease.
func (l *executorLease) Check(ctx context.Context) error {
	if _, _, err := l.read(ctx); err != nil {
		if apierrors.IsNotFound(err) || errors.Is(err, ErrUnverifiedExecutor) {
			return errors.Join(ErrExecutorInterrupted, err)
		}
		return err
	}
	return l.guard.Check(ctx)
}

// Finish releases the Lease after a final result, and logs message when that
// fails. An interrupted attempt keeps the Lease held for the Job's next Pod.
func (l *executorLease) Finish(ctx context.Context, err error, message string) (interrupted bool) {
	if Interrupted(ctx, err) {
		l.guard.stopRenewing()
		return true
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := l.guard.Release(cleanup); err != nil {
		log.FromContext(ctx).Error(err, message)
	}
	return false
}

// formerExecutor is the Pod, and the Job that started it, which a Lease names as
// its last writer.
type formerExecutor struct{ podName, podUID, jobUID string }

func parseFormerExecutor(value string) (formerExecutor, bool) {
	parts := strings.Split(value, "/")
	if len(parts) != 3 || slices.Contains(parts, "") {
		return formerExecutor{}, false
	}
	return formerExecutor{podName: parts[0], podUID: parts[1], jobUID: parts[2]}, true
}

// ExecutorExited lets a new holder take over an expired Lease. The Lease keeps
// the exact old Pod identity; the old Job must also be unable to launch another
// writer. resuming is the new holder's own Job, nil for a release.
func ExecutorExited(ctx context.Context, member kubernetes.Interface, previousHolder, previousExecutor string, resuming *batchv1.Job) (bool, error) {
	former, parsed := parseFormerExecutor(previousExecutor)
	child, heldByJob := strings.CutPrefix(previousHolder, upgradeJobHolder)
	if !parsed || !heldByJob || child == "" {
		return false, nil
	}
	jobNames := []string{JobName(child), LockedStockJobName(child)}
	stopped, err := formerPodStopped(ctx, member, jobNames, former)
	if err != nil || !stopped {
		return false, err
	}
	job, err := findFormerJob(ctx, member, jobNames, former)
	if err != nil {
		return false, err
	}
	if job == nil {
		// The original Job UID no longer exists.
		return true, nil
	}
	if job.Labels[ChildUIDLabel] != child {
		return false, nil
	}
	sameJobResumes := resuming != nil && resuming.UID == job.UID && job.DeletionTimestamp == nil
	return sameJobResumes || JobTerminal(job), nil
}

// formerPodStopped reports whether the former executor's Pod is gone, or
// finished under the Job that the Lease names.
func formerPodStopped(ctx context.Context, member kubernetes.Interface, jobNames []string, former formerExecutor) (bool, error) {
	pod, err := member.CoreV1().Pods(Namespace).Get(ctx, former.podName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if string(pod.UID) != former.podUID {
		return true, nil
	}
	owner := controllingJob(pod, jobNames...)
	finished := pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
	return finished && owner != nil && string(owner.UID) == former.jobUID, nil
}

// findFormerJob returns the Job that ran the former executor, nil when it is gone.
func findFormerJob(ctx context.Context, member kubernetes.Interface, names []string, former formerExecutor) (*batchv1.Job, error) {
	for _, name := range names {
		job, err := member.BatchV1().Jobs(Namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if string(job.UID) == former.jobUID {
			return job, nil
		}
	}
	return nil, nil
}

// JobTerminal reports a Job that can start no further Pod.
func JobTerminal(job *batchv1.Job) bool {
	return slices.ContainsFunc(job.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed)
	})
}
