package containernode

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
)

const testAddress = "127.0.0.1"

// testPods is a pod manager on a fake cluster whose informer store holds pod.
func testPods(t *testing.T, cfg Config, pod *corev1.Pod) (*pods, *fake.Clientset) {
	t.Helper()
	cfg.WorkDirectory, cfg.MemoryDirectory, cfg.NodeName = t.TempDir(), t.TempDir(), "node-a"
	client := fake.NewClientset(pod)
	c := &cluster{client: client, recorder: record.NewFakeRecorder(100), apiServer: "10.0.0.1:6443"}
	p := newPods(cfg, c, testAddress, testGPUs(t, cfg, 2))
	if err := p.informer.GetStore().Add(pod); err != nil {
		t.Fatal(err)
	}
	return p, client
}

func testPod(containers ...string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "pod", UID: testUID, CreationTimestamp: metav1.Unix(1000, 0)},
		Spec:       corev1.PodSpec{NodeName: "node-a", RestartPolicy: corev1.RestartPolicyAlways, SecurityContext: &corev1.PodSecurityContext{}},
	}
	for _, name := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: name, Image: "registry/" + name})
	}
	return pod
}

func statusUpdates(client *fake.Clientset) int {
	n := 0
	for _, action := range client.Actions() {
		if action.GetVerb() == "update" && action.GetSubresource() == "status" {
			n++
		}
	}
	return n
}

func TestProvidedDaemonSetPodIsReportedRunningOnce(t *testing.T) {
	pod := testPod("plugin")
	pod.Spec.InitContainers = []corev1.Container{{Name: "setup", Image: "registry/setup"}}
	pod.OwnerReferences = []metav1.OwnerReference{{Kind: "DaemonSet", Name: "csi-node", Controller: ptr.To(true)}}
	pod.Namespace = "kube-system"
	p, client := testPods(t, Config{Provided: []string{"kube-system/csi-node"}}, pod)
	w := newWorker(context.Background(), p, pod)
	if w.sync(context.Background()) {
		t.Fatal("worker ended for a running pod")
	}
	got, err := client.CoreV1().Pods("kube-system").Get(context.Background(), "pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := got.Status
	if s.Phase != corev1.PodRunning || s.PodIP != testAddress || s.HostIP != testAddress {
		t.Fatalf("status = %s %s %s", s.Phase, s.PodIP, s.HostIP)
	}
	main := s.ContainerStatuses[0]
	if main.State.Running == nil || !main.Ready || main.ContainerID != "provided://"+testUID+"/plugin" {
		t.Fatalf("container status = %+v", main)
	}
	if s.InitContainerStatuses[0].State.Terminated == nil || s.InitContainerStatuses[0].State.Terminated.Reason != "Completed" {
		t.Fatalf("init status = %+v", s.InitContainerStatuses[0])
	}
	for _, condition := range s.Conditions {
		if condition.Status != corev1.ConditionTrue {
			t.Fatalf("condition %s = %s", condition.Type, condition.Status)
		}
	}
	// The informer now carries the written status: nothing changed, nothing is written.
	p.informer.GetStore().Update(got)
	w.sync(context.Background())
	if n := statusUpdates(client); n != 1 {
		t.Fatalf("%d status updates, want 1", n)
	}
}

func TestContainersLeftByAnEarlierAgentEndAndFollowTheirPolicy(t *testing.T) {
	pod := testPod("main", "idle")
	started := metav1.Unix(2000, 0)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{Name: "main", RestartCount: 2, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}}},
		{Name: "idle"},
	}
	p, _ := testPods(t, Config{}, pod)
	w := newWorker(context.Background(), p, pod)
	p.workers[pod.UID] = w

	main := w.containers["main"]
	if !main.ran || main.restarts != 2 || main.state.Terminated == nil || main.state.Terminated.ExitCode != 137 || main.state.Terminated.StartedAt != started {
		t.Fatalf("restored main = %+v", main)
	}
	if w.containers["idle"].ran {
		t.Fatal("a container that never ran counts as run")
	}
	if status := w.status(pod); status.Phase != corev1.PodPending {
		t.Fatalf("phase = %s, want Pending while idle has not started", status.Phase)
	}
	// The log of the last run stays readable until the next run starts.
	path, err := p.logFile("ns", "pod", "main", false)
	if err != nil || filepath.Base(path) != "2.log" {
		t.Fatalf("logFile = %s, %v", path, err)
	}
	if path, _ := p.logFile("ns", "pod", "main", true); filepath.Base(path) != "1.log" {
		t.Fatalf("previous logFile = %s", path)
	}
	if _, err := p.logFile("ns", "pod", "idle", false); err == nil {
		t.Fatal("log of a container that never ran")
	}
	if _, err := p.container("ns", "pod", "main"); err == nil {
		t.Fatal("exec into a container that is not running")
	}
	// Under Always it restarts after the back-off.
	w.advance(pod, &pod.Spec.Containers[0], pod.Spec.RestartPolicy)
	if main.state.Waiting == nil || main.state.Waiting.Reason != "CrashLoopBackOff" || main.last.Terminated.ExitCode != 137 {
		t.Fatalf("main after advance = %+v", main)
	}
}

