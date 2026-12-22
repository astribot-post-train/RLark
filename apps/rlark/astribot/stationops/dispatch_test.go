package stationops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type resolverFunc func(context.Context, Target) (string, error)

func (f resolverFunc) Resolve(ctx context.Context, target Target) (string, error) {
	return f(ctx, target)
}

// hungMember does not answer for the robot "hung".
var hungMember = resolverFunc(func(ctx context.Context, target Target) (string, error) {
	if target.Name == "hung" {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return "agent-a", ctx.Err()
})

func powerCommand(robot, id string) Command {
	return Command{Request: Request{ID: id, Target: Target{ClusterID: "cluster-a", Name: robot, NodeUID: robot + "-uid"}},
		Kind: "power", Value: "off", Actor: "user-1"}
}

func robotNode(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "robot-uid", ResourceVersion: "1",
		Labels: map[string]string{"rlark.io/robot-model": "s1u", stationControlReady: "robot-uid"}}}
}

// stored is a command record as the API server keeps it, created when it was issued.
func stored(t *testing.T, commands *fake.Clientset, command Command, issued time.Time) {
	t.Helper()
	store := commands.CoreV1().ConfigMaps("commands")
	if _, err := (KubernetesJournal{Commands: store}).Submit(t.Context(), command, issued); err != nil {
		t.Fatal(err)
	}
	record, err := store.Get(t.Context(), commandName(command.Request), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	record.CreationTimestamp = metav1.NewTime(issued)
	if _, err := store.Update(t.Context(), record, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestHungMemberDoesNotDelayOtherRobots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		management, member := fake.NewSimpleClientset(), fake.NewSimpleClientset(robotNode("robot"))
		for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
			stored(t, management, powerCommand("hung", id), time.Now())
		}
		command := powerCommand("robot", "one")
		stored(t, management, command, time.Now())
		dispatcher := Dispatcher{
			Commands: management.CoreV1().ConfigMaps("commands"),
			Results:  KubernetesExecutionJournal{Results: management.CoreV1().ConfigMaps("results")},
			Targets:  hungMember, Writers: membersFixture{"cluster-a": member},
		}
		started := time.Now()
		if err := dispatcher.Once(t.Context()); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(started); waited > 8*time.Second {
			t.Fatalf("one pass took %s", waited)
		}
		if state, err := dispatcher.Results.Lookup(t.Context(), command.Request); err != nil || state != ExecutionSucceeded {
			t.Fatalf("the answering robot's command is %s, error %v", state, err)
		}
	})
}

func TestBatchAnswersWithinTheWriteTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		routes := CommandRoutes{Targets: hungMember, Journal: KubernetesJournal{Commands: fake.NewSimpleClientset().CoreV1().ConfigMaps("commands")}}
		request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"desired":"off","robots":[
			{"cluster_id":"cluster-a","name":"hung","node_uid":"hung-uid","request_id":"one"},
			{"cluster_id":"cluster-a","name":"robot","node_uid":"robot-uid","request_id":"two"}]}`))
		response := httptest.NewRecorder()
		started := time.Now()
		routes.power(response, request.WithContext(context.WithValue(t.Context(), actorKey{}, "user-1")))
		if waited := time.Since(started); waited >= 15*time.Second {
			t.Fatalf("answered after %s", waited)
		}
		hung, sent, _ := strings.Cut(response.Body.String(), "},{")
		if !strings.Contains(hung, `"status":503`) || !strings.Contains(sent, `"status":202`) {
			t.Fatalf("receipts: %s", response.Body)
		}
	})
}

func TestRepeatedCommandIsRefusedOnceItCannotBeDelivered(t *testing.T) {
	journal := KubernetesJournal{Commands: fake.NewSimpleClientset().CoreV1().ConfigMaps("commands")}
	for _, one := range []struct {
		id    string
		age   time.Duration
		stale bool
	}{{"recent", 10 * time.Second, false}, {"old", time.Minute, true}} {
		command := powerCommand("robot", one.id)
		if _, err := journal.Submit(t.Context(), command, time.Now().Add(-one.age)); err != nil {
			t.Fatal(err)
		}
		if _, err := journal.Submit(t.Context(), command, time.Now()); errors.Is(err, ErrConflict) != one.stale {
			t.Fatalf("%s: %v", one.id, err)
		}
	}
}

func TestSweepDeletesOldCommandsWithTheirResults(t *testing.T) {
	management := fake.NewSimpleClientset()
	results := KubernetesExecutionJournal{Results: management.CoreV1().ConfigMaps("results")}
	old, recent := powerCommand("robot", "old"), powerCommand("robot", "recent")
	stored(t, management, old, time.Now().Add(-retention-time.Minute))
	stored(t, management, recent, time.Now().Add(-time.Hour))
	for _, command := range []Command{old, recent} {
		if _, _, err := results.Claim(t.Context(), command.Request); err != nil {
			t.Fatal(err)
		}
	}
	dispatcher := Dispatcher{Commands: management.CoreV1().ConfigMaps("commands"), Results: results}
	if err := dispatcher.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	commands, _ := dispatcher.Commands.List(t.Context(), metav1.ListOptions{})
	kept, _ := results.Results.List(t.Context(), metav1.ListOptions{})
	if len(commands.Items) != 1 || commands.Items[0].Name != commandName(recent.Request) || len(kept.Items) != 1 || kept.Items[0].Name != executionName(recent.Request) {
		t.Fatalf("kept %d commands and %d results", len(commands.Items), len(kept.Items))
	}
}

func TestIntentSurvivesANodeChangeAndSaysWhenNothingWasSent(t *testing.T) {
	member := fake.NewSimpleClientset(robotNode("robot"))
	refusals := 1
	member.PrependReactor("patch", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
		if refusals == 0 {
			return false, nil, nil
		}
		refusals--
		return true, nil, apierrors.NewGenericServerResponse(http.StatusUnprocessableEntity, "", schema.GroupResource{}, "", "testing value /metadata/resourceVersion failed", 0, false)
	})
	execute := func(id string) ExecutionState {
		t.Helper()
		command := powerCommand("robot", id)
		state, _ := Executor{ClusterID: "cluster-a", NodeName: "robot", Journal: executionsFixture(),
			Robot: MemberRobot{Nodes: member.CoreV1().Nodes(), Name: "robot", IssuedAt: time.Now()}}.Execute(t.Context(), command)
		return state
	}
	if state := execute("raced"); state != ExecutionSucceeded {
		t.Fatalf("a Node changed between read and patch left the command %s", state)
	}
	refusals = 100
	if state := execute("denied"); state != ExecutionRefused {
		t.Fatalf("a refused patch left the command %s", state)
	}
	node := robotNode("robot")
	delete(node.Labels, stationControlReady)
	if err := member.Tracker().Update(corev1.SchemeGroupVersion.WithResource("nodes"), node, ""); err != nil {
		t.Fatal(err)
	}
	if state := execute("unsupported"); state != ExecutionRefused {
		t.Fatalf("a device without the protocol left the command %s", state)
	}
}

func TestHungMemberDoesNotStopTheHoldsOfOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node := robotNode("robot")
		node.Labels[stationHoldReady] = "robot-uid"
		member := fake.NewSimpleClientset(node)
		holds := Holds{Records: fake.NewSimpleClientset().CoreV1().ConfigMaps("holds")}
		target := func(cluster, robot string) Request {
			return Request{ID: "gesture", Target: Target{ClusterID: cluster, Name: robot, NodeUID: robot + "-uid"}}
		}
		requests := []Request{target("cluster-a", "robot")}
		for i := range deliveryConcurrency - 1 {
			requests = append(requests, target(fmt.Sprintf("hung-%d", i), "hung"))
		}
		for _, request := range requests {
			for _, action := range []string{"hold-begin", "hold-renew"} {
				if err := holds.Update(t.Context(), request, "user-1", action, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
		}
		cycle, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := (Dispatcher{Targets: hungMember, Writers: membersFixture{"cluster-a": member}}).DeliverHolds(cycle, holds.Records); err != nil {
			t.Fatal(err)
		}
		current, err := member.CoreV1().Nodes().Get(t.Context(), "robot", metav1.GetOptions{})
		if err != nil || current.Labels[stationLabelPrefix+"hold"] == "" {
			t.Fatalf("the hold of the answering robot was not renewed in its cycle: %v", err)
		}
	})
}
