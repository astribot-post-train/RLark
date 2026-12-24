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
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// ExecutorLease is the member Lease held by one verified executor Pod. Work ends when the Lease is lost.
type ExecutorLease struct {
	Member   kubernetes.Interface
	Identity ExecutorIdentity
	Policy   JobPolicy
	JobUID   types.UID
	Work     context.Context
	Guard    *Guard
}

// AcquireExecutorLease verifies the executor that policy approves and waits for
// an earlier Pod of the same Job to hand over the Lease. On timeout it reports
// the last real error instead of the deadline.
func AcquireExecutorLease(ctx context.Context, member kubernetes.Interface, identity ExecutorIdentity,
	policy JobPolicy) (*ExecutorLease, error) {
	lease := &ExecutorLease{Member: member, Identity: identity, Policy: policy}
	var lastErr error
	attempt := func(call context.Context) (bool, error) {
		if lastErr = lease.acquire(ctx, call); mayStillAcquire(lastErr, upgradeJobHolder+identity.ChildUID) {
			return false, nil
		}
		return lastErr == nil, lastErr
	}
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, ExecutorHandoff, true, attempt)
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		err = lastErr
	}
	if err != nil {
		return nil, ExecutorInterrupted(ctx, fmt.Errorf("acquire upgrade executor lease: %w", err))
	}
	return lease, nil
}

// acquire makes one attempt. The guard belongs to the Job lifetime ctx, not to
// call, which ends with the polling.
func (l *ExecutorLease) acquire(ctx, call context.Context) error {
	pod, job, err := readExecutor(call, l.Member, l.Identity, l.Policy)
	if err != nil {
		return err
	}
	l.JobUID = job.UID
	l.Guard, l.Work, err = Acquire(ctx, l.Member.CoordinationV1().Leases(Namespace),
		upgradeJobHolder+l.Identity.ChildUID, leaseExecutor(pod),
		func(call context.Context, previousHolder, executor string) (bool, error) {
			return ExecutorExited(call, l.Member, previousHolder, executor, job.UID)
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
func (l *ExecutorLease) Check(ctx context.Context) error {
	if _, _, err := readExecutor(ctx, l.Member, l.Identity, l.Policy); err != nil {
		if apierrors.IsNotFound(err) || errors.Is(err, ErrUnverifiedExecutor) {
			return errors.Join(ErrExecutorInterrupted, err)
		}
		return err
	}
	return l.Guard.Check(ctx)
}

// Finish returns the attempt's result err and releases the Lease, or logs message when that fails. An interrupted
// attempt is marked as such and keeps the Lease held for the Job's next Pod.
func (l *ExecutorLease) Finish(ctx context.Context, err error, message string) error {
	if Interrupted(ctx, err) {
		defer l.Guard.stopRenewing() // it cancels Work, whose cause the result names
		return ExecutorInterrupted(ctx, err)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if releaseErr := l.Guard.Release(cleanup); releaseErr != nil {
		log.FromContext(ctx).Error(releaseErr, message)
	}
	return err
}

func leaseExecutor(pod *corev1.Pod) string {
	return pod.Name + "/" + string(pod.UID) + "/" + string(metav1.GetControllerOf(pod).UID)
}

// ExecutorExited lets a new holder take over an expired Lease. The Lease keeps
// the exact old Pod identity; the old Job must also be unable to launch another
// writer. resuming is the UID of the new holder's own Job, "" for a release.
func ExecutorExited(ctx context.Context, member kubernetes.Interface, previousHolder, previousExecutor string,
	resuming types.UID) (bool, error) {
	child, heldByJob := strings.CutPrefix(previousHolder, upgradeJobHolder)
	former := strings.Split(previousExecutor, "/") // as leaseExecutor names it
	if !heldByJob || len(former) != 3 {
		return false, nil
	}
	podName, podUID, jobUID := former[0], former[1], former[2]
	jobNames := []string{JobName(child), LockedStockJobName(child)}
	stopped, err := formerPodStopped(ctx, member, jobNames, podName, podUID, jobUID)
	if err != nil || !stopped {
		return false, err
	}
	return FormerJobExited(ctx, member, jobNames, child, jobUID, resuming)
}

// formerPodStopped reports whether the former executor's Pod is gone, or
// finished under the Job that the Lease names.
func formerPodStopped(ctx context.Context, member kubernetes.Interface, jobNames []string,
	podName, podUID, jobUID string) (bool, error) {
	pod, err := member.CoreV1().Pods(Namespace).Get(ctx, podName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	replaced := string(pod.UID) != podUID
	owner := controllingJob(pod, jobNames...)
	finished := pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
	return replaced || (finished && owner != nil && string(owner.UID) == jobUID), nil
}

// FormerJobExited reports that the Job which ran child's former executor is
// gone, terminal, or the one that resumes, so no other writer can start.
func FormerJobExited(ctx context.Context, member kubernetes.Interface, names []string,
	child, jobUID string, resuming types.UID) (bool, error) {
	for _, name := range names {
		job, err := member.BatchV1().Jobs(Namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if string(job.UID) == jobUID {
			sameJobResumes := resuming == job.UID && job.DeletionTimestamp == nil
			return job.Labels[ChildUIDLabel] == child && (sameJobResumes || JobTerminal(job)), nil
		}
	}
	return true, nil
}

// JobTerminal reports a Job that can start no further Pod.
func JobTerminal(job *batchv1.Job) bool {
	return slices.ContainsFunc(job.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed)
	})
}
