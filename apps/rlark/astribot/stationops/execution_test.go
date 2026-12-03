package stationops

import (
	"context"
	"errors"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"sync"
	"sync/atomic"
	"testing"
)

func executionsFixture() KubernetesExecutionJournal {
	return KubernetesExecutionJournal{Results: kubefake.NewSimpleClientset().CoreV1().ConfigMaps("station-execution-fixture")}
}

type robotFixture struct {
	calls   atomic.Int32
	uid     func() string
	failure error
}

func (f *robotFixture) CurrentUID(context.Context) (string, error)    { return f.uid(), nil }
func (f *robotFixture) apply() error                                  { f.calls.Add(1); return f.failure }
func (f *robotFixture) Power(context.Context, string, string) error   { return f.apply() }
func (f *robotFixture) Pose(context.Context, string, string) error    { return f.apply() }
func (f *robotFixture) Restart(context.Context, string, string) error { return f.apply() }

func TestSimulatedDeviceExecutesOnlyCurrentNodeOnce(t *testing.T) {
	command := Command{
		Request: Request{ID: "op-id", Target: Target{ClusterID: "cluster-a", Name: "robot-a", NodeUID: "original"}},
		Actor:   "user-1", Kind: "machine-restart",
	}
	t.Run("duplicate delivery", func(t *testing.T) {
		robot := &robotFixture{uid: func() string { return "original" }}
		executor := Executor{ClusterID: "cluster-a", NodeName: "robot-a", Robot: robot, Journal: executionsFixture()}
		var group sync.WaitGroup
		for i := 0; i < 10; i++ {
			group.Go(func() {
				if _, err := executor.Execute(t.Context(), command); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		state, err := executor.Execute(t.Context(), command)
		if err != nil || state != ExecutionSucceeded || robot.calls.Load() != 1 {
			t.Fatalf("state %s, executed %d times, error %v", state, robot.calls.Load(), err)
		}
	})
	t.Run("replacement during claim", func(t *testing.T) {
		var reads atomic.Int32
		robot := &robotFixture{uid: func() string {
			if reads.Add(1) == 1 {
				return "original"
			}
			return "replacement"
		}}
		executor := Executor{ClusterID: "cluster-a", NodeName: "robot-a", Robot: robot, Journal: executionsFixture()}
		state, err := executor.Execute(t.Context(), command)
		if !errors.Is(err, ErrTarget) || state != ExecutionRefused || robot.calls.Load() != 0 {
			t.Fatalf("state %s, executed %d times, error %v", state, robot.calls.Load(), err)
		}
	})
	t.Run("lost reply is not replayed", func(t *testing.T) {
		robot := &robotFixture{uid: func() string { return "original" }, failure: errors.New("fixture lost reply")}
		executor := Executor{ClusterID: "cluster-a", NodeName: "robot-a", Robot: robot, Journal: executionsFixture()}
		first, err := executor.Execute(t.Context(), command)
		if first != ExecutionExecuting || err == nil {
			t.Fatalf("initial result %s, error %v", first, err)
		}
		later, err := executor.Execute(t.Context(), command)
		if err != nil || later != ExecutionExecuting || robot.calls.Load() != 1 {
			t.Fatalf("state %s, executed %d times, error %v", later, robot.calls.Load(), err)
		}
	})
}
