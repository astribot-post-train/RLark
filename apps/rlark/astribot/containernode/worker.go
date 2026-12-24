package containernode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

// podWorker owns one Pod's containers. Its goroutine makes every decision;
// mu guards what process waiters, probes and the kubelet API also touch.
type podWorker struct {
	p           *pods
	uid         types.UID
	key         string // namespace/name
	dir         string // <work>/pods/<uid>
	pod         *corev1.Pod
	wake        chan struct{}
	start       context.Context // ends when the pod is being deleted
	cancelStart context.CancelFunc
	mounts      map[string]string
	mountRetry  time.Time
	refreshed   time.Time
	released    bool

	mu         sync.Mutex
	containers map[string]*container // init and regular, by name; the map itself never changes
}

type container struct {
	state, last corev1.ContainerState
	ready       bool
	started     bool // the startup probe passed
	ran         bool // a process ran before, so the next run is a restart
	restarts    int32
	backoff     time.Duration
	retryAt     time.Time
	spec        containerSpec
	id, imageID string
	proot       int // the pid of the run's proot
	exited      chan struct{}
}

const (
	minBackoff   = 10 * time.Second
	maxBackoff   = 5 * time.Minute
	resetBackoff = 10 * time.Minute // a run this long forgets earlier crashes
)

// newWorker takes the containers' history from the pod's status. A Provided
// DaemonSet's containers are reported running. What a finished init container
// prepared is on local disk: on a replaced machine it runs again, unless the
// pod's policy already ends it.
func newWorker(ctx context.Context, p *pods, pod *corev1.Pod) *podWorker {
	w := &podWorker{
		p: p, uid: pod.UID, key: pod.Namespace + "/" + pod.Name, pod: pod,
		dir:  filepath.Join(p.cfg.WorkDirectory, "pods", string(pod.UID)),
		wake: make(chan struct{}, 1), containers: map[string]*container{},
	}
	w.start, w.cancelStart = context.WithCancel(ctx)
	if p.provided(pod) {
		for _, c := range pod.Spec.InitContainers {
			w.containers[c.Name] = providedContainer(pod, c.Name, true)
		}
		for _, c := range pod.Spec.Containers {
			w.containers[c.Name] = providedContainer(pod, c.Name, false)
		}
		return w
	}
	previous := map[string]corev1.ContainerStatus{}
	for _, s := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		previous[s.Name] = s
	}
	_, err := os.Stat(w.dir)
	initAgain := os.IsNotExist(err) && !endsWithItsContainers(pod)
	for _, c := range pod.Spec.InitContainers {
		w.containers[c.Name] = restoredContainer(previous[c.Name], "ContainerCreating", initAgain)
	}
	waiting := "ContainerCreating"
	if len(pod.Spec.InitContainers) > 0 {
		waiting = "PodInitializing"
	}
	for _, c := range pod.Spec.Containers {
		w.containers[c.Name] = restoredContainer(previous[c.Name], waiting, false)
	}
	return w
}

// endsWithItsContainers reports whether the pod's policy lets none of its
// containers run again and one has run: the pod can only end.
func endsWithItsContainers(pod *corev1.Pod) bool {
	hasRun := func(s corev1.ContainerStatus) bool { return s.State.Running != nil || s.State.Terminated != nil }
	return pod.Spec.RestartPolicy == corev1.RestartPolicyNever && slices.ContainsFunc(pod.Status.ContainerStatuses, hasRun)
}

func providedContainer(pod *corev1.Pod, name string, init bool) *container {
	created := pod.CreationTimestamp.Rfc3339Copy()
	id := fmt.Sprintf("provided://%s/%s", pod.UID, name)
	if init {
		completed := &corev1.ContainerStateTerminated{Reason: "Completed", StartedAt: created, FinishedAt: created}
		return &container{id: id, state: corev1.ContainerState{Terminated: completed}}
	}
	running := &corev1.ContainerStateRunning{StartedAt: created}
	return &container{id: id, ready: true, started: true, state: corev1.ContainerState{Running: running}}
}

