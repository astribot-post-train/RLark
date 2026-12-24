package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/persistence"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type jobSummaryBackend struct {
	items []map[string]any
	opts  db.ListOptions
}

func (b *jobSummaryBackend) Save(context.Context, db.ResourceModel) error { return nil }
func (b *jobSummaryBackend) Load(context.Context, string, string, string) (*persistence.Resource, error) {
	return nil, nil
}
func (b *jobSummaryBackend) List(_ context.Context, kind string, opts db.ListOptions) (*persistence.ListResult, error) {
	b.opts = opts
	if kind != "jobs" {
		return nil, nil
	}
	items := make([]map[string]any, 0, len(b.items))
	for _, item := range b.items {
		metadata, _ := item["metadata"].(map[string]any)
		labels, _ := metadata["labels"].(map[string]any)
		matches := true
		for _, selector := range opts.LabelSelector {
			value, _ := labels[selector.Key].(string)
			if selector.Op == "in" {
				matches = matches && strings.Contains(","+selector.Value+",", ","+value+",")
			} else {
				matches = matches && value == selector.Value
			}
		}
		if matches {
			items = append(items, item)
		}
	}
	return &persistence.ListResult{Items: items, Total: len(items)}, nil
}
func (b *jobSummaryBackend) Delete(context.Context, string, string, string) error { return nil }

func publicJobTestContext(path string, role string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, path, nil)
	c.Set(authRoleKey, role)
	c.Set(authSubjectKey, "member")
	return c, recorder
}

func summaryJob(name, tenantID string) *rlarkiov1alpha1.Job {
	return &rlarkiov1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{tenant.IDLabel: tenantID, "team": "robotics"}},
		Spec:       rlarkiov1alpha1.JobSpec{Tasks: []rlarkiov1alpha1.JobTaskTemplate{{TaskSpec: rlarkiov1alpha1.TaskSpec{Role: "Actor"}}}},
		Status:     rlarkiov1alpha1.JobStatus{Phase: rlarkiov1alpha1.JobPhaseRunning},
	}
}

func TestJobSummaryKubeTenantFilterAndProjection(t *testing.T) {
	jobA, jobB := summaryJob("visible", "team-a"), summaryJob("hidden", "team-b")
	jobA.Spec.Tasks[0].Workload.Template = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
		Name: "main", Command: []string{"SECRET_COMMAND"}, Env: []corev1.EnvVar{{Name: "TOKEN", Value: "SECRET_ENV"}},
		VolumeMounts: []corev1.VolumeMount{{Name: "secret-volume", MountPath: "/private"}},
	}}}}
	jobA.Spec.SSHPublicKey = "SECRET_SSH"
	jobA.Annotations = map[string]string{"private": "SECRET_ANNOTATION"}
	jobA.Status.Tasks = []rlarkiov1alpha1.JobTaskStatus{{Phase: rlarkiov1alpha1.TaskPhaseRunning, Message: "SECRET_STATUS"}}
	jobA.Spec.Tasks[0].Name = "actor"
	client := clientset.NewSimpleClientset(jobA, jobB)
	accessors := registerAccessors(client)
	var listedWith metav1.ListOptions
	accessors["jobs"].list = func(ctx context.Context, _ string, opts metav1.ListOptions) (any, error) {
		listedWith = opts
		list, err := client.RlinfV1alpha1().Jobs().List(ctx, opts)
		if err == nil {
			list.Continue = "next-page"
			remaining := int64(4)
			list.RemainingItemCount = &remaining
		}
		return list, err
	}
	g := &Gateway{
		accessors: accessors,
		users:     stubUserProvider{caller: &user{ID: "member", TenantIDs: []string{"team-a"}}},
	}
	c, recorder := publicJobTestContext("/api/v1/rlinf.io/v1alpha1/job-summaries?labelSelector=team%3Drobotics&limit=1&continue=cursor", "user")
	g.handleListJobSummaries(c)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	items := response["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "visible" {
		t.Fatalf("tenant-filtered items = %#v", items)
	}
	if response["limit"] != float64(1) || response["hasMore"] != true || response["metadata"].(map[string]any)["continue"] != "next-page" {
		t.Fatalf("paging envelope = %#v", response)
	}
	if listedWith.Limit != 1 || listedWith.Continue != "cursor" || listedWith.LabelSelector != "team=robotics" {
		t.Fatalf("Kubernetes list options lost filters or pagination: %#v", listedWith)
	}
	body := recorder.Body.String()
	for _, secret := range []string{"SECRET_ENV", "SECRET_COMMAND", "SECRET_SSH", "SECRET_ANNOTATION", "SECRET_STATUS", "secret-volume", "/private"} {
		if strings.Contains(body, secret) {
			t.Errorf("summary leaked %q: %s", secret, body)
		}
	}
	item := items[0].(map[string]any)
	for _, field := range []string{"spec", "status", "metadata"} {
		if _, exists := item[field]; exists {
			t.Fatalf("summary contains raw Job field %q: %s", field, body)
		}
	}
}

