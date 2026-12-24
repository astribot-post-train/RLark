package gateway

import (
	"net/http/httptest"
	"strings"
	"testing"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ktesting "k8s.io/client-go/testing"
)

func TestARobotIsAskedToChangeHands(t *testing.T) {
	gin.SetMode(gin.TestMode)
	machine := func(phase, problem string) *unstructured.Unstructured {
		m := handlerMachine("lab-01", phase, problem, "")
		_ = unstructured.SetNestedField(m.Object, "s1u-314", "status", "nodeName")
		_ = unstructured.SetNestedField(m.Object, "cluster", "status", "clusterID")
		_ = unstructured.SetNestedField(m.Object, map[string]interface{}{"clusterID": "cluster", "holder": "vendor", "requestedBy": "bob", "requestedAt": "2026-12-01T00:00:00Z"}, "spec", "admit")
		return m
	}
	node := func(claim string) *unstructured.Unstructured {
		n := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "rlinf.io/v1alpha1", "kind": "Node", "metadata": map[string]interface{}{"name": "s1u-314", "namespace": "agent"}}}
		if claim != "" {
			n.SetLabels(map[string]string{"rlark.io/robot-claim": claim})
		}
		return n
	}
	for _, tc := range []struct {
		name, body, phase, problem, claim string
		status                            int
	}{
		{"taken over", `{"holder":"rlark"}`, "Joined", "", "", 202},
		{"asked again after it stopped", `{"holder":"rlark"}`, "Admitted", "JoinBlocked", "", 202},
		{"is the vendor's already", `{"holder":"vendor"}`, "Joined", "", "", 200},
		{"changing hands", `{"holder":"rlark"}`, "Admitted", "", "", 409},
		{"returned while a Run holds it", `{"holder":"vendor"}`, "Admitted", "JoinBlocked", "run-1", 202},
		{"nobody", `{"holder":"me"}`, "Joined", "", "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster("cluster", "agent"), machine(tc.phase, tc.problem), node(tc.claim))}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1u-314/robot-holder?namespace=agent", strings.NewReader(tc.body))
			c.Params = gin.Params{{Key: "name", Value: "s1u-314"}}
			c.Set(authRoleKey, "admin")
			c.Set(authSubjectKey, "alice")
			g.handleSetRobotHolder(c)
			if recorder.Code != tc.status || tc.status == 409 && !strings.Contains(recorder.Body.String(), `"reason":"ChangingHands"`) {
				t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
			}
			stored, err := g.stationClient.Resource(stationresource.MachineGVR).Namespace(identity.StationNamespace).Get(t.Context(), "lab-01", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			holder, _, _ := unstructured.NestedString(stored.Object, "spec", "admit", "holder")
			want := "vendor" // as it was
			if tc.status == 202 {
				want = strings.Split(tc.body, `"`)[3] // as asked
			}
			if holder != want {
				t.Fatalf("the Machine is to be held by %s, not %s", want, holder)
			}
		})
	}
}

// A robot that joined before robots could change hands has no holder on its Machine: its NodeAdmission's says it is
// RLark's, so it can be returned; with neither, it is refused.
func TestARobotJoinedBeforeItCouldChangeHandsIsReturnedAsItsAdmissionSays(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, admitted, phase, problem string
		status                         int
	}{
		{"held by RLark", "rlark", "Joined", "", 202},
		{"nobody said", "", "Joined", "", 409},
		{"its Machine still naming a join that stopped", "rlark", "Admitted", "JoinBlocked", 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := handlerMachine("lab-01", tc.phase, tc.problem, "")
			_ = unstructured.SetNestedField(machine.Object, "s1u-014", "status", "nodeName")
			_ = unstructured.SetNestedField(machine.Object, "cluster", "status", "clusterID")
			labels := map[string]interface{}{"rlark.io/robot-id": "s1u_014"}
			if tc.admitted != "" {
				labels["rlark.io/robot-holder"] = tc.admitted
			}
			admission := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission",
				"metadata": map[string]interface{}{"name": "s1u-014", "namespace": "agent"}, "spec": map[string]interface{}{"labels": labels}}}
			g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster("cluster", "agent"), machine, admission)}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1u-014/robot-holder?namespace=agent", strings.NewReader(`{"holder":"vendor"}`))
			c.Params = gin.Params{{Key: "name", Value: "s1u-014"}}
			c.Set(authRoleKey, "admin")
			c.Set(authSubjectKey, "alice")
			g.handleSetRobotHolder(c)
			if recorder.Code != tc.status || tc.status == 409 && !strings.Contains(recorder.Body.String(), `"reason":"NoHolder"`) {
				t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
			}
			stored, _ := g.stationClient.Resource(stationresource.MachineGVR).Namespace(identity.StationNamespace).Get(t.Context(), "lab-01", metav1.GetOptions{})
			if holder, _, _ := unstructured.NestedString(stored.Object, "spec", "admit", "holder"); (holder == "vendor") != (tc.status == 202) {
				t.Fatalf("the Machine is to be held by %q", holder)
			}
			// Its admission is whole: the API server refuses one without the cluster.
			if cluster, _, _ := unstructured.NestedString(stored.Object, "spec", "admit", "clusterID"); tc.status == 202 && cluster != "cluster" {
				t.Fatalf("the Machine is admitted to %q", cluster)
			}
		})
	}
}

