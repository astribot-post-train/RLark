package containernode

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
)

// pods runs the Pods bound to this node: one worker per Pod reconciles its
// containers from the Pod as it is now, so repeated or lost events do no harm.
type pods struct {
	cfg      Config
	c        *cluster
	address  string
	gpus     *gpus
	images   *images
	volumes  *volumes
	informer cache.SharedIndexInformer

	mu      sync.Mutex
	workers map[types.UID]*podWorker
}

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

// probeClient checks httpGet probes; like the kubelet it does not verify
// the container's certificate.
var probeClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}

func newPods(cfg Config, c *cluster, address string, g *gpus) *pods {
	informer := coreinformers.NewFilteredPodInformer(c.client, metav1.NamespaceAll, 0, cache.Indexers{}, func(o *metav1.ListOptions) {
		o.FieldSelector = fields.OneTermEqualSelector("spec.nodeName", cfg.NodeName).String()
	})
	return &pods{cfg: cfg, c: c, address: address, gpus: g, images: newImages(cfg, c), volumes: newVolumes(cfg, c),
		informer: informer, workers: map[types.UID]*podWorker{}}
}

// pruneImages looks every five minutes, as the kubelet does, whether the image
// cache has to make room on the disk.
func (p *pods) pruneImages(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Minute):
		}
		inUse := map[string]bool{}
		p.mu.Lock()
		for _, w := range p.workers {
			w.mu.Lock()
			for _, c := range w.containers {
				inUse[c.imageID] = true
			}
			w.mu.Unlock()
		}
		p.mu.Unlock()
		if err := p.images.prune(inUse, p.images.diskUsed); err != nil {
			slog.Error("prune the image cache", "err", err)
		}
	}
}

func (p *pods) run(ctx context.Context) error {
	_, err := p.informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { p.notify(ctx, obj.(*corev1.Pod)) },
		UpdateFunc: func(_, obj any) { p.notify(ctx, obj.(*corev1.Pod)) },
		DeleteFunc: func(obj any) {
			if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				obj = tombstone.Obj
			}
			p.notify(ctx, obj.(*corev1.Pod))
		},
	})
	if err != nil {
		return err
	}
	go p.informer.Run(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), p.informer.HasSynced) {
		return ctx.Err()
	}
	// Pods deleted for good while the agent was down left their directories
	// and GPUs behind; no worker will ever see them again. GPUs are kept on
	// shared storage, so they outlive the directories of a replaced machine.
	// What is left is read before the store, so a pod added meanwhile is known.
	left := p.gpus.holders()
	entries, _ := os.ReadDir(filepath.Join(p.cfg.WorkDirectory, "pods"))
	for _, entry := range entries {
		left = append(left, types.UID(entry.Name()))
	}
	known := map[types.UID]bool{}
	for _, obj := range p.informer.GetStore().List() {
		known[obj.(*corev1.Pod).UID] = true
	}
	for _, uid := range left {
		if !known[uid] {
			known[uid] = true
			err := errors.Join(p.volumes.remove(uid), p.gpus.release(uid), os.RemoveAll(filepath.Join(p.cfg.WorkDirectory, "pods", string(uid))))
			slog.Info("removed a pod left from an earlier run", "uid", uid, "error", err)
		}
	}
	<-ctx.Done()
	return nil
}

// notify wakes the pod's worker, starting one for a pod seen the first time.
func (p *pods) notify(ctx context.Context, pod *corev1.Pod) {
	p.mu.Lock()
	w := p.workers[pod.UID]
	if w == nil {
		w = newWorker(ctx, p, pod)
		p.workers[pod.UID] = w
		go w.run(ctx)
	}
	p.mu.Unlock()
	if pod.DeletionTimestamp != nil {
		w.cancelStart() // a pull or mount in progress must not hold up the deletion
	}
	w.notify()
}

// lookup finds a container of a pod this agent runs and returns it with its
// worker's lock held; the caller unlocks w.mu.
func (p *pods) lookup(namespace, name, container string) (*podWorker, *container, error) {
	obj, ok, _ := p.informer.GetStore().GetByKey(namespace + "/" + name)
	if !ok {
		return nil, nil, fmt.Errorf("pod %s/%s not found", namespace, name)
	}
	p.mu.Lock()
	w := p.workers[obj.(*corev1.Pod).UID]
	p.mu.Unlock()
	if w == nil || w.containers[container] == nil {
		return nil, nil, fmt.Errorf("container %q not found in pod %s/%s", container, namespace, name)
	}
	w.mu.Lock()
	return w, w.containers[container], nil
}

