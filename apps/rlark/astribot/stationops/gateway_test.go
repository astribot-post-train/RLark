package stationops

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

type membersFixture map[string]kubernetes.Interface

func (f membersFixture) MemberClient(_ context.Context, id string) (kubernetes.Interface, error) {
	return f[id], nil
}

func TestStationGatewayRejectsWrongTargetsAndDeduplicatesCommands(t *testing.T) {
	key, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	record := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
		"metadata": map[string]any{"name": "robot", "namespace": "member-a"},
		"spec":     map[string]any{"clusterID": "cluster-a", "nodeUID": "original"},
		"status":   map[string]any{"phase": "Enrolled"},
	}}
	cluster := func(name, namespace string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "rlinf.io/v1alpha1", "kind": "Cluster",
			"metadata": map[string]any{"name": name, "uid": name + "-uid"}, "spec": map[string]any{"agentNamespace": namespace},
		}}
	}
	management := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{stationresource.RLarkClusterGVR: "ClusterList", stationresource.NetworkEnrollmentGVR: "NetworkEnrollmentList"},
		cluster("cluster-a", "member-a"), cluster("cluster-b", "member-b"), record)
	excluded := record.DeepCopy()
	excluded.SetNamespace("member-b")
	if err := unstructured.SetNestedField(excluded.Object, "cluster-b", "spec", "clusterID"); err != nil {
		t.Fatal(err)
	}
	if _, err := management.Resource(stationresource.NetworkEnrollmentGVR).Namespace("member-b").Create(t.Context(), excluded, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	scope := ScopeRecord(false, map[string]string{"cluster-a": "cluster-a-uid"})
	scopeStore := kubefake.NewSimpleClientset(scope).CoreV1().ConfigMaps(identity.StationOperatorNamespace)
	device := kubefake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "robot", UID: "original", Labels: map[string]string{"rlark.io/robot-model": "s1u", stationRestartReady: "original"},
	}})
	journal := kubefake.NewSimpleClientset().CoreV1().ConfigMaps("station-command-fixture")
	mux := http.NewServeMux()
	targets := KubernetesTargets{Management: management, Members: membersFixture{"cluster-a": device, "cluster-b": device}, Scope: scopeStore}
	ReadRoutes{Targets: targets}.Register(mux)
	CommandRoutes{
		Targets: targets,
		Journal: KubernetesJournal{Commands: journal},
		Restarts: RestartQueue{Commands: KubernetesJournal{Commands: journal},
			Reservations: kubefake.NewSimpleClientset().CoreV1().ConfigMaps("restart"), Members: membersFixture{"cluster-a": device}},
	}.Register(mux)
	gateway := NewGateway(key, mux)
	sign := func(method, uri string, now time.Time) string {
		t.Helper()
		token, err := SignRequest(private, "iam-user-1", method, uri, now)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	call := func(method, uri, body, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, uri, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-IAM-User", "spoofed")
		recorder := httptest.NewRecorder()
		gateway.ServeHTTP(recorder, request)
		return recorder
	}

	const clusters = "/api/v1/clusters"
	list := call("GET", clusters, "", sign("GET", clusters, time.Now()))
	var inventory struct{ Data []member }
	if err := json.Unmarshal(list.Body.Bytes(), &inventory); err != nil || list.Code != 200 ||
		len(inventory.Data) != 1 || inventory.Data[0].ID != "cluster-a" {
		t.Fatalf("scoped listing: HTTP %d %s", list.Code, list.Body)
	}
	listed := call("GET", nodesPath, "", sign("GET", nodesPath, time.Now()))
	var page stationPage
	if err := json.Unmarshal(listed.Body.Bytes(), &page); err != nil || listed.Code != 200 || len(page.Items) != 1 ||
		page.Items[0].Metadata.Name != "robot" || page.Items[0].Metadata.Namespace != "member-a" {
		t.Fatalf("node list for rlarkctl: HTTP %d %s", listed.Code, listed.Body)
	}
	const outsideNode = nodesPath + "/robot/cameras?cluster_id=cluster-b&namespace=member-b&node_uid=original"
	if got := call("GET", outsideNode, "", sign("GET", outsideNode, time.Now())).Code; got != http.StatusConflict {
		t.Fatalf("outside member node: HTTP %d", got)
	}
	// A queued command created before a narrower scope was installed still
	// goes through the same boundary before the dispatcher opens a writer.
	dispatcher := Dispatcher{Targets: targets, Writers: membersFixture{"cluster-b": device},
		Results: KubernetesExecutionJournal{Results: kubefake.NewSimpleClientset().CoreV1().ConfigMaps("results")}}
	outside := Command{Actor: "iam-user-1", Kind: "power", Value: "off", Request: Request{
		ID: "old-request", Target: Target{ClusterID: "cluster-b", Name: "robot", NodeUID: "original"},
	}}
	before := len(device.Actions())
	if err := dispatcher.deliver(t.Context(), outside, time.Now()); !errors.Is(err, ErrTarget) || len(device.Actions()) != before {
		t.Fatalf("dispatcher reached an out-of-scope member: %v", err)
	}

	const restart = "/api/v1/rlinf.io/v1alpha1/nodes/robot/machine-restart?namespace=member-a"
	const input = `{"cluster_id":"cluster-a","node_uid":"original","request_id":"req-1"}`
	token := sign("POST", restart, time.Now())
	for _, test := range []struct {
		name, method, uri, token string
		status                   int
	}{
		{"scope", "GET", "/api/v1/users", sign("GET", "/api/v1/users", time.Now()), 403},
		{"node patch", "PATCH", "/api/v1/rlinf.io/v1alpha1/nodes/robot", sign("PATCH", "/api/v1/rlinf.io/v1alpha1/nodes/robot", time.Now()), 403},
		{"method binding", "GET", restart, token, 401},
		{"namespace binding", "POST", strings.ReplaceAll(restart, "member-a", "member-b"), token, 401},
		{"expiry", "POST", restart, sign("POST", restart, time.Now().Add(-time.Minute)), 401},
		{"native token", "POST", restart, "rlsa.fixture.token", 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := call(test.method, test.uri, input, test.token).Code; got != test.status {
				t.Errorf("got HTTP %d, want %d", got, test.status)
			}
		})
	}
	outsideRestart := strings.ReplaceAll(restart, "member-a", "member-b")
	if got := call("POST", outsideRestart, strings.ReplaceAll(input, "cluster-a", "cluster-b"), sign("POST", outsideRestart, time.Now())).Code; got != 409 {
		t.Fatalf("wrong cluster: HTTP %d", got)
	}

	responses := make(chan *httptest.ResponseRecorder, 8)
	var requests sync.WaitGroup
	for i := 0; i < cap(responses); i++ {
		requests.Go(func() { responses <- call("POST", restart, input, token) })
	}
	requests.Wait()
	close(responses)
	newRecords := 0
	for response := range responses {
		var ack receipt
		if err := json.Unmarshal(response.Body.Bytes(), &ack); err != nil || response.Code != 202 {
			t.Fatalf("expected accepted request: %d %s", response.Code, response.Body)
		}
		if ack.Created {
			newRecords++
		}
	}
	entries, err := journal.List(t.Context(), metav1.ListOptions{})
	if err != nil || len(entries.Items) != 1 || newRecords != 1 {
		t.Fatalf("duplicate submit: entries=%v created=%d error=%v", entries, newRecords, err)
	}
	var command Command
	if err := json.Unmarshal([]byte(entries.Items[0].Data[commandDataKey]), &command); err != nil || command.Actor != "iam-user-1" {
		t.Fatalf("persisted command has invalid actor: %v", err)
	}
	if got := call("POST", restart, strings.ReplaceAll(input, "req-1", "competing"), token).Code; got != http.StatusConflict {
		t.Fatalf("different restart while first reservation is active: HTTP %d", got)
	}

	const power = "/api/v1/rlinf.io/v1alpha1/robots/power"
	result := call("PUT", power, `{"desired":"off","robots":[{"cluster_id":"cluster-a","name":"robot","node_uid":"original","request_id":"req-1"}]}`, sign("PUT", power, time.Now()))
	var batch []receipt
	if err := json.Unmarshal(result.Body.Bytes(), &batch); err != nil || len(batch) != 1 || batch[0].Status != 409 {
		t.Fatalf("same request ID with different command: %d %s", result.Code, result.Body)
	}

	if err := device.CoreV1().Nodes().Delete(t.Context(), "robot", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := device.CoreV1().Nodes().Create(t.Context(), &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "robot", UID: "replacement", Labels: map[string]string{"rlark.io/robot-model": "s1u", stationRestartReady: "original"},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := call("POST", restart, strings.ReplaceAll(input, "req-1", "req-2"), token).Code; got != 409 {
		t.Fatalf("same-name replacement: HTTP %d", got)
	}
	if err := scopeStore.Delete(t.Context(), ScopeName, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", clusters, "", sign("GET", clusters, time.Now())).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("missing scope: HTTP %d", got)
	}
}
