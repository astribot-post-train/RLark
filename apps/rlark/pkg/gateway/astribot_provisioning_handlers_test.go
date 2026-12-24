package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// A node join and a cluster provision are refused alike, in the Gateway's own envelope with the status of the workflow's
// refusal.
func TestJoinsAndProvisionsAnswerTheWorkflowsRefusals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g, _ := nodeAdmissionGateway()
	g.rawClient = kubefake.NewSimpleClientset()
	g.setupProvisioningWorkflow()
	running := rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionRunning, Stage: "precheck"}
	objects := g.kubeClient.RlinfV1alpha1()
	join := &rlarkv1alpha1.NodeJoin{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a.box"},
		Spec: rlarkv1alpha1.NodeJoinSpec{ClusterID: "cluster-a", NodeName: "box"}, Status: rlarkv1alpha1.NodeJoinStatus{StagedRunStatus: running}}
	if _, err := objects.NodeJoins().Create(t.Context(), join, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	provision := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-east-gpu"},
		Status: rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: running}}
	if _, err := objects.ClusterProvisions().Create(t.Context(), provision, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	const making = `{"type":"gpu","site":"east","address":"1.2.3.4","user":"root","password":"p"}`
	for _, test := range []struct {
		what       string
		handler    gin.HandlerFunc
		name, body string
		status     int
		answer     string
	}{
		{"join without a cluster", g.handleCreateNodeJoin, "", `{}`, http.StatusBadRequest, `{"code":"INVALID_REQUEST","message":"cluster_id is required"`},
		{"join with an unknown field", g.handleCreateNodeJoin, "", `{"x":1}`, http.StatusBadRequest, `"code":"INVALID_REQUEST"`},
		{"joins of no cluster", g.handleListNodeJoins, "", ``, http.StatusBadRequest, `{"code":"INVALID_QUERY_PARAMETER","message":"cluster_id is required"`},
		{"join that is not there", g.handleGetNodeJoin, "gone", ``, http.StatusNotFound, `"code":"RESOURCE_NOT_FOUND"`},
		{"retry of a running join", g.handleRetryNodeJoin, "cluster-a.box", `{}`, http.StatusConflict, `{"code":"RESOURCE_CONFLICT","message":"the join of box is Running: only a stopped one is retried"`},
		{"clear of a running join", g.handleClearNodeJoin, "cluster-a.box", ``, http.StatusConflict, `{"code":"RESOURCE_CONFLICT","message":"the join of box is running"`},
		{"invalid making", g.handleCreateClusterProvision, "", `{"type":"x"}`, http.StatusBadRequest, `"code":"INVALID_REQUEST"`},
		{"making that is left", g.handleCreateClusterProvision, "", making, http.StatusConflict, `"code":"RESOURCE_ALREADY_EXISTS"`},
		{"making without a release", g.handleCreateClusterProvision, "", strings.Replace(making, "east", "west", 1), http.StatusServiceUnavailable, `"code":"NOT_CONFIGURED"`},
		{"retry of a running making", g.handleRetryClusterProvision, "rlark-east-gpu", `{}`, http.StatusConflict, `"code":"RESOURCE_CONFLICT"`},
		{"code nobody waits for", g.handleClusterProvisionCode, "rlark-east-gpu", ``, http.StatusConflict, `"code":"RESOURCE_CONFLICT"`},
		{"clear of a running making", g.handleClearClusterProvision, "rlark-east-gpu", `{}`, http.StatusConflict, `"code":"RESOURCE_CONFLICT"`},
	} {
		if status, body := nodeAdmissionCall(t, test.handler, http.MethodPost, "/", test.name, test.body); status != test.status || !strings.Contains(string(body), test.answer) {
			t.Errorf("%s: %d %s, want %d with %s", test.what, status, body, test.status, test.answer)
		}
	}
}

// The console tells the refusals of a login apart by their reason.
func TestALoginsRefusalKeepsItsReason(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	respondFailure(c, "", &refuse.Refusal{Status: http.StatusUnprocessableEntity, AnswerReason: "LoginRejected", Message: "no"})
	if body := recorder.Body.String(); recorder.Code != 422 || !strings.HasPrefix(body, `{"code":"INVALID_REQUEST","message":"no","reason":"LoginRejected"`) {
		t.Fatalf("%d %s", recorder.Code, body)
	}
}