// logFile is the CRI log of the container's current run, or of the run
// before it: run n writes logs/<container>/<n>.log, n being its restartCount.
func (p *pods) logFile(namespace, name, container string, previous bool) (string, error) {
	w, st, err := p.lookup(namespace, name, container)
	if err != nil {
		return "", err
	}
	defer w.mu.Unlock()
	run := st.restarts
	if previous {
		run--
	}
	if !st.ran || run < 0 {
		return "", fmt.Errorf("container %q in pod %s/%s has no such run", container, namespace, name)
	}
	return filepath.Join(w.dir, "logs", container, fmt.Sprintf("%d.log", run)), nil
}

// container is the spec of a running container, for exec.
func (p *pods) container(namespace, name, container string) (containerSpec, error) {
	w, st, err := p.lookup(namespace, name, container)
	if err != nil {
		return containerSpec{}, err
	}
	defer w.mu.Unlock()
	if st.state.Running == nil {
		return containerSpec{}, fmt.Errorf("container %q in pod %s/%s is not running", container, namespace, name)
	}
	return st.spec, nil
}

// backOff doubles the container's restart delay within the kubelet's bounds
// and schedules its next attempt; the caller holds w.mu.
func (st *container) backOff() {
	st.backoff = min(max(2*st.backoff, minBackoff), maxBackoff)
	st.retryAt = time.Now().Add(st.backoff)
}

// newWorker takes the containers' history from the pod's status. A container
// that ran under an earlier agent was killed at its start: it ends as exit 137
// and its restart policy decides, as for any exit; a Provided DaemonSet's
// containers are reported running. What a finished init container prepared is
// on local disk: on a replaced machine it runs again, unless the pod's policy
// already ends it.
func newWorker(ctx context.Context, p *pods, pod *corev1.Pod) *podWorker {
	w := &podWorker{p: p, uid: pod.UID, key: pod.Namespace + "/" + pod.Name, dir: filepath.Join(p.cfg.WorkDirectory, "pods", string(pod.UID)),
		pod: pod, wake: make(chan struct{}, 1), containers: map[string]*container{}}
	w.start, w.cancelStart = context.WithCancel(ctx)
	provided := p.provided(pod)
	created := pod.CreationTimestamp.Rfc3339Copy()
	previous := map[string]corev1.ContainerStatus{}
	for _, s := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		previous[s.Name] = s
	}
	_, dirErr := os.Stat(w.dir)
	initAgain := os.IsNotExist(dirErr) && !(pod.Spec.RestartPolicy == corev1.RestartPolicyNever &&
		slices.ContainsFunc(pod.Status.ContainerStatuses, func(s corev1.ContainerStatus) bool { return s.State.Running != nil || s.State.Terminated != nil }))
	for i, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
		init := i < len(pod.Spec.InitContainers)
		st := &container{state: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}}
		if !init && len(pod.Spec.InitContainers) > 0 {
			st.state.Waiting.Reason = "PodInitializing"
		}
		switch s := previous[c.Name]; {
		case provided && init:
			st.state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", StartedAt: created, FinishedAt: created}}
			st.id = fmt.Sprintf("provided://%s/%s", pod.UID, c.Name)
		case provided:
			st.state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: created}}
			st.ready, st.started, st.id = true, true, fmt.Sprintf("provided://%s/%s", pod.UID, c.Name)
		case s.State.Running != nil:
			st.state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "Error", ContainerID: s.ContainerID,
				Message: "stopped when the node agent restarted", StartedAt: s.State.Running.StartedAt, FinishedAt: metav1.Now().Rfc3339Copy()}}
			st.last, st.restarts, st.ran, st.id, st.imageID = s.LastTerminationState, s.RestartCount, true, s.ContainerID, s.ImageID
		case init && initAgain && s.State.Terminated != nil:
			st.last, st.restarts, st.ran = s.State, s.RestartCount, true
		case s.State.Terminated != nil:
			st.state, st.last, st.restarts, st.ran, st.id, st.imageID = s.State, s.LastTerminationState, s.RestartCount, true, s.ContainerID, s.ImageID
		default:
			st.last, st.restarts, st.ran = s.LastTerminationState, s.RestartCount, s.LastTerminationState.Terminated != nil
		}
		w.containers[c.Name] = st
	}
	return w
}