// A status write between the read and the update (a discovery sighting) does not fail the ask; another asker's
// write to its spec still does.
func TestARobotChangesHandsThroughAStatusWriteButNotThroughAnotherAsker(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name         string
		meanwhile    func(machine *unstructured.Unstructured)
		status       int
		storedHolder string
	}{
		{"seen by discovery meanwhile", func(m *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(m.Object, "2027-01-15T08:01:00Z", "status", "entry", "lastSeen")
		}, 202, "rlark"},
		{"returned by another asker meanwhile", func(m *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(m.Object, "carol", "spec", "admit", "requestedBy")
		}, 409, "vendor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := handlerMachine("lab-01", "Joined", "", "")
			_ = unstructured.SetNestedField(machine.Object, "s1u-314", "status", "nodeName")
			_ = unstructured.SetNestedField(machine.Object, "cluster", "status", "clusterID")
			_ = unstructured.SetNestedField(machine.Object, map[string]interface{}{"clusterID": "cluster", "holder": "vendor", "requestedBy": "bob", "requestedAt": "2026-12-01T00:00:00Z"}, "spec", "admit")
			client := stationHandlerClient(stationHandlerCluster("cluster", "agent"), machine)
			conflicted := false
			client.PrependReactor("patch", "machines", func(ktesting.Action) (bool, runtime.Object, error) {
				if conflicted {
					return false, nil, nil
				}
				conflicted = true
				written := machine.DeepCopy()
				tc.meanwhile(written)
				if err := client.Tracker().Update(stationresource.MachineGVR, written, identity.StationNamespace); err != nil {
					t.Fatal(err)
				}
				return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "machines"}, "lab-01", nil)
			})
			g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1u-314/robot-holder?namespace=agent", strings.NewReader(`{"holder":"rlark"}`))
			c.Params = gin.Params{{Key: "name", Value: "s1u-314"}}
			c.Set(authRoleKey, "admin")
			c.Set(authSubjectKey, "alice")
			g.handleSetRobotHolder(c)
			if recorder.Code != tc.status || tc.status == 409 && !strings.Contains(recorder.Body.String(), `"reason":"ChangedMeanwhile"`) {
				t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
			}
			stored, _ := client.Resource(stationresource.MachineGVR).Namespace(identity.StationNamespace).Get(t.Context(), "lab-01", metav1.GetOptions{})
			if holder, _, _ := unstructured.NestedString(stored.Object, "spec", "admit", "holder"); holder != tc.storedHolder {
				t.Fatalf("the Machine is to be held by %q", holder)
			}
		})
	}
}

// A robot that does not answer is returned offline: the Machine says so, and station-controller returns it without
// the robot. Only a return is offline.
func TestARobotThatDoesNotAnswerIsReturnedOffline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"its return stopped at the robot", `{"holder":"vendor","offline":true}`, 202},
		{"a takeover is never offline", `{"holder":"rlark","offline":true}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := handlerMachine("lab-01", "Admitted", "NodeUnreachable", "")
			_ = unstructured.SetNestedField(machine.Object, "s1u-093", "status", "nodeName")
			_ = unstructured.SetNestedField(machine.Object, "cluster", "status", "clusterID")
			_ = unstructured.SetNestedField(machine.Object, map[string]interface{}{"clusterID": "cluster", "holder": "vendor", "requestedBy": "bob", "requestedAt": "2026-12-08T00:00:00Z"}, "spec", "admit")
			g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster("cluster", "agent"), machine)}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1u-093/robot-holder?namespace=agent", strings.NewReader(tc.body))
			c.Params = gin.Params{{Key: "name", Value: "s1u-093"}}
			c.Set(authRoleKey, "admin")
			c.Set(authSubjectKey, "alice")
			g.handleSetRobotHolder(c)
			if recorder.Code != tc.status {
				t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
			}
			stored, _ := g.stationClient.Resource(stationresource.MachineGVR).Namespace(identity.StationNamespace).Get(t.Context(), "lab-01", metav1.GetOptions{})
			if offline, _, _ := unstructured.NestedBool(stored.Object, "spec", "admit", "offline"); offline != (tc.status == 202) {
				t.Fatalf("the Machine is offline: %v", offline)
			}
		})
	}
}
