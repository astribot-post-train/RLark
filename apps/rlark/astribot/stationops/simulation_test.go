package stationops_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/iam"
	ops "github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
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

type deviceFixture struct {
	uid   string
	calls int
}

func (d *deviceFixture) CurrentUID(context.Context) (string, error) { return d.uid, nil }
func (d *deviceFixture) Power(context.Context, string, string) error {
	return errors.New("unexpected power action")
}
func (d *deviceFixture) Pose(context.Context, string, string) error {
	return errors.New("unexpected pose action")
}
func (d *deviceFixture) Restart(_ context.Context, uid, id string) error {
	if uid != d.uid || id != "simulated-request" {
		return ops.ErrTarget
	}
	d.calls++
	return nil
}

func TestStationOperatorThroughIAMGatewayAndSimulatedDevice(t *testing.T) {
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	store := &sessionFixture{role: "robot-operator"}
	identity := iam.NewServer(store, time.Hour, false, nil, nil)
	if err := identity.ConfigureStationOperator(private); err != nil {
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
	robot := &deviceFixture{uid: "replacement"}
	executor := ops.Executor{
		ClusterID: "member", NodeName: "robot", Robot: robot,
		Journal: ops.KubernetesExecutionJournal{Results: kube.CoreV1().ConfigMaps("simulated-results")},
	}
	if state, err := executor.Execute(t.Context(), command); state != ops.ExecutionRefused || !errors.Is(err, ops.ErrTarget) || robot.calls != 0 {
		t.Fatalf("replacement: state=%s error=%v calls=%d", state, err, robot.calls)
	}
	robot.uid = "original"
	for i := 0; i < 2; i++ {
		if state, err := executor.Execute(t.Context(), command); state != ops.ExecutionSucceeded || err != nil {
			t.Fatalf("original: state=%s error=%v", state, err)
		}
	}
	if robot.calls != 1 {
		t.Fatalf("mock robot received %d restarts", robot.calls)
	}
}