func (p *pods) provided(pod *corev1.Pod) bool {
	owner := metav1.GetControllerOf(pod)
	return owner != nil && owner.Kind == "DaemonSet" && slices.Contains(p.cfg.Provided, pod.Namespace+"/"+owner.Name)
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
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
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
	if t := st.state.Terminated; t != nil && (policy == corev1.RestartPolicyAlways || policy == corev1.RestartPolicyOnFailure && t.ExitCode != 0) {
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
			w.p.c.recorder.Eventf(pod, corev1.EventTypeWarning, "FailedPreStopHook", "PreStop hook for container %s failed: %v", c.Name, err)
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
	seconds := ptr.Deref(pod.DeletionGracePeriodSeconds, ptr.Deref(pod.Spec.TerminationGracePeriodSeconds, 30))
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
	if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
		updated := pod.DeepCopy()
		updated.Status = w.status(pod)
		updated.Status.Phase = corev1.PodSucceeded
		for _, c := range pod.Spec.Containers {
			if t := w.containers[c.Name].state.Terminated; t == nil || t.ExitCode != 0 {
				updated.Status.Phase = corev1.PodFailed
			}
		}
		if _, err := w.p.c.client.CoreV1().Pods(pod.Namespace).UpdateStatus(ctx, updated, metav1.UpdateOptions{}); err != nil {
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

// status is the pod's status from its containers. Every pod shares the
// node's network, so its IP is the node's address.
func (w *podWorker) status(pod *corev1.Pod) corev1.PodStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := *pod.Status.DeepCopy()
	s.HostIP, s.PodIP = w.p.address, w.p.address
	s.HostIPs, s.PodIPs = []corev1.HostIP{{IP: w.p.address}}, []corev1.PodIP{{IP: w.p.address}}
	if s.StartTime == nil {
		s.StartTime = ptr.To(metav1.Now().Rfc3339Copy())
	}
	statuses := func(containers []corev1.Container) []corev1.ContainerStatus {
		var out []corev1.ContainerStatus
		for _, c := range containers {
			st := w.containers[c.Name]
			out = append(out, corev1.ContainerStatus{Name: c.Name, State: st.state, LastTerminationState: st.last, Ready: st.ready,
				RestartCount: st.restarts, Image: c.Image, ImageID: st.imageID, ContainerID: st.id, Started: ptr.To(st.started)})
		}
		return out
	}
	s.InitContainerStatuses, s.ContainerStatuses = statuses(pod.Spec.InitContainers), statuses(pod.Spec.Containers)

	initialized, initFailed := true, false
	for _, c := range pod.Spec.InitContainers {
		t := w.containers[c.Name].state.Terminated
		initialized = initialized && t != nil && t.ExitCode == 0
		initFailed = initFailed || t != nil && t.ExitCode != 0 && pod.Spec.RestartPolicy == corev1.RestartPolicyNever
	}
	// A terminated container is final here: one that restarts is waiting.
	pending, running, failed, ready := false, false, false, true
	for _, c := range pod.Spec.Containers {
		st := w.containers[c.Name]
		ready = ready && st.ready
		switch {
		case st.state.Running != nil, st.last.Terminated != nil && st.state.Waiting != nil:
			running = true
		case st.state.Terminated != nil:
			failed = failed || st.state.Terminated.ExitCode != 0
		default:
			pending = true
		}
	}
	switch {
	case initFailed:
		s.Phase = corev1.PodFailed
	case !initialized || pending:
		s.Phase = corev1.PodPending
	case running:
		s.Phase = corev1.PodRunning
	case failed:
		s.Phase = corev1.PodFailed
	default:
		s.Phase = corev1.PodSucceeded
	}
	ready = ready && s.Phase == corev1.PodRunning

	now := metav1.Now().Rfc3339Copy()
	for _, want := range []struct {
		kind   corev1.PodConditionType
		ok     bool
		reason string
	}{{corev1.PodScheduled, true, ""}, {corev1.PodInitialized, initialized, "ContainersNotInitialized"},
		{corev1.ContainersReady, ready, "ContainersNotReady"}, {corev1.PodReady, ready, "ContainersNotReady"}} {
		condition := corev1.PodCondition{Type: want.kind, Status: corev1.ConditionFalse, Reason: want.reason, LastTransitionTime: now}
		if want.ok {
			condition.Status, condition.Reason = corev1.ConditionTrue, ""
		}
		i := slices.IndexFunc(s.Conditions, func(c corev1.PodCondition) bool { return c.Type == want.kind })
		if i < 0 {
			s.Conditions = append(s.Conditions, condition)
			continue
		}
		if s.Conditions[i].Status == condition.Status {
			condition.LastTransitionTime = s.Conditions[i].LastTransitionTime
		}
		s.Conditions[i] = condition
	}
	return s
}
