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
	holder := upgradeJobHolder + childUID
	var lease *executorLease
	var lastErr error
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, time.Duration(executorHandoffSeconds)*time.Second, true, func(call context.Context) (bool, error) {
		lease, lastErr = claimExecutorLease(ctx, call, member, holder, read)
		if mayStillAcquire(lastErr, holder) {
			return false, nil
		}
		return lastErr == nil, lastErr
	})
	if err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) && lastErr != nil {
		err = lastErr
	}
	return lease, err
}

// claimExecutorLease verifies the executor and tries the Lease once. The guard
// belongs to the Job lifetime ctx, not to call, which ends with the polling.
func claimExecutorLease(ctx, call context.Context, member kubernetes.Interface, holder string, read func(context.Context) (*corev1.Pod, *batchv1.Job, error)) (*executorLease, error) {
	pod, job, err := read(call)
	if err != nil {
		return nil, err
	}
	guard, work, err := Acquire(ctx, member.CoordinationV1().Leases(Namespace), holder, leaseExecutor(pod),
		func(call context.Context, previousHolder, executor string) (bool, error) {
			return ExecutorExited(call, member, previousHolder, executor, holder, string(job.UID))
		})
	if err != nil {
		return nil, err
	}
	return &executorLease{guard: guard, work: work, job: job, read: read}, nil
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

func (l *executorLease) release(ctx context.Context, message string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := l.guard.Release(cleanup); err != nil {
		log.FromContext(ctx).Error(err, message)
	}
}

// formerExecutor is the Pod that a Lease names as its last writer.
type formerExecutor struct {
	podName string
	podUID  types.UID
	// jobUID is empty for a two-part "pod/uid" executor, which predates Job UIDs
	// in the Lease. That form stays while a member may still hold such a Lease.
	jobUID string
}

func parseFormerExecutor(value string) (formerExecutor, bool) {
	parts := strings.Split(value, "/")
	if len(parts) < 2 || len(parts) > 3 || slices.Contains(parts, "") {
		return formerExecutor{}, false
	}
	former := formerExecutor{podName: parts[0], podUID: types.UID(parts[1])}
	if len(parts) == 3 {
		former.jobUID = parts[2]
	}
	return former, true
}

// ranIn reports whether job started this executor. Without a Job UID, only the
// Job controller's accounting for the exact Pod UID can prove it.
func (f formerExecutor) ranIn(job *batchv1.Job) bool {
	if f.jobUID != "" {
		return string(job.UID) == f.jobUID
	}
	pods := job.Status.UncountedTerminatedPods
	return pods != nil && (slices.Contains(pods.Succeeded, f.podUID) || slices.Contains(pods.Failed, f.podUID))
}

// ExecutorExited lets a new holder take over an expired Lease. The Lease keeps
// the exact old Pod identity; the old Job must also be unable to launch another
// writer. A release passes an empty holder and jobUID.
func ExecutorExited(ctx context.Context, member kubernetes.Interface, previousHolder, previous, holder, jobUID string) (bool, error) {
	recorded, parsed := parseFormerExecutor(previous)
	child, heldByJob := strings.CutPrefix(previousHolder, upgradeJobHolder)
	if !parsed || !heldByJob || child == "" {
		return false, nil
	}
	jobNames := []string{JobName(child), LockedStockJobName(child)}
	former, stopped, err := formerPodStopped(ctx, member, jobNames, recorded)
	if err != nil || !stopped {
		return false, err
	}
	job, unique, err := findFormerJob(ctx, member, jobNames, child, former)
	if err != nil || !unique {
		return false, err
	}
	if job == nil {
		// A proven original Job UID no longer exists. Without UID
		// evidence, keep the Lease untouched.
		return former.jobUID != "", nil
	}
	sameJobResumes := previousHolder == holder && string(job.UID) == jobUID && job.DeletionTimestamp == nil
	return sameJobResumes || JobTerminal(job), nil
}

// formerPodStopped reports whether the former executor's Pod is gone or
// finished. A Pod that still exists also proves the UID of its Job.
func formerPodStopped(ctx context.Context, member kubernetes.Interface, jobNames []string, former formerExecutor) (formerExecutor, bool, error) {
	pod, err := member.CoreV1().Pods(Namespace).Get(ctx, former.podName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return former, true, nil
	}
	if err != nil {
		return former, false, err
	}
	if pod.UID != former.podUID {
		return former, true, nil
	}
	owner := controllingJob(pod, jobNames...)
	finished := pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
	if owner == nil || !finished || (former.jobUID != "" && string(owner.UID) != former.jobUID) {
		return former, false, nil
	}
	former.jobUID = string(owner.UID)
	return former, true, nil
}

// findFormerJob finds the one Job of child that ran the former executor. unique
// is false when a match carries another child's label or two Jobs match.
func findFormerJob(ctx context.Context, member kubernetes.Interface, names []string, child string, former formerExecutor) (found *batchv1.Job, unique bool, err error) {
	for _, name := range names {
		job, err := member.BatchV1().Jobs(Namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if !former.ranIn(job) {
			continue
		}
		if job.Labels[ChildUIDLabel] != child || found != nil {
			return nil, false, nil
		}
		found = job
	}
	return found, true, nil
}

// JobTerminal reports a Job that can start no further Pod.
func JobTerminal(job *batchv1.Job) bool {
	return slices.ContainsFunc(job.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed)
	})
}
