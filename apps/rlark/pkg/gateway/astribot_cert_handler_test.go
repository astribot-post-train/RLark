package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestRevokeAnswersAsTheServerDid(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name           string
		upstreamStatus int
		response       string
		want           int
	}{
		{"persisted", 200, `{"persisted":true}`, 200},
		{"invalid identity", 400, `{}`, 400},
		{"store unavailable", 503, `{}`, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/revoke" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.upstreamStatus)
				_, _ = w.Write([]byte(tc.response))
			}))
			defer upstream.Close()
			g := &Gateway{config: Config{ServerAddress: upstream.URL}, serverTransport: http.DefaultTransport.(*http.Transport)}
			router := gin.New()
			router.POST("/", g.handleRevokeCertificateViaServer)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"cert_type":"x509","serial_number":"1","subject_key_id":"ab"}`)))
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestSignAgentCertificateDoesNotReturnCredentialsWhenPersistenceFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cert_pem":"test-certificate","key_pem":"test-private-key"}`))
	}))
	defer upstream.Close()
	cl := fake.NewSimpleClientset()
	g := &Gateway{rawClient: cl, config: Config{ServerAddress: upstream.URL}, serverTransport: http.DefaultTransport.(*http.Transport)}
	ns := g.managementNamespace()
	for _, s := range []*corev1.Secret{{ObjectMeta: metav1.ObjectMeta{Name: common.AdminCertSecretName, Namespace: ns}, Data: map[string][]byte{"client.crt": []byte("cert"), "client.key": []byte("key")}}, {ObjectMeta: metav1.ObjectMeta{Name: common.TLSCASecretName, Namespace: ns}, Data: map[string][]byte{"ca.crt": []byte("ca")}}} {
		if _, err := cl.CoreV1().Secrets(ns).Create(context.Background(), s, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	cl.PrependReactor("create", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("storage unavailable")
	})
	router := gin.New()
	router.POST("/", g.handleSignAgentCert)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"cluster_id":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "test-private-key") || strings.Contains(rec.Body.String(), "test-certificate") {
		t.Fatal("returned credentials on persistence failure")
	}
}

// Revoking a certificate is for an administrator, and a request without the certificate's identity is refused.
func TestRevokeRouteRequiresAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &Gateway{config: Config{JWTTokenTTL: time.Hour}, jwtSigningKey: []byte("01234567890123456789012345678901"), rawClient: fake.NewSimpleClientset()}
	router := gin.New()
	g.RegisterRoutes(router)
	for role, want := range map[string]int{"user": http.StatusForbidden, "admin": http.StatusBadRequest} {
		token, _, err := g.issueJWT(role, role)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/certificates/revoke", nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s: status = %d, want %d, body = %s", role, response.Code, want, response.Body.String())
		}
	}
}