func TestFinishedContainersStayFinishedAfterAnAgentRestart(t *testing.T) {
	pod := testPod("main", "done")
	pod.Spec.RestartPolicy = corev1.RestartPolicyNever
	pod.Spec.InitContainers = []corev1.Container{{Name: "setup"}}
	completed := corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "setup", State: completed}}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{Name: "main", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
		{Name: "done", State: completed},
	}
	p, _ := testPods(t, Config{}, pod)
	w := newWorker(context.Background(), p, pod)
	w.mounts = map[string]string{} // no volumes: nothing to mount
	w.runContainers(context.Background(), pod)
	for name, st := range w.containers {
		if st.state.Terminated == nil {
			t.Fatalf("%s started again: %+v", name, st.state)
		}
	}
	if phase := w.status(pod).Phase; phase != corev1.PodFailed {
		t.Fatalf("phase %s, want Failed for a Never pod whose container was stopped", phase)
	}
}

// The emptyDirs an init container filled were on the replaced machine's disk.
func TestInitContainersRunAgainOnAReplacedMachine(t *testing.T) {
	completed := corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	waiting := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}
	for _, tc := range []struct {
		name   string
		policy corev1.RestartPolicy
		main   corev1.ContainerState
		dir    bool
		again  bool
	}{
		{"replaced", corev1.RestartPolicyAlways, running, false, true},
		{"agent restarted", corev1.RestartPolicyAlways, running, true, false},
		{"replaced before main ran", corev1.RestartPolicyNever, waiting, false, true},
		{"replaced, main ends for good", corev1.RestartPolicyNever, running, false, false},
	} {
		pod := testPod("main")
		pod.Spec.RestartPolicy = tc.policy
		pod.Spec.InitContainers = []corev1.Container{{Name: "tools"}}
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "tools", State: completed}}
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "main", State: tc.main}}
		p, _ := testPods(t, Config{}, pod)
		if tc.dir {
			if err := os.MkdirAll(filepath.Join(p.cfg.WorkDirectory, "pods", string(pod.UID)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if tools := newWorker(context.Background(), p, pod).containers["tools"]; (tools.state.Waiting != nil) != tc.again {
			t.Fatalf("%s: init container %+v, want it to run again: %t", tc.name, tools.state, tc.again)
		}
	}
}

func TestRestartPolicyAndBackOff(t *testing.T) {
	exited := func(code int32) corev1.ContainerState {
		return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, StartedAt: metav1.Unix(0, 0), FinishedAt: metav1.Unix(5, 0)}}
	}
	for _, tc := range []struct {
		policy corev1.RestartPolicy
		code   int32
		phase  corev1.PodPhase
	}{
		{corev1.RestartPolicyAlways, 0, corev1.PodRunning},
		{corev1.RestartPolicyOnFailure, 1, corev1.PodRunning},
		{corev1.RestartPolicyOnFailure, 0, corev1.PodSucceeded},
		{corev1.RestartPolicyNever, 1, corev1.PodFailed},
	} {
		pod := testPod("main")
		pod.Spec.RestartPolicy = tc.policy
		p, _ := testPods(t, Config{}, pod)
		w := newWorker(context.Background(), p, pod)
		st := w.containers["main"]
		st.state, st.ran, st.backoff = exited(tc.code), true, 10*time.Second

		w.advance(pod, &pod.Spec.Containers[0], tc.policy)
		if phase := w.status(pod).Phase; phase != tc.phase {
			t.Fatalf("%s exit %d: phase %s, want %s", tc.policy, tc.code, phase, tc.phase)
		}
		if tc.phase != corev1.PodRunning {
			continue
		}
		if st.state.Waiting == nil || st.state.Waiting.Reason != "CrashLoopBackOff" || st.last.Terminated == nil {
			t.Fatalf("%s exit %d: state %+v", tc.policy, tc.code, st.state)
		}
		if wait := time.Until(st.retryAt); wait < 19*time.Second || wait > 20*time.Second || st.backoff != 20*time.Second {
			t.Fatalf("retry in %s, next backoff %s", wait, st.backoff)
		}
	}
}

