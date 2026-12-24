package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
)

func TestRegistryBrowse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var requests atomic.Int32
	var failing atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		user, password, ok := request.BasicAuth()
		if !ok || user != "robot" || password != "private-secret" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		if failing.Load() {
			writer.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch request.URL.Path {
		case "/v2/_catalog":
			if request.URL.Query().Get("last") == "" {
				writer.Header().Set("Link", `</v2/_catalog?last=rlark%2Fagent&n=50>; rel="next"`)
				_, _ = writer.Write([]byte(`{"repositories":["rlark/agent"]}`))
			} else {
				_, _ = writer.Write([]byte(`{"repositories":["rlark/gateway"]}`))
			}
		case "/v2/rlark/agent/tags/list":
			_, _ = writer.Write([]byte(`{"name":"rlark/agent","tags":["v1"]}`))
		case "/v2/rlark/agent/manifests/v1":
			if request.Method != http.MethodHead {
				writer.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			writer.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "https://")
	credential, err := normalizeImageRegistryCredential("Test", address, "robot", "private-secret", clusterSelection{Mode: clusterSelectionNone})
	require.NoError(t, err)
	secret, err := buildImageRegistryReplicationSecret("management", "ir-0123456789abcdef", credential)
	require.NoError(t, err)
	registries := registry.NewBrowser([]string{address})
	registries.HTTP.Transport = server.Client().Transport
	gateway := &Gateway{
		config:    Config{KubeClientConfig: configs.KubernetesClientConfig{Namespace: "management"}},
		rawClient: fake.NewSimpleClientset(secret), astribotState: astribotState{registries: registries},
		jwtSigningKey: []byte("01234567890123456789012345678901"),
	}
	router := gin.New()
	gateway.RegisterRoutes(router)
	admin, _, err := gateway.issueJWT("admin", "admin")
	require.NoError(t, err)
	user, _, err := gateway.issueJWT("user", "user")
	require.NoError(t, err)
	call := func(path, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/image-registries/ir-0123456789abcdef/"+path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		require.NotContains(t, recorder.Body.String(), "private-secret")
		return recorder
	}
	require.Equal(t, http.StatusForbidden, call("repositories", user).Code)
	require.Zero(t, requests.Load())
	first := call("repositories", admin)
	require.Equal(t, http.StatusOK, first.Code)
	require.JSONEq(t, `{"items":["rlark/agent"],"next":"rlark/agent"}`, first.Body.String())
	second := call("repositories?last="+url.QueryEscape("rlark/agent"), admin)
	require.Equal(t, http.StatusOK, second.Code)
	require.JSONEq(t, `{"items":["rlark/gateway"],"next":""}`, second.Body.String())
	require.Equal(t, http.StatusOK, call("tags?repository=rlark%2Fagent", admin).Code)
	// rlark/gateway has no tags (pushed by digest only): the registry answers 404, the Gateway an empty list.
	untagged := call("tags?repository=rlark%2Fgateway", admin)
	require.Equal(t, http.StatusOK, untagged.Code)
	require.JSONEq(t, `{"items":[],"next":""}`, untagged.Body.String())
	require.Contains(t, call("manifest?repository=rlark%2Fagent&tag=v1", admin).Body.String(), strings.Repeat("a", 64))
	require.Equal(t, http.StatusBadRequest, call("tags?repository=..%2Ffoo", admin).Code)
	failing.Store(true)
	require.Equal(t, http.StatusBadGateway, call("repositories", admin).Code)
	failing.Store(false)
	require.Equal(t, http.StatusOK, call("repositories", admin).Code)
	_, err = gateway.rawClient.CoreV1().Secrets("management").Get(context.Background(), secret.Name, metav1.GetOptions{})
	require.NoError(t, err)
}
