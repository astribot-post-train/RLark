package gateway

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/persistence"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// publicJobSummary lists display fields independently of the Job resource.
// New fields in Job metadata, status and workload templates stay private.
type publicJobSummary struct {
	Name           string                   `json:"name"`
	DisplayName    string                   `json:"displayName"`
	Type           string                   `json:"type"`
	Phase          string                   `json:"phase"`
	SubmittedBy    string                   `json:"submittedBy,omitempty"`
	SubmittedAt    metav1.Time              `json:"submittedAt"`
	StoppedAt      *metav1.Time             `json:"stoppedAt,omitempty"`
	Workers        int                      `json:"workers"`
	RunningWorkers int                      `json:"runningWorkers"`
	RoleCount      int                      `json:"roleCount"`
	Tags           []rlarkiov1alpha1.JobTag `json:"tags,omitempty"`
}

func summarizePublicJob(job rlarkiov1alpha1.Job) publicJobSummary {
	roles := map[string]bool{}
	for _, task := range job.Spec.Tasks {
		if role := taskRole(task); role != "" {
			roles[role] = true
		}
	}
	running := 0
	for _, task := range job.Status.Tasks {
		if task.Phase == rlarkiov1alpha1.TaskPhaseRunning {
			running++
		}
	}
	return publicJobSummary{
		Name:           job.Name,
		DisplayName:    cmp.Or(job.Annotations[jobDisplayNameAnnotation], job.Name),
		Type:           jobType(job),
		Phase:          jobPhase(job),
		SubmittedBy:    jobSubmitter(job),
		SubmittedAt:    job.CreationTimestamp,
		StoppedAt:      job.Status.EndTime,
		Workers:        len(job.Spec.Tasks),
		RunningWorkers: running,
		RoleCount:      len(roles),
		Tags:           job.Spec.Tags,
	}
}

// handleListJobSummaries lists the same Jobs as handleListJobs, each as its public summary.
func (g *Gateway) handleListJobSummaries(c *gin.Context) {
	if g.persistenceBackend != nil {
		if result, ok := g.listFromPersistence(c, "jobs"); ok {
			respondStoredJobSummaries(c, result)
		}
		return
	}
	if jobs, limit, ok := g.listJobsKube(c); ok {
		respondJobSummaries(c, jobs, limit)
	}
}

// jobSubmitter is who submitted the Job. A Job without one was made by the person who created it, unless a service
// account did.
func jobSubmitter(job rlarkiov1alpha1.Job) string {
	submitter := strings.TrimSpace(job.Annotations[tenant.SubmittedByAnnotation])
	creator := strings.TrimSpace(job.Annotations[tenant.CreatedByAnnotation])
	if submitter == "" && !strings.HasPrefix(creator, serviceAccountSubject) {
		return creator
	}
	return submitter
}

// jobPhase is the Job's phase with what was asked of it but has not happened yet.
func jobPhase(job rlarkiov1alpha1.Job) string {
	phase := cmp.Or(string(job.Status.Phase), "Pending")
	switch {
	case job.DeletionTimestamp != nil && phase != "Stopped":
		return "Deleting"
	case job.Spec.Suspended && (phase == "Pending" || phase == "Running"):
		return "Stopping"
	}
	return phase
}

// taskRole is the role the task's main container runs as, else the task's name.
func taskRole(task rlarkiov1alpha1.JobTaskTemplate) string {
	template := task.Workload.Template
	if template == nil {
		return task.Name
	}
	main := slices.IndexFunc(template.Spec.Containers, func(container corev1.Container) bool { return container.Name == "main" })
	if main < 0 {
		return task.Name
	}
	env := template.Spec.Containers[main].Env
	role := slices.IndexFunc(env, func(variable corev1.EnvVar) bool { return variable.Name == "RLARK_TASK_ROLE" })
	if role < 0 {
		return task.Name
	}
	return env[role].Value
}

// jobType is the type the console labels a Job with when it submits one. A Job submitted through the API carries no
// label and is told by its tasks' roles.
func jobType(job rlarkiov1alpha1.Job) string {
	labelled := job.Labels["rlark.io/job-type"]
	if slices.Contains([]string{"RL", "DataCollection", "Evaluation", "Custom"}, labelled) {
		return labelled
	}
	has := func(role string) bool {
		return slices.ContainsFunc(job.Spec.Tasks, func(task rlarkiov1alpha1.JobTaskTemplate) bool {
			return strings.EqualFold(string(task.Role), role)
		})
	}
	switch {
	case has("actor"):
		return "RL"
	case has("env") && has("rollout"):
		return "Evaluation"
	case has("env"):
		return "DataCollection"
	case has("rollout"):
		return "RL"
	}
	return "Custom"
}

// respondStoredJobSummaries answers a list read from the persistence backend.
func respondStoredJobSummaries(c *gin.Context, result *persistence.ListResult) {
	items := make([]publicJobSummary, 0, len(result.Items))
	for _, item := range result.Items {
		job := rlarkiov1alpha1.Job{}
		data, err := json.Marshal(item)
		if err != nil || json.Unmarshal(data, &job) != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid stored Job")
			return
		}
		items = append(items, summarizePublicJob(job))
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": result.Total})
}

// respondJobSummaries answers a list read from kcp.
func respondJobSummaries(c *gin.Context, jobs *rlarkiov1alpha1.JobList, limit int) {
	items := make([]any, 0, len(jobs.Items))
	for _, job := range jobs.Items {
		items = append(items, summarizePublicJob(job))
	}
	metadata := map[string]any{"continue": jobs.Continue}
	if jobs.RemainingItemCount != nil {
		metadata["remainingItemCount"] = float64(*jobs.RemainingItemCount)
	}
	c.JSON(http.StatusOK, withListEnvelope(map[string]any{"items": items, "metadata": metadata}, limit))
}