func TestBackOffIsCapped(t *testing.T) {
	pod := testPod("main")
	p, _ := testPods(t, Config{}, pod)
	w := newWorker(context.Background(), p, pod)
	st := w.containers["main"]
	st.backoff = 4 * time.Minute
	st.state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, StartedAt: metav1.Unix(0, 0), FinishedAt: metav1.Unix(1, 0)}}
	w.advance(pod, &pod.Spec.Containers[0], corev1.RestartPolicyAlways)
	if st.backoff != maxBackoff || st.state.Waiting.Message != "back-off 5m0s restarting failed container=main pod=pod" {
		t.Fatalf("backoff %s, waiting %+v", st.backoff, st.state.Waiting)
	}
}

func TestInitContainersGatePhaseAndConditions(t *testing.T) {
	pod := testPod("main")
	pod.Spec.InitContainers = []corev1.Container{{Name: "tools"}}
	pod.Spec.RestartPolicy = corev1.RestartPolicyNever
	scheduled := metav1.Unix(100, 0)
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: scheduled}}
	p, _ := testPods(t, Config{}, pod)
	w := newWorker(context.Background(), p, pod)

	status := w.status(pod)
	condition := func(kind corev1.PodConditionType) corev1.PodCondition {
		for _, c := range status.Conditions {
			if c.Type == kind {
				return c
			}
		}
		t.Fatalf("no condition %s", kind)
		return corev1.PodCondition{}
	}
	if status.Phase != corev1.PodPending || condition(corev1.PodInitialized).Status != corev1.ConditionFalse ||
		status.ContainerStatuses[0].State.Waiting.Reason != "PodInitializing" {
		t.Fatalf("before init: %+v", status)
	}
	if got := condition(corev1.PodScheduled).LastTransitionTime; got != scheduled {
		t.Fatalf("PodScheduled transition time changed to %s", got)
	}
	w.containers["tools"].state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 2}}
	if status = w.status(pod); status.Phase != corev1.PodFailed {
		t.Fatalf("failed init under Never: phase %s", status.Phase)
	}
	w.containers["tools"].state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}
	w.containers["main"].state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	w.containers["main"].ready = true
	status = w.status(pod)
	if status.Phase != corev1.PodRunning || condition(corev1.PodReady).Status != corev1.ConditionTrue || condition(corev1.PodInitialized).Status != corev1.ConditionTrue {
		t.Fatalf("running: %+v", status)
	}
}

func TestDeletionStopsTheContainerReleasesAndDeletes(t *testing.T) {
	pod := testPod("main")
	pod.DeletionTimestamp, pod.DeletionGracePeriodSeconds = ptr.To(metav1.Now()), ptr.To[int64](1)
	pod.Spec.Containers[0].Lifecycle = &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: 0}}}
	p, client := testPods(t, Config{}, pod)
	w := newWorker(context.Background(), p, pod)
	if _, err := p.gpus.assign(pod.UID, "main", 1); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(w.dir, "containers", "main"), 0o755); err != nil {
		t.Fatal(err)
	}

	// A process carrying the container's marker stands in for its proot, and its child for the container.
	marker := string(pod.UID) + "/main"
	sleep := exec.Command("sh", "-c", "sleep 60 & wait")
	sleep.Env = []string{markerVariable + "=" + marker}
	sleep.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	st := w.containers["main"]
	st.state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	st.spec, st.proot, st.exited = containerSpec{Marker: marker}, sleep.Process.Pid, make(chan struct{})
	go func() { sleep.Wait(); close(st.exited) }()

	if !w.sync(context.Background()) {
		t.Fatal("worker did not finish the deletion")
	}
	if sleep.ProcessState == nil {
		t.Fatal("container still running")
	}
	if free := p.gpus.free(); len(free) != 2 {
		t.Fatalf("free GPUs %v after deletion", free)
	}
	if _, err := os.Stat(w.dir); !os.IsNotExist(err) {
		t.Fatalf("pod directory left: %v", err)
	}
	var deleted *k8stesting.DeleteActionImpl
	for _, action := range client.Actions() {
		if d, ok := action.(k8stesting.DeleteActionImpl); ok {
			deleted = &d
		}
	}
	if deleted == nil || *deleted.DeleteOptions.GracePeriodSeconds != 0 || *deleted.DeleteOptions.Preconditions.UID != pod.UID {
		t.Fatalf("delete = %+v", deleted)
	}
	if n := statusUpdates(client); n != 1 {
		t.Fatalf("%d status updates before the delete, want the final one", n)
	}
}

