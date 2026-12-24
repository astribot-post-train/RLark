package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

// handlerMachine is a Machine RLark has read: its entry device let it in and the computer behind it answered.
func handlerMachine(name, phase, problem, serial string) *unstructured.Unstructured {
	var n int
	_, _ = fmt.Sscanf(name[len(name)-2:], "%d", &n)
	status := map[string]interface{}{"phase": phase, "serial": serial, "inspectedAt": "2027-01-15T07:58:00Z", "nodeHostKeyFingerprint": "SHA256:x86",
		"entry": map[string]interface{}{"address": "192.168.31.56", "port": int64(22), "hostKeyFingerprint": "SHA256:entry", "hostKeyAlgorithm": "ssh-ed25519", "mac": "48:b0:2d:5c:9a:11", "lastSeen": fmt.Sprintf("2027-01-15T08:%02d:%02dZ", n/60, n%60)}}
	if problem != "" {
		status["problem"] = problem
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "Machine", "metadata": map[string]interface{}{"name": name, "namespace": "station-system"},
		"spec": map[string]interface{}{"site": "lab", "nodeClass": "s1u", "source": "Discovery"}, "status": status,
	}}
}

func TestMachinesAreListedAndAdmittedEachForItself(t *testing.T) {
	gin.SetMode(gin.TestMode)
	class := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeClass", "metadata": map[string]interface{}{"name": "s1u"},
		"spec": map[string]interface{}{"kind": "Robot", "model": "s1u", "discovery": map[string]interface{}{"hostKeyFingerprints": []interface{}{"SHA256:entry"}}, "labels": map[string]interface{}{"rlark.io/robot-model": "s1u", "rlark.io/robot-body": "s1u"}},
	}}
	earlier := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission", "metadata": map[string]interface{}{"name": "s1u-01-x86", "namespace": "agent-a"},
		"spec": map[string]interface{}{"clusterID": "cluster-a"},
	}}
	// The join of lab-03, stopped after its first stage.
	blocked := handlerMachine("lab-03", "Admitted", "JoinBlocked", "1794925030999")
	blocked.SetGeneration(2)
	_ = unstructured.SetNestedField(blocked.Object, "join-s1u-02-x86-2", "status", "operation")
	_ = unstructured.SetNestedField(blocked.Object, map[string]interface{}{"clusterID": "cluster-a", "requestedBy": "alice", "requestedAt": "2027-01-15T07:59:00Z"}, "spec", "admit")
	join := func(name, generation, phase, stage string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation",
			"metadata": map[string]interface{}{"name": name, "namespace": "agent-a", "labels": map[string]interface{}{stationv1alpha1.MachineLabel: "lab-03"},
				"annotations": map[string]interface{}{stationv1alpha1.MachineRequestAnnotation: generation}},
			"status": map[string]interface{}{"phase": phase, "stage": stage},
		}}
	}
	// An earlier request's join, which made a node removed since, is not this request's.
	blockedJoin, spentJoin := join("join-s1u-02-x86-2", "2", "Blocked", "Preflight"), join("join-s1u-02-x86-1", "1", "Succeeded", "RotateEntryHostKey")
	// lab-05 was seen again since it was read last: it is read anew before it can be admitted.
	unread := handlerMachine("lab-05", "Discovered", "", "1794925031001")
	unstructured.RemoveNestedField(unread.Object, "status", "inspectedAt")
	const scanID = "d3feca83-fccd-435d-b270-82f6072f27c7"
	_ = unstructured.SetNestedField(unread.Object, scanID, "status", "entry", "discoveryScanID")
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.NodeAdmissionGVR: "NodeAdmissionList", stationidentity.MachineGVR: "MachineList", stationidentity.NodeClassGVR: "NodeClassList", stationidentity.NodeOperationGVR: "NodeOperationList",
	}, stationHandlerCluster("cluster-a", "agent-a"), class, earlier, blockedJoin, spentJoin,
		handlerMachine("lab-01", "Discovered", "", "1794925030610"), handlerMachine("lab-02", "Discovered", "CredentialRejected", "1794925029733"),
		blocked, handlerMachine("lab-04", "Joined", "", "1794925031000"), unread)
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}}

	status, body := nodeAdmissionCall(t, g.handleListMachines, "GET", "/api/v1/station/machines?phase=Discovered", "", "")
	var listed struct {
		Items   []stations.Machine               `json:"items"`
		Classes map[string]stations.MachineClass `json:"classes"`
	}
	_ = json.Unmarshal(body, &listed)
	if status != 200 || len(listed.Items) != 3 || listed.Items[0].Name != "lab-05" || listed.Items[0].DiscoveryScanID != scanID || listed.Items[0].Admissible || listed.Items[1].Name != "lab-02" || listed.Items[1].Admissible ||
		!listed.Items[2].Admissible || listed.Items[2].Serial != "1794925030610" || listed.Items[2].NodeHostKeyFingerprint != "SHA256:x86" ||
		listed.Classes["s1u"].Labels["rlark.io/robot-body"] != "s1u" {
		t.Fatalf("list %d: %s", status, body)
	}
	// An admitted stations.Machine is listed with where its join stands.
	status, body = nodeAdmissionCall(t, g.handleListMachines, "GET", "/api/v1/station/machines?phase=Admitted", "", "")
	_ = json.Unmarshal(body, &listed)
	if status != 200 || len(listed.Items) != 1 || listed.Items[0].AdmitClusterID != "cluster-a" || listed.Items[0].Operation != "join-s1u-02-x86-2" || listed.Items[0].Join == nil ||
		*listed.Items[0].Join != (stations.MachineJoin{Phase: "Blocked", Stage: "Preflight"}) {
		t.Fatalf("an admitted machine's join %d: %s", status, body)
	}

	status, body = nodeAdmissionCall(t, g.handleAdmitMachines, "POST", "/api/v1/station/machines/admit", "",
		`{"cluster_id":"cluster-a","machines":[{"name":"lab-01","number":336},{"name":"lab-02"},{"name":"lab-03"},{"name":"lab-04"},{"name":"lab-99"}],"labels":{"rlark.io/robot-body":"s1u_observer"}}`)
	var answer struct {
		Machines []stations.MachineAdmissionResult `json:"machines"`
	}
	_ = json.Unmarshal(body, &answer)
	admitted := ""
	for _, one := range answer.Machines {
		if one.Admitted {
			admitted += one.Name + " "
		}
	}
	if status != 200 || len(answer.Machines) != 5 || admitted != "lab-01 lab-03 " || !strings.Contains(answer.Machines[4].Error, "no such machine") {
		t.Fatalf("admit %d: %s", status, body)
	}
	stored, _ := client.Resource(stationidentity.MachineGVR).Namespace("station-system").Get(context.Background(), "lab-01", metav1.GetOptions{})
	admit, _, _ := unstructured.NestedMap(stored.Object, "spec", "admit")
	labels, _, _ := unstructured.NestedStringMap(stored.Object, "spec", "admit", "labels")
	if admit["clusterID"] != "cluster-a" || admit["requestedBy"] != "alice" || admit["requestedAt"] == nil || admit["number"] != int64(336) || admit["hostKeyFingerprint"] != nil || labels["rlark.io/robot-body"] != "s1u_observer" {
		t.Fatalf("what was written on the Machine: %v", admit)
	}
	refused, _ := client.Resource(stationidentity.MachineGVR).Namespace("station-system").Get(context.Background(), "lab-02", metav1.GetOptions{})
	if _, written, _ := unstructured.NestedMap(refused.Object, "spec", "admit"); written {
		t.Fatal("a machine that refuses its class's account was admitted")
	}

	// Until station-controller has acted on it, lab-01 is being joined: it is listed so and not admitted twice.
	status, body = nodeAdmissionCall(t, g.handleListMachines, "GET", "/api/v1/station/machines?phase=Discovered", "", "")
	_ = json.Unmarshal(body, &listed)
	if status != 200 || listed.Items[2].Name != "lab-01" || !listed.Items[2].Joining || listed.Items[2].Admissible {
		t.Fatalf("a machine whose admission is being acted on %d: %s", status, body)
	}
	status, body = nodeAdmissionCall(t, g.handleAdmitMachines, "POST", "/api/v1/station/machines/admit", "", `{"cluster_id":"cluster-a","machines":[{"name":"lab-01"}]}`)
	_ = json.Unmarshal(body, &answer)
	if status != 200 || answer.Machines[0].Admitted || !strings.Contains(answer.Machines[0].Error, "being joined to cluster cluster-a already, as alice asked at") {
		t.Fatalf("the same machine admitted twice: %d %s", status, body)
	}

	// A label the class does not declare is nobody's to set here.
	status, body = nodeAdmissionCall(t, g.handleAdmitMachines, "POST", "/api/v1/station/machines/admit", "",
		`{"cluster_id":"cluster-a","machines":[{"name":"lab-03"}],"labels":{"rlark.io/tenant":"other"}}`)
	_ = json.Unmarshal(body, &answer)
	if status != 200 || answer.Machines[0].Admitted || !strings.Contains(answer.Machines[0].Error, "rlark.io/tenant") {
		t.Fatalf("a label of no class: %d %s", status, body)
	}
	if status, _ := nodeAdmissionCall(t, g.handleAdmitMachines, "POST", "/api/v1/station/machines/admit", "", `{"cluster_id":"cluster-a","machines":[]}`); status != 400 {
		t.Fatalf("no machines: %d", status)
	}
}

