package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
