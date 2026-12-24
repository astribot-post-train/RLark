package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestNetworkObservabilityRoutesArePreviewAndAdminProtected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := []byte("01234567890123456789012345678901")
	path := "/api/v1/network/overview"
	request := func(router http.Handler, token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}

	disabled := gin.New()
	(&Gateway{}).RegisterRoutes(disabled)
	if response := request(disabled, ""); response.Code != http.StatusNotFound {
		t.Fatalf("disabled preview route status = %d, want 404", response.Code)
	}

	enabledGateway := &Gateway{config: Config{AstribotConfig: AstribotConfig{NetworkObservability: true}, JWTTokenTTL: time.Hour}, jwtSigningKey: key}
	enabled := gin.New()
	enabledGateway.RegisterRoutes(enabled)
	if response := request(enabled, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated route status = %d, want 401", response.Code)
	}
	userToken, _, err := enabledGateway.issueJWT("user", "user")
	if err != nil {
		t.Fatal(err)
	}
	if response := request(enabled, userToken); response.Code != http.StatusForbidden {
		t.Fatalf("non-admin route status = %d, want 403", response.Code)
	}
	adminToken, _, err := enabledGateway.issueJWT("admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if response := request(enabled, adminToken); response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), CodeNotConfigured) {
		t.Fatalf("admin handler without configured database status = %d, want 404", response.Code)
	}
}
