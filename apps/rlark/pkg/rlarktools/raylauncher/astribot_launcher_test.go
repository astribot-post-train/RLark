package raylauncher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestNoRoleRunsOnlyScriptsWithoutRay(t *testing.T) {
	t.Setenv("RLARK_RUN_SCRIPT", "run")
	old := commandRunner
	defer func() { commandRunner = old }()
	calls := make(chan []string, 4)
	commandRunner = func(_ context.Context, executable string, args ...string) error {
		calls <- append([]string{executable}, args...)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		// The Ray binary does not exist: a Task without a Ray role must not need it.
		done <- Run(ctx, Config{RayBinary: filepath.Join(t.TempDir(), "missing-ray"), BashBinary: "/bin/bash", PythonBinary: "python", Prepared: true})
	}()
	if call := <-calls; !reflect.DeepEqual(call, []string{"/bin/bash", "-c", "run"}) {
		t.Fatalf("call=%#v, want the run script", call)
	}
	select {
	case err := <-done:
		t.Fatalf("launcher exited before cancellation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("unexpected calls after the run script: %#v", <-calls)
	}
}

// In a Kubernetes Job's Pod the launcher ends as its script does, and the rank is the Pod's index in the Job: the
// Pod's name ends in random characters, which may be all digits.
func TestLauncherEndsWithItsScriptInAKubernetesJob(t *testing.T) {
	t.Setenv("JOB_COMPLETION_INDEX", "1")
	t.Setenv("POD_NAME", "task-1-42424")
	t.Setenv("RLARK_NODE_RANK_START", "2")
	t.Setenv("RLINF_NODE_RANK", "")
	for script, want := range map[string]int{"exit 0": 0, "exit 3": 3, "false": 1} {
		t.Setenv("RLARK_RUN_SCRIPT", script)
		err := Run(context.Background(), Config{RayBinary: "ray", BashBinary: "/bin/bash", PythonBinary: "python", SelfBinary: "rlark-tools"})
		code := 0
		var exit *ExitError
		if errors.As(err, &exit) {
			code = exit.Code
		} else if err != nil {
			t.Fatal(err)
		}
		if code != want {
			t.Fatalf("%q: exit code %d, want %d", script, code, want)
		}
	}
	if rank := os.Getenv("RLINF_NODE_RANK"); rank != "3" {
		t.Fatalf("rank=%s, want 3", rank)
	}
}
