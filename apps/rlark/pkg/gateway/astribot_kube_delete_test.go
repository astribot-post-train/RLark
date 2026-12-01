package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/persistence"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestDeleteOfAnArchivedJob(t *testing.T) {
	for _, test := range []struct {
		name          string
		job           string
		tenant        string
		status        int
		recordDeleted bool
	}{
		{"only the archive has it", "archived", "team-a", http.StatusOK, true},
		{"another tenant's archive", "archived", "team-b", http.StatusNotFound, false},
		{"neither has it", "absent", "team-a", http.StatusNotFound, false},
		{"the management API has it", "live", "team-a", http.StatusOK, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			secrets := kubefake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: persistence.SecretPrefix + "jobs-archived", Namespace: "rlark"},
				Data:       map[string][]byte{"raw": []byte(`{"metadata":{"name":"archived","labels":{"` + tenant.IDLabel + `":"` + test.tenant + `"}}}`)},
			})
			client := clientset.NewSimpleClientset(&rlarkiov1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "live", Labels: map[string]string{tenant.IDLabel: "team-a"}}})
			g := &Gateway{
				kubeClient: client, accessors: registerAccessors(client),
				persistenceBackend: persistence.NewSecretBackendFromClientGo(secrets, "rlark"),
				users:              stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"team-a"}}},
			}
			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodDelete, "/probe", nil)
			c.Params = gin.Params{{Key: "name", Value: test.job}}
			c.Set(authSubjectKey, "user")
			g.handleKubeDelete("jobs")(c)

			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d (body %s)", recorder.Code, test.status, recorder.Body.String())
			}
			_, err := secrets.CoreV1().Secrets("rlark").Get(context.Background(), persistence.SecretPrefix+"jobs-archived", metav1.GetOptions{})
			if (err != nil) != test.recordDeleted {
				t.Fatalf("the record: %v, want deleted %v", err, test.recordDeleted)
			}
		})
	}
}
