package gateway

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/persistence"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	displayName := job.Annotations[jobDisplayNameAnnotation]
	if displayName == "" {
		displayName = job.Name
	}
	submitter := strings.TrimSpace(job.Annotations["rlark.io/submitted-by"])
	creator := strings.TrimSpace(job.Annotations["rlark.io/created-by"])
	if submitter == "" && !strings.HasPrefix(creator, "service-account:") {
		submitter = creator
	}

	running := 0
	for _, task := range job.Status.Tasks {
		if task.Phase == "Running" {
			running++
		}
	}
	return publicJobSummary{
		Name: job.Name, DisplayName: displayName, Type: publicJobType(job), Phase: publicJobPhase(job),
		SubmittedBy: submitter, SubmittedAt: job.CreationTimestamp, StoppedAt: job.Status.EndTime,
		Workers: len(job.Spec.Tasks), RunningWorkers: running, RoleCount: publicRoleCount(job.Spec.Tasks), Tags: job.Spec.Tags,
	}
}

func publicJobPhase(job rlarkiov1alpha1.Job) string {
	phase := string(job.Status.Phase)
	switch {
	case job.DeletionTimestamp != nil && phase != "Stopped":
		return "Deleting"
	case job.Spec.Suspended && (phase == "" || phase == "Pending" || phase == "Running"):
		return "Stopping"
	case phase == "":
		return "Pending"
	}
	return phase
}

// publicJobType is the type the console recorded on the Job, or the one its Tasks' categories tell.
func publicJobType(job rlarkiov1alpha1.Job) string {
	switch recorded := job.Labels["rlark.io/job-type"]; recorded {
	case "RL", "DataCollection", "Evaluation", "Custom":
		return recorded
	}
	categories := map[string]bool{}
	for _, task := range job.Spec.Tasks {
		categories[strings.ToLower(string(task.Role))] = true
	}
	switch {
	case categories["actor"]:
		return "RL"
	case categories["env"] && categories["rollout"]:
		return "Evaluation"
	case categories["env"]:
		return "DataCollection"
	case categories["rollout"]:
		return "RL"
	default:
		return "Custom"
	}
}

func publicRoleCount(tasks []rlarkiov1alpha1.JobTaskTemplate) int {
	roles := map[string]bool{}
	for _, task := range tasks {
		if role := publicRoleName(task); role != "" {
			roles[role] = true
		}
	}
	return len(roles)
}

// publicRoleName is the role the console wrote into the Task's main container, or the Task's own name.
func publicRoleName(task rlarkiov1alpha1.JobTaskTemplate) string {
	if task.Workload.Template == nil {
		return task.Name
	}
	containers := task.Workload.Template.Spec.Containers
	main := slices.IndexFunc(containers, func(container corev1.Container) bool { return container.Name == "main" })
	if main < 0 {
		return task.Name
	}
	for _, variable := range containers[main].Env {
		if variable.Name == "RLARK_TASK_ROLE" {
			return variable.Value
		}
	}
	return task.Name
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
