package containernode

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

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
	s.InitContainerStatuses = w.containerStatuses(pod.Spec.InitContainers)
	s.ContainerStatuses = w.containerStatuses(pod.Spec.Containers)

	initialized := !slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
		t := w.containers[c.Name].state.Terminated
		return t == nil || t.ExitCode != 0
	})
	s.Phase = w.phase(pod, initialized)
	unready := func(c corev1.Container) bool { return !w.containers[c.Name].ready }
	ready := s.Phase == corev1.PodRunning && !slices.ContainsFunc(pod.Spec.Containers, unready)
	setCondition(&s, corev1.PodScheduled, true, "")
	setCondition(&s, corev1.PodInitialized, initialized, "ContainersNotInitialized")
	setCondition(&s, corev1.ContainersReady, ready, "ContainersNotReady")
	setCondition(&s, corev1.PodReady, ready, "ContainersNotReady")
	return s
}

func (w *podWorker) containerStatuses(containers []corev1.Container) []corev1.ContainerStatus {
	var statuses []corev1.ContainerStatus
	for _, c := range containers {
		st := w.containers[c.Name]
		statuses = append(statuses, corev1.ContainerStatus{Name: c.Name, State: st.state, LastTerminationState: st.last, Ready: st.ready,
			RestartCount: st.restarts, Image: c.Image, ImageID: st.imageID, ContainerID: st.id, Started: ptr.To(st.started)})
	}
	return statuses
}

// phase is the pod's phase. A terminated container is final here: one that
// restarts is waiting, and counts as running.
func (w *podWorker) phase(pod *corev1.Pod, initialized bool) corev1.PodPhase {
	if pod.Spec.RestartPolicy == corev1.RestartPolicyNever && w.anyFailed(pod.Spec.InitContainers) {
		return corev1.PodFailed
	}
	pending, running := !initialized, false
	for _, c := range pod.Spec.Containers {
		st := w.containers[c.Name]
		restarting := st.state.Waiting != nil && st.last.Terminated != nil
		running = running || st.state.Running != nil || restarting
		pending = pending || st.state.Waiting != nil && !restarting
	}
	switch {
	case pending:
		return corev1.PodPending
	case running:
		return corev1.PodRunning
	case w.anyFailed(pod.Spec.Containers):
		return corev1.PodFailed
	}
	return corev1.PodSucceeded
}

func (w *podWorker) anyFailed(containers []corev1.Container) bool {
	return slices.ContainsFunc(containers, func(c corev1.Container) bool {
		t := w.containers[c.Name].state.Terminated
		return t != nil && t.ExitCode != 0
	})
}

// setCondition writes one condition; its transition time changes only with its
// status, and reason is given only while it is false.
func setCondition(s *corev1.PodStatus, kind corev1.PodConditionType, ok bool, reason string) {
	condition := corev1.PodCondition{
		Type: kind, Status: corev1.ConditionFalse, Reason: reason, LastTransitionTime: metav1.Now().Rfc3339Copy(),
	}
	if ok {
		condition.Status, condition.Reason = corev1.ConditionTrue, ""
	}
	i := slices.IndexFunc(s.Conditions, func(c corev1.PodCondition) bool { return c.Type == kind })
	if i < 0 {
		s.Conditions = append(s.Conditions, condition)
		return
	}
	if s.Conditions[i].Status == condition.Status {
		condition.LastTransitionTime = s.Conditions[i].LastTransitionTime
	}
	s.Conditions[i] = condition
}
