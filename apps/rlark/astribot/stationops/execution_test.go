package stationops

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func executionsFixture() KubernetesExecutionJournal {
	return KubernetesExecutionJournal{Results: fake.NewSimpleClientset().CoreV1().ConfigMaps("station-execution-fixture")}
}

func stateOf(t *testing.T, journal KubernetesExecutionJournal, command Command) ExecutionState {
	t.Helper()
	state, err := journal.Lookup(t.Context(), command.Request)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestCommandIsWrittenOnlyOnTheCurrentNodeAndOnce(t *testing.T) {
	command := Command{
		Request: Request{ID: "op-id", Target: Target{ClusterID: "cluster-a", Name: "robot", NodeUID: "robot-uid"}},
		Actor:   "user-1", Kind: "machine-restart",
	}
	// device counts the patches of its robot's Node, each answered with failure when there is one.
	device := func(failure error) (*fake.Clientset, *atomic.Int32) {
		node := robotNode("robot")
		node.Labels[stationRestartReady] = "robot-uid"
		member, patches := fake.NewSimpleClientset(node), new(atomic.Int32)
		member.PrependReactor("patch", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
			patches.Add(1)
			return failure != nil, nil, failure
		})
		return member, patches
	}
	robotOf := func(member *fake.Clientset) MemberRobot {
		return MemberRobot{Nodes: member.CoreV1().Nodes(), Name: "robot", IssuedAt: time.Now()}
	}
	t.Run("duplicate delivery", func(t *testing.T) {
		member, patches := device(nil)
		journal, robot := executionsFixture(), robotOf(member)
		var group sync.WaitGroup
		for range 10 {
			group.Go(func() {
				if err := execute(t.Context(), journal, robot, command); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		err := execute(t.Context(), journal, robot, command)
		if state := stateOf(t, journal, command); err != nil || state != ExecutionSucceeded || patches.Load() != 1 {
			t.Fatalf("state %s, written %d times, error %v", state, patches.Load(), err)
		}
	})
	t.Run("replacement before the claim", func(t *testing.T) {
		member, patches := device(nil)
		journal, replaced := executionsFixture(), command
		replaced.NodeUID = "an-earlier-node"
		err := execute(t.Context(), journal, robotOf(member), replaced)
		if state := stateOf(t, journal, replaced); !errors.Is(err, ErrTarget) || state != ExecutionPending || patches.Load() != 0 {
			t.Fatalf("state %s, written %d times, error %v", state, patches.Load(), err)
		}
	})
	t.Run("replacement during claim", func(t *testing.T) {
		member, patches := device(nil)
		results := fake.NewSimpleClientset()
		results.PrependReactor("create", "configmaps", func(ktesting.Action) (bool, runtime.Object, error) {
			replacement := robotNode("robot")
			replacement.UID = "replacement"
			return false, nil, member.Tracker().Update(corev1.SchemeGroupVersion.WithResource("nodes"), replacement, "")
		})
		journal := KubernetesExecutionJournal{Results: results.CoreV1().ConfigMaps("results")}
		err := execute(t.Context(), journal, robotOf(member), command)
		if state := stateOf(t, journal, command); !errors.Is(err, ErrTarget) || state != ExecutionRefused || patches.Load() != 0 {
			t.Fatalf("state %s, written %d times, error %v", state, patches.Load(), err)
		}
	})
	t.Run("lost reply is not replayed", func(t *testing.T) {
		member, patches := device(errors.New("fixture lost reply"))
		journal, robot := executionsFixture(), robotOf(member)
		err := execute(t.Context(), journal, robot, command)
		if state := stateOf(t, journal, command); state != ExecutionExecuting || err == nil {
			t.Fatalf("initial result %s, error %v", state, err)
		}
		err = execute(t.Context(), journal, robot, command)
		if state := stateOf(t, journal, command); err != nil || state != ExecutionExecuting || patches.Load() != 1 {
			t.Fatalf("state %s, written %d times, error %v", state, patches.Load(), err)
		}
	})
}
