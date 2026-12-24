package stationapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"golang.org/x/time/rate"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const testPublicKey = "Rpk1Y6lpJXIGOdNcgLMYs0J6mBG+67d85HVJs+upaR4="

func TestHTTPEnrollmentRequiresVerifiedIdentityAndTheNodesOwnRecord(t *testing.T) {
	reader := &fakeReader{evidence: validEvidence()}
	// station-controller has answered the request the node makes, which came from the address the test's requests have.
	client := testDynamicClient(testCluster("c", "agent-c"), &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
		"metadata": map[string]interface{}{"name": "node", "namespace": "agent-c", "generation": int64(1)},
		"spec": map[string]interface{}{"clusterID": "c", "nodeUID": "n", "publicKey": testPublicKey,
			"observedSource": "192.0.2.1", "addresses": []interface{}{"10.11.13.192"}},
		"status": map[string]interface{}{"observedGeneration": int64(1), "phase": "Enrolled", "publicKey": testPublicKey,
			"address": "10.254.240.6", "config": `{"interface":"st-wg0"}`, "configHash": "h"},
	}})
	api := &API{Registry: testRegistry{readers: map[string]stationidentity.IdentityReader{"c": reader}}, Enrollments: &KubernetesNetworkEnroller{Client: client}, EnrollmentLimiter: &NodeLimiter{Rate: rate.Inf}, Now: time.Now}
	body := `{"cluster_id":"c","public_key":"` + testPublicKey + `","addresses":["10.11.13.192"]}`

	w := apiRequest(api.Handler(), http.MethodPost, "/v1/network/enrollments", body, "token")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var answer stationidentity.NetworkEnrollmentAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.State != "enrolled" || string(answer.Config) != `{"interface":"st-wg0"}` {
		t.Fatalf("answer %+v, %v", answer, err)
	}

	for name, test := range map[string]struct {
		body   string
		status int
	}{
		"other cluster":  {`{"cluster_id":"other","public_key":"` + testPublicKey + `"}`, http.StatusUnauthorized},
		"not a key":      {`{"cluster_id":"c","public_key":"c2hvcnQ="}`, http.StatusBadRequest},
		"not an address": {`{"cluster_id":"c","public_key":"` + testPublicKey + `","addresses":["example.com"]}`, http.StatusBadRequest},
		"unknown field":  {`{"cluster_id":"c","public_key":"` + testPublicKey + `","role":"Hub"}`, http.StatusBadRequest},
	} {
		client.ClearActions()
		if w := apiRequest(api.Handler(), http.MethodPost, "/v1/network/enrollments", test.body, "token"); w.Code != test.status || len(client.Actions()) != 0 {
			t.Errorf("%s: status %d, reached the records with %v", name, w.Code, client.Actions())
		}
	}
	reader.evidence.NodeUID = "reinstalled"
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/network/enrollments", body, "token"); w.Code != http.StatusConflict {
		t.Fatalf("a record that is not the Node's: status %d", w.Code)
	}
}