func TestJobSummaryPersistenceTenantFilterAndPagination(t *testing.T) {
	backend := &jobSummaryBackend{items: []map[string]any{
		{"metadata": map[string]any{"name": "visible", "labels": map[string]any{tenant.IDLabel: "team-a", "team": "robotics"}}, "spec": map[string]any{"tasks": []any{}}},
		{"metadata": map[string]any{"name": "hidden", "labels": map[string]any{tenant.IDLabel: "team-b", "team": "robotics"}}, "spec": map[string]any{"tasks": []any{}}},
	}}
	g := &Gateway{
		persistenceBackend: backend,
		users:              stubUserProvider{caller: &user{ID: "member", TenantIDs: []string{"team-a"}}},
	}
	c, recorder := publicJobTestContext("/api/v1/rlinf.io/v1alpha1/job-summaries?labelSelector=team%3Drobotics&limit=2&offset=3", "user")
	g.handleListJobSummaries(c)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Items []publicJobSummary `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Name != "visible" {
		t.Fatalf("tenant-filtered summaries = %#v", response.Items)
	}
	if backend.opts.Limit != 2 || backend.opts.Offset != 3 || len(backend.opts.LabelSelector) != 2 {
		t.Fatalf("database list options lost filters or pagination: %#v", backend.opts)
	}
	if backend.opts.LabelSelector[1].Key != tenant.IDLabel || backend.opts.LabelSelector[1].Value != "team-a" {
		t.Fatalf("tenant selector = %#v", backend.opts.LabelSelector)
	}
	if strings.Contains(recorder.Body.String(), `"spec"`) || strings.Contains(recorder.Body.String(), `"metadata"`) {
		t.Fatalf("database summary contains raw Job fields: %s", recorder.Body.String())
	}
}

func TestJobSummaryAllowsJobWithoutPodTemplate(t *testing.T) {
	job := summaryJob("template-free", "team-a")
	if job.Spec.Tasks[0].Workload.Template != nil {
		t.Fatal("fixture unexpectedly has a Pod template")
	}
	if got := summarizePublicJob(*job); got.Name != "template-free" || got.Workers != 1 {
		t.Fatalf("summary = %#v", got)
	}
}

func TestJobSummaryTellsPhaseTypeRolesAndSubmitter(t *testing.T) {
	task := func(name, role, env string) rlarkiov1alpha1.JobTaskTemplate {
		template := rlarkiov1alpha1.JobTaskTemplate{Name: name, TaskSpec: rlarkiov1alpha1.TaskSpec{Role: rlarkiov1alpha1.TaskRole(role)}}
		if env != "" {
			template.Workload.Template = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
				{Name: "side", Env: []corev1.EnvVar{{Name: "RLARK_TASK_ROLE", Value: name}}},
				{Name: "main", Env: []corev1.EnvVar{{Name: "RLARK_TASK_ROLE", Value: env}}}}}}
		}
		return template
	}
	now := metav1.Now()
	for name, tc := range map[string]struct {
		job                    rlarkiov1alpha1.Job
		phase, jobType, person string
		roles                  int
	}{
		"evaluation without a label": {rlarkiov1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{tenant.CreatedByAnnotation: "alice"}},
			Spec: rlarkiov1alpha1.JobSpec{Tasks: []rlarkiov1alpha1.JobTaskTemplate{
				task("env-0", "Env", "collector"), task("env-1", "Env", "collector"), task("policy", "Rollout", "")}}},
			"Pending", "Evaluation", "alice", 2},
		"labelled, being stopped, made by a program": {rlarkiov1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"rlark.io/job-type": "Custom"}, Annotations: map[string]string{tenant.CreatedByAnnotation: "service-account:fleet"}},
			Spec:       rlarkiov1alpha1.JobSpec{Suspended: true, Tasks: []rlarkiov1alpha1.JobTaskTemplate{task("learner", "Actor", "")}}},
			"Stopping", "Custom", "", 1},
		"being deleted": {rlarkiov1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &now, Annotations: map[string]string{tenant.CreatedByAnnotation: "alice", tenant.SubmittedByAnnotation: "bob"}},
			Status:     rlarkiov1alpha1.JobStatus{Phase: rlarkiov1alpha1.JobPhaseRunning}},
			"Deleting", "Custom", "bob", 0},
	} {
		got := summarizePublicJob(tc.job)
		if got.Phase != tc.phase || got.Type != tc.jobType || got.SubmittedBy != tc.person || got.RoleCount != tc.roles {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestJobSummaryRouteRequiresAdministrator(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &Gateway{jwtSigningKey: []byte(strings.Repeat("k", 32)), accessors: registerAccessors(clientset.NewSimpleClientset())}
	router := gin.New()
	g.RegisterRoutes(router)
	for _, test := range []struct {
		role string
		want int
	}{{role: "user", want: http.StatusForbidden}, {role: "admin", want: http.StatusOK}} {
		t.Run(test.role, func(t *testing.T) {
			token, _, err := g.issueJWT(test.role, test.role)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/api/v1/rlinf.io/v1alpha1/job-summaries", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, test.want, recorder.Body.String())
			}
		})
	}
}

func TestJobListRawContractRemainsUnchanged(t *testing.T) {
	client := clientset.NewSimpleClientset(summaryJob("raw-job", "team-a"))
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}
	c, recorder := publicJobTestContext("/api/v1/rlinf.io/v1alpha1/jobs", roleAdmin)
	g.handleListJobs(c)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
	}
	for _, field := range []string{`"spec"`, `"status"`, `"metadata"`} {
		if !strings.Contains(recorder.Body.String(), field) {
			t.Errorf("raw Job list lost %s: %s", field, recorder.Body.String())
		}
	}
}