// A Machine keeps the joins of its earlier requests: how its present one goes is read from the operation its status names.
func TestMachineShowsTheJoinOfItsPresentRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admitted := func(name, phase, problem, operation string, generation int64) *unstructured.Unstructured {
		machine := handlerMachine(name, phase, problem, "1794925030610")
		machine.SetGeneration(generation)
		_ = unstructured.SetNestedField(machine.Object, "cluster-a", "spec", "admit", "clusterID")
		if operation != "" {
			_ = unstructured.SetNestedField(machine.Object, operation, "status", "operation")
		}
		return machine
	}
	join := func(machine, name, generation, phase string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation",
			"metadata": map[string]any{"name": name, "namespace": "agent-a", "labels": map[string]any{stationv1alpha1.MachineLabel: machine}, "annotations": map[string]any{stationv1alpha1.MachineRequestAnnotation: generation}},
			"status":   map[string]any{"phase": phase}}}
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.MachineGVR: "MachineList", stationidentity.NodeClassGVR: "NodeClassList", stationidentity.NodeOperationGVR: "NodeOperationList",
	},
		admitted("rejoin-failed", "Admitted", "JoinBlocked", "join-rejoin-ab", 4), join("rejoin-failed", "join-rejoin-ab", "4", "Failed"), join("rejoin-failed", "join-s1u-336-3", "3", "Succeeded"),
		admitted("running", "Admitted", "", "join-s1u-7-10", 10), join("running", "join-s1u-7-10", "10", "Running"), join("running", "join-s1u-7-9", "9", "Succeeded"),
		admitted("node-removed", "Discovered", "", "", 2), join("node-removed", "join-s1u-8-2", "2", "Succeeded"),
		admitted("admitted-again", "Discovered", "", "", 3), join("admitted-again", "join-s1u-9-2", "2", "Succeeded"))
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}}
	_, body := nodeAdmissionCall(t, g.handleListMachines, "GET", "/api/v1/station/machines", "", "")
	var listed struct {
		Items []stations.Machine `json:"items"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, machine := range listed.Items {
		phase := ""
		if machine.Join != nil {
			phase = machine.Join.Phase
		}
		got[machine.Name] = fmt.Sprintf("%s joining=%t", phase, machine.Joining)
	}
	for name, want := range map[string]string{
		"rejoin-failed": "Failed joining=false", "running": "Running joining=true",
		"node-removed": "Succeeded joining=false", "admitted-again": " joining=true",
	} {
		if got[name] != want {
			t.Errorf("%s: %q, want %q", name, got[name], want)
		}
	}
	if status, answer := nodeAdmissionCall(t, g.handleForgetMachine, "DELETE", "/api/v1/station/machines/running", "running", ""); status != http.StatusConflict {
		t.Fatalf("a machine whose join is running was forgotten: %d %s", status, answer)
	}
}

// Machines no class recognises are admitted together under the class the administrator names, each with its number.
func TestUnclassifiedMachinesAreAdmittedUnderAnExplicitClass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	class := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeClass", "metadata": map[string]interface{}{"name": "s1u"},
		"spec": map[string]interface{}{"kind": "Robot", "model": "s1u", "discovery": map[string]interface{}{}},
	}}
	other := class.DeepCopy()
	other.SetName("s1u-other")
	modelless := class.DeepCopy()
	modelless.SetName("modelless")
	unstructured.RemoveNestedField(modelless.Object, "spec", "model")
	unclassified := func(name string) *unstructured.Unstructured {
		machine := handlerMachine(name, "Discovered", "", "")
		unstructured.RemoveNestedField(machine.Object, "spec", "nodeClass")
		_ = unstructured.SetNestedField(machine.Object, "ssh-ed25519", "status", "entry", "hostKeyAlgorithm")
		_ = unstructured.SetNestedField(machine.Object, "SHA256:"+name, "status", "entry", "hostKeyFingerprint")
		return machine
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.NodeAdmissionGVR: "NodeAdmissionList", stationidentity.MachineGVR: "MachineList", stationidentity.NodeClassGVR: "NodeClassList", stationidentity.NodeOperationGVR: "NodeOperationList",
	}, stationHandlerCluster("cluster-a", "agent-a"), class, other, modelless, unclassified("lab-11"), unclassified("lab-12"))
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}}
	machines := client.Resource(stationidentity.MachineGVR).Namespace("station-system")
	admit := func(body string) (int, []stations.MachineAdmissionResult) {
		status, response := nodeAdmissionCall(t, g.handleAdmitMachines, "POST", "/api/v1/station/machines/admit", "", body)
		var answer struct {
			Machines []stations.MachineAdmissionResult `json:"machines"`
		}
		_ = json.Unmarshal(response, &answer)
		return status, answer.Machines
	}
	for _, numbers := range [][2]int{{336, 336}, {336, 1000}} {
		if status, _ := admit(fmt.Sprintf(`{"cluster_id":"cluster-a","node_class":"s1u","machines":[{"name":"lab-11","number":%d},{"name":"lab-12","number":%d}]}`, numbers[0], numbers[1])); status != 400 {
			t.Fatalf("numbers %v: %d", numbers, status)
		}
	}
	if status, answers := admit(`{"cluster_id":"cluster-a","machines":[{"name":"lab-11"}]}`); status != 200 || answers[0].Admitted {
		t.Fatalf("no class: %d %+v", status, answers)
	}
	for request, refusal := range map[string]string{
		`"node_class":"modelless","machine_model":"s1u"`: "NodeClass modelless declares no model",
		`"node_class":"s1u","machine_model":"s2"`:        "the selected model does not match NodeClass s1u",
	} {
		if status, answers := admit(`{"cluster_id":"cluster-a",` + request + `,"machines":[{"name":"lab-11"}]}`); status != 200 || answers[0].Error != refusal {
			t.Fatalf("%s: %d %+v", request, status, answers)
		}
	}
	status, answers := admit(`{"cluster_id":"cluster-a","node_class":"s1u","machine_type":"Robot","machines":[{"name":"lab-11","number":336},{"name":"lab-12","number":36}]}`)
	if status != 200 || !answers[0].Admitted || !answers[1].Admitted {
		t.Fatalf("admit %d %+v", status, answers)
	}
	for name, number := range map[string]int64{"lab-11": 336, "lab-12": 36} {
		stored, _ := machines.Get(t.Context(), name, metav1.GetOptions{})
		written, _, _ := unstructured.NestedMap(stored.Object, "spec", "admit")
		if written["number"] != number || written["nodeClass"] != "s1u" || written["hostKeyFingerprint"] != "SHA256:"+name {
			t.Fatalf("what was written on %s: %v", name, written)
		}
	}
	// A request that stands at a problem of the machine can be made again, under another class; one being acted on cannot.
	for _, problem := range []string{"CredentialRejected", "NumberTaken", "HubUnreachable"} {
		refused, _ := machines.Get(t.Context(), "lab-11", metav1.GetOptions{})
		_ = unstructured.SetNestedField(refused.Object, problem, "status", "problem")
		if _, err := machines.Update(t.Context(), refused, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		_, answers = admit(`{"cluster_id":"cluster-a","node_class":"s1u-other","machines":[{"name":"lab-11","number":337},{"name":"lab-12","number":338}]}`)
		if answers[0].Admitted != (problem != "HubUnreachable") || answers[1].Admitted {
			t.Fatalf("asked again at %s: %+v", problem, answers)
		}
	}
	stored, _ := machines.Get(t.Context(), "lab-11", metav1.GetOptions{})
	if class, _, _ := unstructured.NestedString(stored.Object, "spec", "admit", "nodeClass"); class != "s1u-other" {
		t.Fatalf("admitted again under %q", class)
	}
}

func TestMachineRejoinIsIdempotentAndPreservesExistingNodeAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cluster := stationHandlerCluster("cluster-a", "agent-a")
	machine := handlerMachine("lab-88", "Joined", "", "1794925030888")
	_ = unstructured.SetNestedField(machine.Object, "cluster-a", "status", "clusterID")
	_ = unstructured.SetNestedField(machine.Object, "s1u-07-x86", "status", "nodeName")
	_ = unstructured.SetNestedField(machine.Object, "s1u", "spec", "admit", "model")
	class := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeClass", "metadata": map[string]any{"name": "s1u"}, "spec": map[string]any{
		"kind": "Robot", "model": "s1u", "access": map[string]any{"entry": map[string]any{"port": int64(22), "user": "orin"}, "node": map[string]any{"address": "192.168.0.10", "port": int64(22), "user": "robot"}},
	}}}
	admission := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission", "metadata": map[string]any{"name": "s1u-07-x86", "namespace": "agent-a"}, "spec": map[string]any{"clusterID": "cluster-a", "serial": "1794925030888", "nodeClass": "s1u", "machine": map[string]any{"category": "Robot", "model": "legacy-s1u"}}, "status": map[string]any{"phase": "Joined"}}}
	model := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "RobotModel", "metadata": map[string]any{"name": "s1u"}, "spec": map[string]any{"displayName": "S1U"}}}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.MachineGVR: "MachineList", stationidentity.NodeAdmissionGVR: "NodeAdmissionList", stationidentity.NodeClassGVR: "NodeClassList", stations.RobotModelsResource: "RobotModelList", stationidentity.NodeOperationGVR: "NodeOperationList",
	}, cluster, machine, admission, class, model)
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}}
	body := `{"cluster_id":"cluster-a","request_id":"retry-001","robot_model":"s1u"}`
	status, modelMismatch := nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", `{"cluster_id":"cluster-a","request_id":"retry-model","robot_model":"other"}`)
	if status != http.StatusConflict || !strings.Contains(string(modelMismatch), "ROBOT_MODEL_MISMATCH") {
		t.Fatalf("model mismatch status=%d response=%s", status, modelMismatch)
	}
	status, response := nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", body)
	if status != http.StatusAccepted || !strings.Contains(string(response), `"data"`) {
		t.Fatalf("rejoin status=%d response=%s", status, response)
	}
	status, again := nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", body)
	if status != http.StatusAccepted || !strings.Contains(string(again), stationv1alpha1.RejoinOperationName("s1u-07-x86", "retry-001")) {
		t.Fatalf("replay status=%d response=%s", status, again)
	}
	stored, err := client.Resource(stationidentity.NodeAdmissionGVR).Namespace("agent-a").Get(context.Background(), admission.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	serial, _, _ := unstructured.NestedString(stored.Object, "spec", "serial")
	if serial != "1794925030888" {
		t.Fatalf("rejoin changed NodeAdmission serial: %s", serial)
	}
	storedMachine, _ := client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Get(context.Background(), machine.GetName(), metav1.GetOptions{})
	_ = unstructured.SetNestedField(storedMachine.Object, "Admitted", "status", "phase")
	_ = unstructured.SetNestedField(storedMachine.Object, "retry-001", "status", "rejoinRequestID")
	firstOperationName := stationv1alpha1.RejoinOperationName("s1u-07-x86", "retry-001")
	_ = unstructured.SetNestedField(storedMachine.Object, firstOperationName, "status", "operation")
	if _, err := client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Update(context.Background(), storedMachine, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	active := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation", "metadata": map[string]any{"name": firstOperationName, "namespace": "agent-a"}, "spec": map[string]any{"action": "Join", "nodeName": "s1u-07-x86", "clusterID": "cluster-a"}, "status": map[string]any{"phase": "Running"}}}
	if _, err := client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").Create(context.Background(), active, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, again = nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", body)
	if status != http.StatusAccepted || !strings.Contains(string(again), `"phase":"Running"`) {
		t.Fatalf("replay while controller is running status=%d response=%s", status, again)
	}
	active, err = client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").Get(context.Background(), firstOperationName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	active.Object["status"] = map[string]any{"phase": "Failed"}
	if _, err := client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").Update(context.Background(), active, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, retry := nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", `{"cluster_id":"cluster-a","request_id":"retry-002","robot_model":"s1u"}`)
	if status != http.StatusAccepted || !strings.Contains(string(retry), "join-rejoin-") {
		t.Fatalf("retry after failed Join status=%d response=%s", status, retry)
	}
	storedMachine, _ = client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Get(context.Background(), machine.GetName(), metav1.GetOptions{})
	_ = unstructured.SetNestedField(storedMachine.Object, "retry-002", "status", "rejoinRequestID")
	_ = unstructured.SetNestedField(storedMachine.Object, stationv1alpha1.RejoinOperationName("s1u-07-x86", "retry-002"), "status", "operation")
	if _, err := client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Update(context.Background(), storedMachine, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	active = &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation", "metadata": map[string]any{"name": stationv1alpha1.RejoinOperationName("s1u-07-x86", "retry-002"), "namespace": "agent-a"}, "spec": map[string]any{"action": "Join", "nodeName": "s1u-07-x86", "clusterID": "cluster-a"}, "status": map[string]any{"phase": "Running"}}}
	if _, err := client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").Create(context.Background(), active, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, conflict := nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", `{"cluster_id":"cluster-a","request_id":"retry-003","robot_model":"s1u"}`)
	if status != http.StatusConflict || !strings.Contains(string(conflict), "REJOIN_IN_PROGRESS") {
		t.Fatalf("active Join status=%d response=%s", status, conflict)
	}

	// The rejoin stopped and was withdrawn: its operation is gone, and the robot is found to be its node again.
	if err := client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").Delete(t.Context(), active.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{active.GetName(), ""} {
		storedMachine, _ = client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Get(t.Context(), machine.GetName(), metav1.GetOptions{})
		_ = unstructured.SetNestedField(storedMachine.Object, "Joined", "status", "phase")
		_ = unstructured.SetNestedField(storedMachine.Object, operation, "status", "operation")
		_ = unstructured.SetNestedField(storedMachine.Object, "retry-002", "spec", "rejoinRequestID")
		if _, err := client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Update(t.Context(), storedMachine, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		status, again = nodeAdmissionCall(t, g.handleRejoinMachine, "POST", "/api/v1/station/machines/lab-88/rejoin", "lab-88", `{"cluster_id":"cluster-a","request_id":"retry-004","robot_model":"s1u"}`)
		if status != http.StatusAccepted {
			t.Fatalf("rejoin after a withdrawn one (operation %q) status=%d response=%s", operation, status, again)
		}
	}
}

func TestARobotRejoinsOnlyAsItsClassesModel(t *testing.T) {
	for _, test := range []struct{ admitted, requested, class, code string }{
		{"s1u", "", "s1u", ""},
		{"", "", "s1u", ""},
		{"legacy-s1u", "s1u", "s1u", ""},
		{"legacy-s1u", "", "s1u", "ROBOT_MODEL_MISMATCH"},
		{"s1u", "other", "s1u", "ROBOT_MODEL_MISMATCH"},
		{"", "other", "s1u", "ROBOT_MODEL_REQUIRED"},
		{"s1u", "s1u", "", "ROBOT_MODEL_REQUIRED"},
	} {
		code := ""
		if refused := rejoinModelRefusal(test.admitted, test.requested, test.class); refused != nil {
			code = refused.code
		}
		if code != test.code {
			t.Errorf("%+v: %q", test, code)
		}
	}
}

func TestMachineRejoinHTTPRoutesReturnAndPollTheCurrentOperation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cluster := stationHandlerCluster("cluster-a", "agent-a")
	machine := handlerMachine("lab-88", "Joined", "", "1794925030888")
	_ = unstructured.SetNestedField(machine.Object, "cluster-a", "status", "clusterID")
	_ = unstructured.SetNestedField(machine.Object, "s1u-07-x86", "status", "nodeName")
	_ = unstructured.SetNestedField(machine.Object, "s1u", "spec", "admit", "model")
	class := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeClass", "metadata": map[string]any{"name": "s1u"}, "spec": map[string]any{
		"kind": "Robot", "model": "s1u", "access": map[string]any{"entry": map[string]any{"port": int64(22), "user": "orin"}, "node": map[string]any{"address": "192.168.0.10", "port": int64(22), "user": "robot"}},
	}}}
	admission := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission", "metadata": map[string]any{"name": "s1u-07-x86", "namespace": "agent-a"}, "spec": map[string]any{"clusterID": "cluster-a", "serial": "1794925030888", "nodeClass": "s1u", "machine": map[string]any{"category": "Robot", "model": "s1u"}}, "status": map[string]any{"phase": "Joined"}}}
	model := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "RobotModel", "metadata": map[string]any{"name": "s1u"}, "spec": map[string]any{"displayName": "S1U"}}}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.MachineGVR: "MachineList", stationidentity.NodeAdmissionGVR: "NodeAdmissionList", stationidentity.NodeClassGVR: "NodeClassList", stations.RobotModelsResource: "RobotModelList", stationidentity.NodeOperationGVR: "NodeOperationList",
	}, cluster, machine, admission, class, model)
	key := []byte(strings.Repeat("r", 32))
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}, jwtSigningKey: key}
	token, _, err := g.issueJWT("fixture-admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	g.RegisterRoutes(router)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(recorder, request)
		return recorder
	}
	response := call(http.MethodPost, "/api/v1/station/machines/lab-88/rejoin", `{"cluster_id":"cluster-a","request_id":"retry-http-001"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("POST status=%d body=%s", response.Code, response.Body.String())
	}
	var accepted struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	name, _, _ := unstructured.NestedString(accepted.Data, "metadata", "name")
	if name == "" || response.Header().Get("Location") != "/api/v1/station/node-operations/"+name+"?cluster_id=cluster-a" {
		t.Fatalf("POST must return a pollable Location: headers=%v body=%s", response.Header(), response.Body.String())
	}
	operation := &unstructured.Unstructured{Object: accepted.Data}
	operation.Object["metadata"].(map[string]any)["namespace"] = "agent-a"
	operation.Object["status"] = map[string]any{"phase": "Failed", "stage": "Preflight", "conditions": []any{map[string]any{"type": "Progressing", "status": "False", "reason": "RejoinStateUnavailable", "message": "local WireGuard identity does not match NodeAdmission"}}}
	if _, err := client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").Create(t.Context(), operation, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pollPath := response.Header().Get("Location")
	poll := call(http.MethodGet, pollPath, "")
	var current map[string]any
	if poll.Code != http.StatusOK || json.Unmarshal(poll.Body.Bytes(), &current) != nil || current["data"] != nil {
		t.Fatalf("GET must return the raw NodeOperation: status=%d body=%s", poll.Code, poll.Body.String())
	}
	phase, _, _ := unstructured.NestedString(current, "status", "phase")
	if phase != "Failed" || !strings.Contains(poll.Body.String(), "RejoinStateUnavailable") {
		t.Fatalf("GET lost the terminal failure status: %s", poll.Body.String())
	}
}

