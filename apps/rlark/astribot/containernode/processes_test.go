package containernode

import (
	"bytes"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// alive reports whether pid runs (a zombie does not).
func alive(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err == nil && !strings.Contains(string(stat), ") Z ")
}

func TestStopEscalatesAndReachesTheGroup(t *testing.T) {
	// The child drops its environment, so only the group reaches it; the
	// shell ignores SIGTERM, so only SIGKILL after the grace period ends it.
	s := testSpec(t, `env -i sleep 1000 & echo $!; trap "" TERM; while :; do sleep 0.05; done`)
	cmd, err := start(fakeProot(t), s)
	if err != nil {
		t.Fatal(err)
	}
	var child int
	for deadline := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var out bytes.Buffer
		readLog(s.Log, corev1.PodLogOptions{}, &out, nil)
		child, _ = strconv.Atoi(strings.TrimSpace(out.String()))
	}
	began := time.Now()
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	stop(s.Marker, cmd.Process.Pid, exited, 300*time.Millisecond)
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Fatalf("stop returned after %v, before the grace period", took)
	}
	<-exited
	if status := cmd.ProcessState.Sys().(syscall.WaitStatus); !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("container ended with %v, want SIGKILL", cmd.ProcessState)
	}
	for deadline := time.Now().Add(2 * time.Second); alive(child); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d outlived stop", child)
		}
	}
}

func TestStopReturnsWhenTheContainerExits(t *testing.T) {
	// Only the main process is asked to end, as in a runtime: its child says so if it is as well.
	s := testSpec(t, `sh -c 'trap "echo child asked" TERM; while :; do sleep 0.05; done' & trap "echo main asked; exit 0" TERM; echo up; while :; do sleep 0.05; done`)
	cmd, err := start(fakeProot(t), s)
	if err != nil {
		t.Fatal(err)
	}
	logged := func() string {
		var out bytes.Buffer
		readLog(s.Log, corev1.PodLogOptions{}, &out, nil)
		return out.String()
	}
	for deadline := time.Now().Add(5 * time.Second); logged() == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	began := time.Now()
	stop(s.Marker, cmd.Process.Pid, exited, time.Minute)
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("stop took %v for a container that exits on SIGTERM", took)
	}
	waitLogged(t, s)
	if logged() != "up\nmain asked\n" {
		t.Fatalf("the container said %q", logged())
	}
}

func TestKillLeftovers(t *testing.T) {
	cmd := exec.Command("sleep", "1000")
	cmd.Env = []string{markerVariable + "=earlier/main"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- cmd.Wait() }()
	go killLeftovers(t.Context())
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("leftover was not killed")
	}
}

// A container's proot names its root on its command line, which anyone can
// read: its processes are found also when their environment cannot be.
func TestProcessesFindsAContainersProotByItsRoot(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "sleep 30; :", "-r", "/w/pods/uid-1/containers/main/rootfs")
	cmd.Args[0] = "proot"
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(processes(func(m string) bool { return m == "uid-1/main" }), cmd.Process.Pid) {
		if time.Now().After(deadline) {
			t.Fatal("the proot of uid-1/main is not listed")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