func TestKubernetesNetworkEnrollerStoresRequestAndReturnsItsAnswer(t *testing.T) {
	client := testDynamicClient(testCluster("c", "agent-c"))
	enroller := &KubernetesNetworkEnroller{Client: client}
	evidence := validEvidence()
	request := stationidentity.NetworkEnrollmentRequest{PublicKey: testPublicKey, Addresses: []string{"10.11.13.192"}}
	resource := client.Resource(stationresource.NetworkEnrollmentGVR).Namespace("agent-c")

	// The node's first report makes its record; until then there is nothing to enroll.
	if _, err := enroller.Enroll(context.Background(), evidence, request, "10.11.13.192"); !errors.Is(err, ErrNodeNotRecorded) {
		t.Fatalf("no record yet: %v", err)
	}
	record := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
		"metadata": map[string]interface{}{"name": "node", "namespace": "agent-c", "generation": int64(1)},
		"spec":     map[string]interface{}{"clusterID": "c", "nodeUID": "n", "systemUUID": "system-a"},
	}}
	if _, err := resource.Create(context.Background(), record, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	answer, err := enroller.Enroll(context.Background(), evidence, request, "10.11.13.192")
	if err != nil || answer.State != "pending" {
		t.Fatalf("first request: %+v, %v", answer, err)
	}
	stored, err := resource.Get(context.Background(), "node", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if spec := stored.Object["spec"].(map[string]interface{}); spec["publicKey"] != testPublicKey || spec["nodeUID"] != "n" || spec["systemUUID"] != "system-a" {
		t.Fatalf("the request is written into the record, whose identity stays: %v", spec)
	}

	// station-controller answers this generation.
	stored.Object["status"] = map[string]interface{}{
		"observedGeneration": stored.GetGeneration(), "phase": "Enrolled", "publicKey": testPublicKey,
		"address": "10.254.240.5", "tunnelAddress": "10.254.240.5", "config": `{"interface":"st-wg0"}`, "configHash": "abc",
	}
	if _, err := resource.Update(context.Background(), stored, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	answer, err = enroller.Enroll(context.Background(), evidence, request, "10.11.13.192")
	if err != nil || answer.State != "enrolled" || string(answer.Config) != `{"interface":"st-wg0"}` || answer.ConfigHash != documentHash(t, answer.Config) {
		t.Fatalf("answered request: %+v, %v", answer, err)
	}

	// A new key is a new request: the answer for the old key is not returned.
	request.PublicKey = "DwjZS7W8Yab4SZN62rtBuvKzrzWwoa6nHwObl1Ck2XM="
	answer, err = enroller.Enroll(context.Background(), evidence, request, "10.11.13.192")
	if err != nil || answer.State != "pending" || len(answer.Config) != 0 {
		t.Fatalf("rotated key: %+v, %v", answer, err)
	}
	stored, _ = resource.Get(context.Background(), "node", metav1.GetOptions{})
	if key, _, _ := unstructured.NestedString(stored.Object, "spec", "publicKey"); key != request.PublicKey {
		t.Fatalf("rotated key was not stored: %v", stored.Object["spec"])
	}
	if answer, err = enroller.Enroll(context.Background(), evidence, request, "10.11.13.192"); err != nil || answer.State != "pending" {
		t.Fatalf("status for the previous key must not be served: %+v, %v", answer, err)
	}

	// Another Node of the name, or the node once it is removed, changes nothing.
	other := validEvidence()
	other.NodeUID = "reinstalled"
	if _, err := enroller.Enroll(context.Background(), other, stationidentity.NetworkEnrollmentRequest{PublicKey: testPublicKey}, ""); !errors.Is(err, ErrNodeNotRecorded) {
		t.Fatalf("another Node of the name: %v", err)
	}
	stored, _ = resource.Get(context.Background(), "node", metav1.GetOptions{})
	_ = unstructured.SetNestedField(stored.Object, true, "spec", "retired")
	if _, err := resource.Update(context.Background(), stored, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := enroller.Enroll(context.Background(), evidence, stationidentity.NetworkEnrollmentRequest{PublicKey: testPublicKey}, ""); !errors.Is(err, ErrNodeNotRecorded) {
		t.Fatalf("a removed node: %v", err)
	}
	stored, _ = resource.Get(context.Background(), "node", metav1.GetOptions{})
	if key, _, _ := unstructured.NestedString(stored.Object, "spec", "publicKey"); key != request.PublicKey {
		t.Fatalf("a refused request changed the record: %v", stored.Object["spec"])
	}

	// Another cluster cannot take over the object.
	foreign := validEvidence()
	foreign.ClusterID = "d"
	if _, err := client.Resource(stationresource.RLarkClusterGVR).Create(context.Background(), testCluster("d", "agent-c"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := enroller.Enroll(context.Background(), foreign, request, "10.11.13.192"); err == nil {
		t.Fatal("foreign cluster took over an enrollment")
	}
}
