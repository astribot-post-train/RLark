package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	kubeclientsetfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
)

// A management plane that does not answer is not an invalid request body.
func TestCreateUpgradeJobReportsAManagementPlaneFailure(t *testing.T) {
	g := setupTestGateway()
	g.kubeClient.(*kubeclientsetfake.Clientset).PrependReactor("list", "clusters", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewTimeoutError("kcp is stalled", 1)
	})
	router := gin.New()
	router.POST("/api/v1/upgrade-jobs", g.rlinfv1alpha1CreateUpgradeJob)
	create := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/upgrade-jobs", strings.NewReader(body)))
		return w
	}

	stalled := create(`{"spec":{"image":"rlarkadm:v1","clusterNames":["beijing"]}}`)
	assert.Equal(t, http.StatusServiceUnavailable, stalled.Code)
	assert.Contains(t, stalled.Body.String(), "kcp is stalled")
	assert.Equal(t, http.StatusBadRequest, create(`{"spec":{}}`).Code)
}