func TestOnlyAMachineThatIsNotANodeOrJoiningIsForgotten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admitted := func(name, phase, problem string) *unstructured.Unstructured {
		machine := handlerMachine(name, phase, problem, name[len(name)-2:])
		machine.Object["spec"].(map[string]interface{})["admit"] = map[string]interface{}{"clusterID": "cluster-a"}
		return machine
	}
	operation := func(name, machine, phase string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation",
			"metadata": map[string]interface{}{"name": name, "namespace": "agent-a", "labels": map[string]interface{}{stationv1alpha1.MachineLabel: machine}}, "status": map[string]interface{}{"phase": phase}}}
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{stationidentity.MachineGVR: "MachineList", stationidentity.NodeOperationGVR: "NodeOperationList"},
		admitted("lab-01", "Admitted", "JoinBlocked"), admitted("lab-02", "Joined", ""), admitted("lab-03", "Admitted", "HubUnreachable"), admitted("lab-04", "Discovered", ""),
		operation("join-lab-01-1", "lab-01", "Blocked"), operation("join-lab-02-1", "lab-02", "Succeeded"), operation("join-lab-03-1", "lab-03", "Running"))
	nodeJoin := &rlark.NodeJoin{ObjectMeta: metav1.ObjectMeta{Name: "lab-01", Labels: map[string]string{stationv1alpha1.MachineLabel: "lab-01"}}, Status: rlark.NodeJoinStatus{StagedRunStatus: rlark.StagedRunStatus{Phase: "Failed"}}}
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(nodeJoin), astribotState: astribotState{stationClient: client}}
	// lab-03's join retries an unreachable hub and lab-04 is checked but not yet picked up: both are joining.
	for name, want := range map[string]int{"lab-01": http.StatusOK, "lab-02": http.StatusConflict, "lab-03": http.StatusConflict, "lab-04": http.StatusConflict, "lab-09": http.StatusNotFound} {
		if status, body := nodeAdmissionCall(t, g.handleForgetMachine, "DELETE", "/api/v1/station/machines/"+name, name, ""); status != want {
			t.Fatalf("%s: %d %s", name, status, body)
		}
	}
	left, _ := client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).List(context.Background(), metav1.ListOptions{})
	operations, _ := client.Resource(stationidentity.NodeOperationGVR).Namespace("").List(context.Background(), metav1.ListOptions{})
	nodeJoins, _ := g.kubeClient.RlinfV1alpha1().NodeJoins().List(context.Background(), metav1.ListOptions{})
	if len(left.Items) != 3 || len(operations.Items) != 2 || len(nodeJoins.Items) != 0 {
		t.Fatalf("left %d machines, %d operations, %d node joins", len(left.Items), len(operations.Items), len(nodeJoins.Items))
	}
}

