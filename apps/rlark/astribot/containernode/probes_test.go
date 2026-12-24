package containernode

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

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
	httpGet := corev1.LifecycleHandler{HTTPGet: &corev1.HTTPGetAction{Scheme: corev1.URISchemeHTTP, Path: "/healthz", Port: intstr.FromString("http"),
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

// Each probe acts on the results its thresholds let count: startup holds the others back, readiness follows, and a
// failed liveness probe ends the run.
func TestProbesStartReadyAndRestart(t *testing.T) {
	pod := testPod("main")
	p, _ := testPods(t, fakeProot(t), pod)
	w := newWorker(context.Background(), p, pod)
	flags := t.TempDir()
	probe := func(file string) *corev1.Probe {
		return &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"test", "-e", filepath.Join(flags, file)}}},
			PeriodSeconds: 1, TimeoutSeconds: 1, SuccessThreshold: 1, FailureThreshold: 3}
	}
	c := &pod.Spec.Containers[0]
	c.StartupProbe, c.LivenessProbe, c.ReadinessProbe = probe("started"), probe("alive"), probe("ready")
	c.ReadinessProbe.FailureThreshold, c.LivenessProbe.FailureThreshold = 1, 1
	touch := func(file string) {
		if err := os.WriteFile(filepath.Join(flags, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st := &container{state: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	state := func() (started, ready, ended bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		return st.started, st.ready, st.state.Terminated != nil
	}
	reach := func(what string, reached func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !reached(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("not %s", what)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	touch("alive")
	spec := containerSpec{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Env: []string{"PATH=" + os.Getenv("PATH")}, Log: filepath.Join(t.TempDir(), "0.log")}
	go probedRun{w, pod, c, st, spec}.probe(ctx)
	time.Sleep(200 * time.Millisecond)
	if started, _, _ := state(); started {
		t.Fatal("started before its startup probe passed")
	}
	touch("started")
	reach("started", func() bool { started, _, _ := state(); return started })
	if _, ready, _ := state(); ready {
		t.Fatal("ready before its readiness probe passed")
	}
	touch("ready")
	reach("ready", func() bool { _, ready, _ := state(); return ready })
	os.Remove(filepath.Join(flags, "ready"))
	reach("unready", func() bool { _, ready, _ := state(); return !ready })
	os.Remove(filepath.Join(flags, "alive"))
	reach("ended", func() bool { _, _, ended := state(); return ended })
}
