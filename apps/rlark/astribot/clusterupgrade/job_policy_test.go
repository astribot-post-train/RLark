package clusterupgrade

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	runtimefake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestClusterOnlyPolicyRejectsNodeAgentDaemonSet(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	reader := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(&appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-agent-node", Namespace: apis.Namespace},
	}).Build()
	if err := ValidateClusterOnly(t.Context(), reader); err == nil || !strings.Contains(err.Error(), "node Agents") {
		t.Fatalf("got %v", err)
	}
}

func TestUnconfiguredMembersResolveNoPolicyOnlyWithoutAstribotLease(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, coordinationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	standard := runtimefake.NewClientBuilder().WithScheme(scheme).Build()
	if policy, err := ResolveJobPolicy(t.Context(), standard); policy != nil || err != nil {
		t.Fatalf("unexpected member policy: %v, %v", policy, err)
	}
	managed := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(&coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: memberlease.LeaseName, Namespace: apis.Namespace},
	}).Build()
	if _, err := ResolveJobPolicy(t.Context(), managed); err == nil || !strings.Contains(err.Error(), "no enabled executor policy") {
		t.Fatalf("a managed member could use the stock installer: %v", err)
	}
}

func TestBrokerTrustIsABareHTTPSOriginAndAClientOfItsCA(t *testing.T) {
	server := httptest.NewTLSServer(http.RedirectHandler("/elsewhere", http.StatusFound))
	defer server.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	for origin, valid := range map[string]bool{
		"https://broker.example": true, "https://10.0.0.1:8443": true, "https://[fd00::1]:8443": true, "HTTPS://broker.example": true,
		"": false, "broker.example": false, "http://broker.example": false, "https://": false, "https://:8443": false,
		"https:broker.example": false, "https://user@broker.example": false, "https://@broker.example": false,
		"https://broker.example/": false, "https://broker.example/path": false, "https://broker.example?": false,
		"https://broker.example?a=b": false, "https://broker.example#part": false,
	} {
		if _, err := parseBrokerTrust(origin, ca); (err == nil) != valid {
			t.Errorf("origin %q: %v", origin, err)
		}
	}

	trust, err := parseBrokerTrust(server.URL, ca)
	if err != nil {
		t.Fatal(err)
	}
	response, err := trust.HTTP.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusFound {
		t.Fatalf("the client followed a redirect: %s", response.Status)
	}
}