func TestDeletingAProvidedPodWritesItsEndAndDeletes(t *testing.T) {
	pod := testPod("plugin")
	pod.OwnerReferences = []metav1.OwnerReference{{Kind: "DaemonSet", Name: "csi-node", Controller: ptr.To(true)}}
	pod.DeletionTimestamp = ptr.To(metav1.Now())
	p, client := testPods(t, Config{Provided: []string{"ns/csi-node"}}, pod)
	w := newWorker(context.Background(), p, pod)
	done := make(chan bool)
	go func() { done <- w.sync(context.Background()) }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("worker did not finish the deletion")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deleting a Provided pod hangs")
	}
	got, err := client.Tracker().Get(corev1.SchemeGroupVersion.WithResource("pods"), "ns", "pod")
	if err == nil {
		s := got.(*corev1.Pod).Status
		t.Fatalf("pod still there with phase %s", s.Phase)
	}
	for _, action := range client.Actions() {
		if update, ok := action.(k8stesting.UpdateAction); ok && action.GetSubresource() == "status" {
			s := update.GetObject().(*corev1.Pod).Status
			if s.Phase != corev1.PodSucceeded || s.ContainerStatuses[0].State.Terminated == nil {
				t.Fatalf("final status %s %+v", s.Phase, s.ContainerStatuses[0].State)
			}
			return
		}
	}
	t.Fatal("no final status before the delete")
}

func TestProbeActions(t *testing.T) {
	healthy := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy || r.URL.Path != "/healthz" || r.Header.Get("X-Probe") != "yes" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	_, portText, _ := net.SplitHostPort(server.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)

	pod := testPod("main")
	p, _ := testPods(t, Config{}, pod)
	w := newWorker(context.Background(), p, pod)
	c := &corev1.Container{Name: "main", Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: int32(port)}}}
	httpGet := corev1.LifecycleHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromString("http"),
		HTTPHeaders: []corev1.HTTPHeader{{Name: "X-Probe", Value: "yes"}}}}
	tcp := corev1.LifecycleHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(int32(port))}}
	ctx := context.Background()

	if err := w.action(ctx, c, containerSpec{}, httpGet); err != nil {
		t.Fatalf("httpGet on a healthy server: %v", err)
	}
	if err := w.action(ctx, c, containerSpec{}, tcp); err != nil {
		t.Fatalf("tcpSocket: %v", err)
	}
	healthy = false
	if err := w.action(ctx, c, containerSpec{}, httpGet); err == nil {
		t.Fatal("httpGet passed on 503")
	}
	server.Close()
	if err := w.action(ctx, c, containerSpec{}, tcp); err == nil {
		t.Fatal("tcpSocket passed on a closed port")
	}
}

func TestExecProbeTimeoutEndsTheWholeCommand(t *testing.T) {
	// A stand-in for proot whose child outlives it and holds the output pipe.
	proot := filepath.Join(t.TempDir(), "proot")
	if err := os.WriteFile(proot, []byte("#!/bin/sh\nsleep 60 &\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pod := testPod("main")
	p, _ := testPods(t, Config{Proot: proot}, pod)
	w := newWorker(context.Background(), p, pod)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	spec := containerSpec{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Log: filepath.Join(t.TempDir(), "0.log")}
	if err := w.action(ctx, &corev1.Container{}, spec, corev1.LifecycleHandler{Exec: &corev1.ExecAction{Command: []string{"true"}}}); err == nil {
		t.Fatal("a timed-out exec probe passed")
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the probe took %s after its timeout", took)
	}
}

func TestExecHandlerEndsWithItsCommand(t *testing.T) {
	pod := testPod("main")
	p, _ := testPods(t, fakeProot(t), pod)
	w := newWorker(context.Background(), p, pod)
	spec := containerSpec{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Env: []string{"PATH=" + os.Getenv("PATH")},
		Log: filepath.Join(t.TempDir(), "0.log")}
	for script, passes := range map[string]bool{"sleep 5 >/dev/null 2>&1 & exit 0": true, "sleep 5 >/dev/null 2>&1 & exit 3": false} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := w.action(ctx, &corev1.Container{}, spec, corev1.LifecycleHandler{Exec: &corev1.ExecAction{Command: []string{"sh", "-c", script}}})
		if (err == nil) != passes || ctx.Err() != nil {
			t.Errorf("%q: %v (%v)", script, err, ctx.Err())
		}
		cancel()
	}
}

func TestImageUserByNameOrNumber(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/passwd"), []byte("root:x:0:0::/root:/bin/sh\nmodel:x:1000:1001::/home/model:/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/group"), []byte("root:x:0:\nvideo:x:44:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for spec, want := range map[string][2]int64{"": {0, 0}, "65532": {65532, 0}, "65532:65532": {65532, 65532},
		"model": {1000, 1001}, "model:video": {1000, 44}, "12:video": {12, 44}} {
		uid, gid, err := imageUser(root, spec)
		if err != nil || [2]int64{uid, gid} != want {
			t.Errorf("imageUser(%q) = %d, %d, %v; want %v", spec, uid, gid, err, want)
		}
	}
	if _, _, err := imageUser(root, "nobody"); err == nil {
		t.Error("a user the image does not have was accepted")
	}
}
