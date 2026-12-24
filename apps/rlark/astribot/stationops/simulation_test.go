package stationops_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/iam"
	ops "github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type sessionFixture struct {
	iam.Store
	role iam.Role
}

func (f *sessionFixture) GetSession(context.Context, string, time.Time) (iam.Session, iam.User, error) {
	return iam.Session{}, iam.User{ID: "simulated-human", Username: "simulated-human", Role: f.role}, nil
}
func (f *sessionFixture) InsertAudit(context.Context, iam.AuditEvent) error { return nil }

type targetFixture struct{}

func (targetFixture) Resolve(_ context.Context, target ops.Target) (string, error) {
	if target != (ops.Target{ClusterID: "member", Name: "robot", NodeUID: "original"}) {
		return "", ops.ErrTarget
	}
	return "rlark-agent-member", nil
}

type membersFixture map[string]kubernetes.Interface

func (f membersFixture) MemberClient(_ context.Context, id string) (kubernetes.Interface, error) {
	return f[id], nil
}

// deviceFixture is the member cluster of one robot, and counts the intents written on its Node.
type deviceFixture struct {
	*kubefake.Clientset
	intents int
}

func newDevice(uid string) *deviceFixture {
	device := &deviceFixture{Clientset: kubefake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "robot", UID: types.UID(uid), ResourceVersion: "1",
		Labels: map[string]string{"rlark.io/robot-model": "s1u", "station.rlark.io/operator-restart": uid},
	}})}
	device.PrependReactor("patch", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
		device.intents++
		return false, nil, nil
	})
	return device
}

func TestStationOperatorThroughIAMGatewayAndSimulatedDevice(t *testing.T) {
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	store := &sessionFixture{role: "robot-operator"}
	identity := iam.NewServer(store, time.Hour, false, nil, nil)
	if err := identity.ConfigureStationOperator(private, ""); err != nil {
		t.Fatal(err)
	}
	kube := kubefake.NewSimpleClientset()
	commands := kube.CoreV1().ConfigMaps("simulated-commands")
	mux := http.NewServeMux()
	ops.CommandRoutes{Targets: targetFixture{}, Journal: ops.KubernetesJournal{Commands: commands}, Restarts: ops.KubernetesJournal{Commands: commands}}.Register(mux)
	gateway := ops.NewGateway(key, mux)

	const action = "/api/v1/rlinf.io/v1alpha1/nodes/robot/machine-restart?namespace=rlark-agent-member"
	order := func(path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/internal/authorize", nil)
		request.Header.Set("Authorization", "Bearer fixture")
		request.Header.Set("X-Original-Method", http.MethodPost)
		request.Header.Set("X-Original-URI", path)
		answer := httptest.NewRecorder()
		identity.Handler().ServeHTTP(answer, request)
		if answer.Code != http.StatusOK {
			return answer
		}
		request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(
			`{"cluster_id":"member","node_uid":"original","request_id":"simulated-request"}`))
		request.Header.Set("Authorization", "Bearer "+answer.Header().Get("X-IAM-Upstream"))
		answer = httptest.NewRecorder()
		gateway.ServeHTTP(answer, request)
		return answer
	}
	if result := order("/api/v1/rlinf.io/v1alpha1/jobs"); result.Code != 403 {
		t.Fatalf("unrelated write: %d", result.Code)
	}
	store.role = iam.RoleViewer
	if result := order(action); result.Code != 403 {
		t.Fatalf("viewer restart: %d", result.Code)
	}
	store.role = "robot-operator"
	for i := 0; i < 2; i++ {
		if result := order(action); result.Code != 202 {
			t.Fatalf("restart request: %d %s", result.Code, result.Body)
		}
	}
	all, err := commands.List(t.Context(), metav1.ListOptions{})
	if err != nil || len(all.Items) != 1 {
		t.Fatalf("want one command: error %v, have %d", err, len(all.Items))
	}
	var command ops.Command
	if err := json.Unmarshal([]byte(all.Items[0].Data["command.json"]), &command); err != nil {
		t.Fatal(err)
	}
	// The fake API server does not date the record, and the dispatcher sends only a recent one.
	record := all.Items[0].DeepCopy()
	record.CreationTimestamp = metav1.Now()
	if _, err := commands.Update(t.Context(), record, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	results := ops.KubernetesExecutionJournal{Results: kube.CoreV1().ConfigMaps("simulated-results")}
	dispatch := func(device *deviceFixture) ops.ExecutionState {
		t.Helper()
		dispatcher := ops.Dispatcher{Commands: commands, Results: results, Targets: targetFixture{}, Writers: membersFixture{"member": device}}
		if err := dispatcher.Once(t.Context()); err != nil {
			t.Fatal(err)
		}
		state, err := results.Lookup(t.Context(), command.Request)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	replacement := newDevice("replacement")
	if state := dispatch(replacement); state != ops.ExecutionPending || replacement.intents != 0 {
		t.Fatalf("replacement: state=%s intents=%d", state, replacement.intents)
	}
	original := newDevice("original")
	for range 2 {
		if state := dispatch(original); state != ops.ExecutionSucceeded {
			t.Fatalf("original: state=%s", state)
		}
	}
	if original.intents != 1 {
		t.Fatalf("the robot received %d restarts", original.intents)
	}
}
