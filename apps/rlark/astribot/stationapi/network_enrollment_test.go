package stationapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"golang.org/x/time/rate"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
)

const testPublicKey = "Rpk1Y6lpJXIGOdNcgLMYs0J6mBG+67d85HVJs+upaR4="

type testEnroller struct {
	requests []stationidentity.NetworkEnrollmentRequest
	sources  []string
	answer   stationidentity.NetworkEnrollmentAnswer
	err      error
}

func (e *testEnroller) Enroll(_ context.Context, _ stationidentity.Evidence, request stationidentity.NetworkEnrollmentRequest, observedSource string) (stationidentity.NetworkEnrollmentAnswer, error) {
	e.requests, e.sources = append(e.requests, request), append(e.sources, observedSource)
	return e.answer, e.err
}

func TestHTTPEnrollmentRequiresVerifiedIdentityAndTheNodesOwnRecord(t *testing.T) {
	reader := &fakeReader{evidence: validEvidence()}
	enroller := &testEnroller{answer: stationidentity.NetworkEnrollmentAnswer{State: "enrolled", Address: "10.254.240.6", Config: json.RawMessage(`{"interface":"st-wg0"}`), ConfigHash: "h"}}
	api := &API{Registry: testRegistry{readers: map[string]stationidentity.IdentityReader{"c": reader}}, Enrollments: enroller, EnrollmentLimiter: &NodeLimiter{Rate: rate.Inf}, Now: time.Now}
	body := `{"cluster_id":"c","public_key":"` + testPublicKey + `","addresses":["10.11.13.192"]}`

	w := apiRequest(api.Handler(), http.MethodPost, "/v1/network/enrollments", body, "token")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var answer stationidentity.NetworkEnrollmentAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.State != "enrolled" || string(answer.Config) != `{"interface":"st-wg0"}` {
		t.Fatalf("answer %+v, %v", answer, err)
	}
	if len(enroller.requests) != 1 || enroller.requests[0].PublicKey != testPublicKey || enroller.sources[0] != "192.0.2.1" {
		t.Fatalf("stored request %+v from %v", enroller.requests, enroller.sources)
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
		before := len(enroller.requests)
		if w := apiRequest(api.Handler(), http.MethodPost, "/v1/network/enrollments", test.body, "token"); w.Code != test.status || len(enroller.requests) != before {
			t.Errorf("%s: status %d, stored %d new requests", name, w.Code, len(enroller.requests)-before)
		}
	}
	enroller.err = ErrNodeNotRecorded
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/network/enrollments", body, "token"); w.Code != http.StatusConflict {
		t.Fatalf("a record that is not the Node's: status %d", w.Code)
	}
}

func TestKubernetesNetworkEnrollerStoresRequestAndReturnsItsAnswer(t *testing.T) {
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{stationidentity.NetworkEnrollmentGVR: "NetworkEnrollmentList"})
	enroller := &KubernetesNetworkEnroller{Client: client, Namespaces: observationNamespaceMap{"c": "agent-c"}}
	evidence := validEvidence()
	request := stationidentity.NetworkEnrollmentRequest{PublicKey: testPublicKey, Addresses: []string{"10.11.13.192"}}
	resource := client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace("agent-c")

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
	if err != nil || answer.State != "enrolled" || answer.Address != "10.254.240.5" || string(answer.Config) != `{"interface":"st-wg0"}` || answer.ConfigHash != "abc" {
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
	if _, err := (&KubernetesNetworkEnroller{Client: client, Namespaces: observationNamespaceMap{"d": "agent-c"}}).Enroll(context.Background(), foreign, request, "10.11.13.192"); err == nil {
		t.Fatal("foreign cluster took over an enrollment")
	}
}