func TestOnlyAStoppedJoinIsWithdrawnAndTheNodeStays(t *testing.T) {
	gin.SetMode(gin.TestMode)
	admitted := func(name, phase, operation string) *unstructured.Unstructured {
		machine := handlerMachine(name, phase, "JoinBlocked", name[len(name)-2:])
		machine.Object["spec"].(map[string]interface{})["admit"] = map[string]interface{}{"clusterID": "cluster-a", "holder": "vendor"}
		status := machine.Object["status"].(map[string]interface{})
		status["clusterID"], status["nodeName"], status["operation"] = "cluster-a", "s1u-3"+name[len(name)-2:], operation
		return machine
	}
	operation := func(name, phase string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation",
			"metadata": map[string]interface{}{"name": name, "namespace": "agent-a"}, "status": map[string]interface{}{"phase": phase}}}
	}
	// Scanned servers: status.operation names a NodeJoin, no NodeOperation. The NodeJoin of lab-05 went with its node.
	server := admitted("lab-04", "Admitted", "cluster-a.server")
	server.Object["status"].(map[string]interface{})["nodeJoin"] = map[string]interface{}{"phase": "Running"}
	removed := admitted("lab-05", "Admitted", "cluster-a.removed")
	removed.Object["status"].(map[string]interface{})["nodeJoin"] = map[string]interface{}{"phase": "Pending", "reason": "JoinNotStarted"}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.MachineGVR: "MachineList", stationidentity.NodeOperationGVR: "NodeOperationList"},
		stationHandlerCluster("cluster-a", "agent-a"), server, removed, admitted("lab-01", "Admitted", "join-s1u-301-4"), admitted("lab-02", "Admitted", "join-s1u-302-4"), admitted("lab-03", "Joined", "join-s1u-303-1"),
		operation("join-s1u-301-4", "Blocked"), operation("join-s1u-302-4", "Running"), operation("join-s1u-303-1", "Succeeded"))
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(&rlark.NodeJoin{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a.server"}}), astribotState: astribotState{stationClient: client}}
	for name, want := range map[string]int{"lab-01": http.StatusOK, "lab-02": http.StatusConflict, "lab-03": http.StatusConflict, "lab-04": http.StatusConflict, "lab-05": http.StatusOK, "lab-09": http.StatusNotFound} {
		if status, body := nodeAdmissionCall(t, g.handleWithdrawMachineJoin, "POST", "/api/v1/station/machines/"+name+"/withdraw", name, ""); status != want {
			t.Fatalf("%s: %d %s", name, status, body)
		}
	}
	machines := client.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
	running, _ := machines.Get(context.Background(), "lab-02", metav1.GetOptions{})
	for _, name := range []string{"lab-01", "lab-05"} {
		withdrawn, _ := machines.Get(context.Background(), name, metav1.GetOptions{})
		if _, found, _ := unstructured.NestedMap(withdrawn.Object, "spec", "admit"); found {
			t.Fatalf("%s: the stopped request must go: %v", name, withdrawn.Object["spec"])
		}
	}
	if _, found, _ := unstructured.NestedMap(running.Object, "spec", "admit"); !found {
		t.Fatal("a join under way keeps its request")
	}
	operations, _ := client.Resource(stationidentity.NodeOperationGVR).Namespace("agent-a").List(context.Background(), metav1.ListOptions{})
	if len(operations.Items) != 2 {
		t.Fatalf("only the stopped operation goes: %d left", len(operations.Items))
	}
}

// A stopped rejoin is asked for again or withdrawn through a status write that came between the read and the patch. What
// another asker wrote, or a join that runs again by then, still refuses it.
func TestAStoppedRejoinIsJudgedAgainAfterAStatusWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	seen := func(m, _ *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(m.Object, "2027-01-15T08:01:00Z", "status", "entry", "lastSeen")
	}
	askedByAnother := func(m, _ *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(m.Object, "carol", "spec", "admit", "requestedBy")
	}
	runsAgain := func(_, operation *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(operation.Object, "Running", "status", "phase")
	}
	for _, tc := range []struct {
		name, verb string
		meanwhile  func(machine, operation *unstructured.Unstructured)
		status     int
		code       string
	}{
		{"rejoin seen by discovery", "rejoin", seen, http.StatusAccepted, ""},
		{"rejoin with another asker", "rejoin", askedByAnother, http.StatusConflict, "REJOIN_REQUEST_CONFLICT"},
		{"rejoin that runs again", "rejoin", runsAgain, http.StatusConflict, "REJOIN_IN_PROGRESS"},
		{"withdraw seen by discovery", "withdraw", seen, http.StatusOK, ""},
		{"withdraw with another asker", "withdraw", askedByAnother, http.StatusConflict, "MACHINE_CHANGED"},
		{"withdraw of one that runs again", "withdraw", runsAgain, http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			object := func(kind, namespace, name string, spec, status map[string]any) *unstructured.Unstructured {
				return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": kind,
					"metadata": map[string]any{"name": name, "namespace": namespace}, "spec": spec, "status": status}}
			}
			machine := handlerMachine("lab-88", "Admitted", "JoinBlocked", "88")
			machine.Object["spec"].(map[string]any)["admit"] = map[string]any{"clusterID": "cluster-a", "model": "s1u"}
			machine.Object["spec"].(map[string]any)["rejoinRequestID"] = "first"
			status := machine.Object["status"].(map[string]any)
			status["clusterID"], status["nodeName"], status["rejoinRequestID"], status["operation"] = "cluster-a", "s1u-388", "first", "join-first"
			operation := object("NodeOperation", "agent-a", "join-first", map[string]any{"action": "Join", "nodeName": "s1u-388"}, map[string]any{"phase": "Failed"})
			client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
				stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.MachineGVR: "MachineList", stationidentity.NodeAdmissionGVR: "NodeAdmissionList", stationidentity.NodeClassGVR: "NodeClassList", stations.RobotModelsResource: "RobotModelList", stationidentity.NodeOperationGVR: "NodeOperationList",
			}, stationHandlerCluster("cluster-a", "agent-a"), machine, operation,
				object("NodeAdmission", "agent-a", "s1u-388", map[string]any{"clusterID": "cluster-a", "serial": "88", "machine": map[string]any{"category": "Robot", "model": "s1u"}}, map[string]any{"phase": "Joined"}),
				object("NodeClass", "", "s1u", map[string]any{"kind": "Robot", "model": "s1u", "access": map[string]any{"entry": map[string]any{"user": "orin"}, "node": map[string]any{"user": "robot"}}}, nil),
				object("RobotModel", "", "s1u", map[string]any{"displayName": "S1U"}, nil))
			conflicted := false
			client.PrependReactor("patch", "machines", func(ktesting.Action) (bool, runtime.Object, error) {
				if conflicted {
					return false, nil, nil
				}
				conflicted = true
				tc.meanwhile(machine, operation)
				if err := client.Tracker().Update(stationidentity.MachineGVR, machine, machineNamespace); err != nil {
					t.Fatal(err)
				}
				if err := client.Tracker().Update(stationidentity.NodeOperationGVR, operation, "agent-a"); err != nil {
					t.Fatal(err)
				}
				return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "machines"}, "lab-88", nil)
			})
			g := &Gateway{kubeClient: clientset.NewSimpleClientset(), astribotState: astribotState{stationClient: client}}
			handler := g.handleWithdrawMachineJoin
			if tc.verb == "rejoin" {
				handler = g.handleRejoinMachine
			}
			got, body := nodeAdmissionCall(t, handler, "POST", "/api/v1/station/machines/lab-88/"+tc.verb, "lab-88", `{"cluster_id":"cluster-a","request_id":"second"}`)
			if got != tc.status || !strings.Contains(string(body), tc.code) {
				t.Fatalf("%d %s", got, body)
			}
		})
	}
}