// restoredContainer goes on from the container's status s; one that has not
// ended waits for the reason given. A container that ran under an earlier agent
// was killed at this one's start: it ends as exit 137 and its restart policy
// decides, as for any exit. With again, a finished one waits to run once more.
func restoredContainer(s corev1.ContainerStatus, waiting string, again bool) *container {
	st := &container{state: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: waiting}},
		last: s.LastTerminationState, restarts: s.RestartCount}
	switch {
	case s.State.Running != nil:
		st.state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 137, Reason: "Error", Message: "stopped when the node agent restarted", ContainerID: s.ContainerID,
			StartedAt: s.State.Running.StartedAt, FinishedAt: metav1.Now().Rfc3339Copy(),
		}}
		st.ran, st.id, st.imageID = true, s.ContainerID, s.ImageID
	case s.State.Terminated != nil && again:
		st.last, st.ran = s.State, true
	case s.State.Terminated != nil:
		st.state = s.State
		st.ran, st.id, st.imageID = true, s.ContainerID, s.ImageID
	default:
		st.ran = s.LastTerminationState.Terminated != nil
	}
	return st
}

// backOff doubles the container's restart delay within the kubelet's bounds
// and schedules its next attempt; the caller holds w.mu.
func (st *container) backOff() {
	st.backoff = min(max(2*st.backoff, minBackoff), maxBackoff)
	st.retryAt = time.Now().Add(st.backoff)
}

func (w *podWorker) notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// run syncs on every change and every second (backoffs, refreshes) until the
// pod is gone.
func (w *podWorker) run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for !w.sync(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-tick.C:
		}
	}
	w.p.mu.Lock()
	delete(w.p.workers, w.uid)
	w.p.mu.Unlock()
}

// sync moves the pod one step towards its spec and reports when the pod is
// gone and its worker is done.
func (w *podWorker) sync(ctx context.Context) bool {
	obj, exists, _ := w.p.informer.GetStore().GetByKey(w.key)
	exists = exists && obj.(*corev1.Pod).UID == w.uid // the same name may be a new pod
	if exists {
		w.pod = obj.(*corev1.Pod)
	}
	pod := w.pod
	if !exists || pod.DeletionTimestamp != nil {
		return w.terminate(ctx, exists)
	}
	if finished(pod) {
		if !w.released {
			// Like the kubelet, a finished pod gives its devices back at once.
			if err := w.p.gpus.release(w.uid); err != nil {
				slog.Warn("release GPUs", "pod", w.key, "error", err)
			}
			w.released = true
		}
		return false
	}
	if !w.p.provided(pod) {
		w.runContainers(ctx, pod)
	}
	status := w.status(pod)
	if apiequality.Semantic.DeepEqual(status, pod.Status) {
		return false
	}
	updated := pod.DeepCopy()
	updated.Status = status
	if _, err := w.p.c.client.CoreV1().Pods(pod.Namespace).UpdateStatus(ctx, updated, metav1.UpdateOptions{}); err != nil {
		slog.Warn("update pod status", "pod", w.key, "error", err) // retried by the next sync
	}
	return false
}

// runContainers mounts the volumes, then runs the init containers one at a
// time to success, then the containers, each restarted by its policy.
func (w *podWorker) runContainers(ctx context.Context, pod *corev1.Pod) {
	recorder := w.p.c.recorder
	if w.mounts == nil {
		if time.Now().Before(w.mountRetry) {
			return
		}
		mounts, err := w.p.volumes.mount(w.start, pod)
		if err != nil {
			recorder.Eventf(pod, corev1.EventTypeWarning, "FailedMount", "%v", err)
			w.mountRetry = time.Now().Add(10 * time.Second)
			return
		}
		w.mounts, w.refreshed = mounts, time.Now()
	}
	if time.Since(w.refreshed) > time.Minute {
		if err := w.p.volumes.refresh(ctx, pod); err != nil {
			recorder.Eventf(pod, corev1.EventTypeWarning, "FailedMount", "refresh volumes: %v", err)
		}
		w.refreshed = time.Now()
	}
	initPolicy := pod.Spec.RestartPolicy
	if initPolicy == corev1.RestartPolicyAlways {
		initPolicy = corev1.RestartPolicyOnFailure // a finished init container stays finished
	}
	for i := range pod.Spec.InitContainers {
		if !w.advance(pod, &pod.Spec.InitContainers[i], initPolicy) {
			return
		}
	}
	for i := range pod.Spec.Containers {
		w.advance(pod, &pod.Spec.Containers[i], pod.Spec.RestartPolicy)
	}
}

