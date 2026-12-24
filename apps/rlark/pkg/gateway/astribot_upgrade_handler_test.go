package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	kubeclientsetfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestCreateUpgradeJobRefusesTargetsThatCannotBeUpgraded(t *testing.T) {
	g := setupTestGateway(&rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "undeclared"}})
	router := gin.New()
	router.POST("/api/v1/upgrade-jobs", g.rlinfv1alpha1CreateUpgradeJob)
	for name, test := range map[string]struct{ spec, message string }{
		"no image":           {`{"clusterNames":["undeclared"]}`, "spec.image is required"},
		"cluster absent":     {`{"image":"upgrade:v1","clusterNames":["absent"]}`, "upgrade target cluster absent does not exist"},
		"driver undeclared":  {`{"image":"upgrade:v1","clusterNames":["undeclared"]}`, "upgrade target undeclared"},
		"no cluster matches": {`{"image":"upgrade:v1","clusterSelector":{"matchLabels":{"region":"north"}}}`, "no clusters match"},
	} {
		t.Run(name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/v1/upgrade-jobs", strings.NewReader(`{"spec":`+test.spec+`}`))
			router.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), test.message) {
				t.Fatalf("answered %d %s, want 400 with %q", response.Code, response.Body, test.message)
			}
		})
	}
	jobs, err := g.kubeClient.RlinfV1alpha1().UpgradeJobs().List(t.Context(), metav1.ListOptions{})
	if err != nil || len(jobs.Items) != 0 {
		t.Fatalf("a refused UpgradeJob was stored: %d, %v", len(jobs.Items), err)
	}
}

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
