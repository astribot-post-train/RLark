package stationapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

// A code for a control plane is redeemed though its cluster is not there yet, and only the machine that redeemed it
// hands the new cluster over.
func TestACodeForAControlPlaneIsRedeemedBeforeItsClusterIsThere(t *testing.T) {
	code, key, other := "k7m2p9xq", strings.Repeat("A", 43)+"=", strings.Repeat("B", 43)+"="
	digest := sha256.Sum256([]byte(code))
	now := time.Unix(1_800_000_000, 0)
	management := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{stationresource.NodeAdmissionGVR: "NodeAdmissionList"},
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission",
			"metadata": map[string]interface{}{"name": "desk", "namespace": "rlark-shenzhen-gpu"},
			"spec": map[string]interface{}{"clusterID": "rlark-shenzhen-gpu", "codeHash": hex.EncodeToString(digest[:]), "expiresAt": now.Add(time.Hour).UTC().Format(time.RFC3339),
				"controlPlane": map[string]interface{}{"name": "cp.rlark-shenzhen-gpu.rlark.internal", "podSubnet": "10.204.0.0/16", "serviceSubnet": "10.205.0.0/16"}},
		}})
	core := kubefake.NewSimpleClientset()
	b := &Bootstrap{Management: management, Now: func() time.Time { return now }, ControlPlanes: core.CoreV1().Secrets(stationresource.ControlPlaneNamespace),
		Member: func(context.Context, string) (kubernetes.Interface, error) {
			t.Fatal("no cluster is asked for what a control plane needs none of")
			return nil, nil
		}}
	handOver := func(publicKey string) int {
		recorder, request := httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/bootstrap/control-plane",
			strings.NewReader(`{"code":"`+code+`","public_key":"`+publicKey+`","kubeconfig":"the kubeconfig","registry_ca":"the CA","gpus":""}`))
		request.Header.Set("Content-Type", "application/json")
		b.Handler().ServeHTTP(recorder, request)
		return recorder.Code
	}

	if got := handOver(key); got != http.StatusConflict {
		t.Fatalf("handed over before the code is redeemed: %d", got)
	}
	if answer, status := redeem(t, b, code, key); status != http.StatusAccepted {
		t.Fatalf("redeem: %+v %d", answer, status)
	}
	admissions := management.Resource(stationresource.NodeAdmissionGVR).Namespace("rlark-shenzhen-gpu")
	admission, _ := admissions.Get(context.Background(), "desk", metav1.GetOptions{})
	admission.Object["status"] = map[string]interface{}{"phase": "Redeemed", "publicKey": key, "address": "10.254.240.3", "config": `{"interface":"st-wg0"}`}
	if _, err := admissions.Update(context.Background(), admission, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	answer, status := redeem(t, b, code, key)
	if status != http.StatusOK || answer.Join != (nodeapi.ClusterJoin{}) || answer.ControlPlane == nil || answer.ControlPlane.PodSubnet != "10.204.0.0/16" || answer.TunnelAddress != "10.254.240.3" {
		t.Fatalf("the machine's answer: %+v %d", answer, status)
	}

	if got := handOver(other); got != http.StatusConflict {
		t.Fatalf("handed over by another machine: %d", got)
	}
	for range 2 { // run again, the machine hands over again
		if got := handOver(key); got != http.StatusOK {
			t.Fatalf("handed over: %d", got)
		}
	}
	secret, err := core.CoreV1().Secrets(stationresource.ControlPlaneNamespace).Get(context.Background(), stationresource.ControlPlaneSecretName("rlark-shenzhen-gpu"), metav1.GetOptions{})
	if err != nil || string(secret.Data[stationresource.ControlPlaneKubeconfig]) != "the kubeconfig" || string(secret.Data[stationresource.ControlPlaneRegistryCA]) != "the CA" {
		t.Fatalf("stored: %+v %v", secret, err)
	}
	admission.Object["status"].(map[string]interface{})["phase"] = "Joined"
	if _, err := admissions.Update(context.Background(), admission, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := handOver(key); got != http.StatusConflict {
		t.Fatalf("handed over once the machine is a node: %d", got)
	}
}