// advance restarts or starts c when due and reports whether it has completed
// successfully. Restarts back off from 10 s, doubling up to 5 min, as the
// kubelet's do.
func (w *podWorker) advance(pod *corev1.Pod, c *corev1.Container, policy corev1.RestartPolicy) bool {
	st := w.containers[c.Name]
	w.mu.Lock()
	if t := st.state.Terminated; t != nil && restarts(policy, t.ExitCode) {
		if t.FinishedAt.Sub(t.StartedAt.Time) > resetBackoff {
			st.backoff = 0
		}
		st.backOff()
		w.p.c.recorder.Eventf(pod, corev1.EventTypeWarning, "BackOff", "Back-off restarting failed container %s", c.Name)
		st.last, st.state = st.state, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff",
			Message: fmt.Sprintf("back-off %s restarting failed container=%s pod=%s", st.backoff, c.Name, pod.Name)}}
	}
	due := st.state.Waiting != nil && !time.Now().Before(st.retryAt)
	completed := st.state.Terminated != nil && st.state.Terminated.ExitCode == 0
	w.mu.Unlock()
	if due {
		w.startContainer(pod, c, st)
	}
	return completed
}

// restarts reports whether the policy runs a container again that ended with the exit code.
func restarts(policy corev1.RestartPolicy, exitCode int32) bool {
	return policy == corev1.RestartPolicyAlways || policy == corev1.RestartPolicyOnFailure && exitCode != 0
}

// kill ends a running container as the kubelet does: preStop, then SIGTERM,
// then SIGKILL, all within grace. It returns once the process has exited. A
// Provided container has no process here and just ends.
func (w *podWorker) kill(pod *corev1.Pod, c *corev1.Container, st *container, grace time.Duration, why string) {
	w.mu.Lock()
	running, spec, proot, exited := st.state.Running != nil, st.spec, st.proot, st.exited
	if running && exited == nil {
		st.state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed",
			StartedAt: st.state.Running.StartedAt, FinishedAt: metav1.Now().Rfc3339Copy(), ContainerID: st.id}}
		st.ready = false
	}
	w.mu.Unlock()
	if !running || exited == nil {
		return
	}
	w.p.c.recorder.Eventf(pod, corev1.EventTypeNormal, "Killing", "%s", why)
	deadline := time.Now().Add(grace)
	if c.Lifecycle != nil && c.Lifecycle.PreStop != nil {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		if err := w.action(ctx, c, spec, *c.Lifecycle.PreStop); err != nil {
			w.p.c.recorder.Eventf(pod, corev1.EventTypeWarning, "FailedPreStopHook",
				"PreStop hook for container %s failed: %v", c.Name, err)
		}
		cancel()
	}
	stop(spec.Marker, proot, exited, time.Until(deadline))
	<-exited
}

// terminate stops every container within the pod's grace period, gives back
// its GPUs and local files and, when the pod is still there, writes its final
// phase and deletes it for good with its UID as precondition, as the kubelet
// does. A Job's controller lets go of a pod only once its phase is final.
// It reports done.
func (w *podWorker) terminate(ctx context.Context, exists bool) bool {
	w.cancelStart()
	pod := w.pod
	seconds := ptr.Deref(pod.DeletionGracePeriodSeconds, *pod.Spec.TerminationGracePeriodSeconds)
	var wg sync.WaitGroup
	for _, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
		wg.Go(func() {
			w.kill(pod, &c, w.containers[c.Name], time.Duration(seconds)*time.Second, "Stopping container "+c.Name)
		})
	}
	wg.Wait()
	if err := errors.Join(w.p.gpus.release(w.uid), w.p.volumes.remove(w.uid), os.RemoveAll(w.dir)); err != nil {
		slog.Warn("clean up pod", "pod", w.key, "error", err)
		return false
	}
	if !exists {
		return true
	}
	if !finished(pod) {
		if err := w.writeFinalStatus(ctx, pod); err != nil {
			slog.Warn("update the final pod status", "pod", w.key, "error", err)
			return false
		}
	}
	err := w.p.c.client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{
		GracePeriodSeconds: ptr.To[int64](0), Preconditions: metav1.NewUIDPreconditions(string(w.uid))})
	if err != nil && !apierrors.IsNotFound(err) {
		slog.Warn("delete pod", "pod", w.key, "error", err)
		return false
	}
	return true
}

// writeFinalStatus ends the pod once its containers have: failed unless each of them succeeded.
func (w *podWorker) writeFinalStatus(ctx context.Context, pod *corev1.Pod) error {
	updated := pod.DeepCopy()
	updated.Status = w.status(pod)
	updated.Status.Phase = corev1.PodSucceeded
	for _, c := range pod.Spec.Containers {
		if t := w.containers[c.Name].state.Terminated; t == nil || t.ExitCode != 0 {
			updated.Status.Phase = corev1.PodFailed
		}
	}
	_, err := w.p.c.client.CoreV1().Pods(pod.Namespace).UpdateStatus(ctx, updated, metav1.UpdateOptions{})
	return err
}

func finished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}
