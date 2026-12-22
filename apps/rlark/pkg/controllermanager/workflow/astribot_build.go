package workflow

import (
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// inheritSubmitter records a Workflow's submitter on the Job it makes.
func inheritSubmitter(wf *rlarkv1alpha1.Workflow, job *rlarkv1alpha1.Job) {
	submittedBy := wf.Annotations[tenant.SubmittedByAnnotation]
	if submittedBy == "" {
		return
	}
	job.Annotations[tenant.SubmittedByAnnotation] = submittedBy
	if id := wf.Annotations[tenant.SubmitterIDAnnotation]; id != "" {
		job.Annotations[tenant.SubmitterIDAnnotation] = id
	}
}
