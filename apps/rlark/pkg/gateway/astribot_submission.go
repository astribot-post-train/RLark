package gateway

import (
	"errors"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

type workloadSubmitter struct {
	username string
	id       string
}

// record writes the submitter on a new object's annotations, in place of any the request claims.
func (s workloadSubmitter) record(annotations map[string]any) {
	delete(annotations, tenant.SubmittedByAnnotation)
	delete(annotations, tenant.SubmitterIDAnnotation)
	if s.username == "" {
		return
	}
	annotations[tenant.SubmittedByAnnotation] = s.username
	if s.id != "" {
		annotations[tenant.SubmitterIDAnnotation] = s.id
	}
}

// dropPatchedIdentity takes the tenant, creator and submitter out of a merge patch. Metadata or annotations that are
// not an object (null) are refused: they would delete those keys.
func dropPatchedIdentity(patch map[string]any) error {
	value, present := patch["metadata"]
	if !present {
		return nil
	}
	metadata, ok := value.(map[string]any)
	if !ok {
		return errors.New("metadata patch must be an object")
	}
	if labels, ok := metadata["labels"].(map[string]any); ok {
		delete(labels, tenant.IDLabel)
	}
	value, present = metadata["annotations"]
	if !present {
		return nil
	}
	annotations, ok := value.(map[string]any)
	if !ok {
		return errors.New("annotations patch must be an object")
	}
	delete(annotations, tenant.CreatedByAnnotation)
	delete(annotations, tenant.SubmittedByAnnotation)
	delete(annotations, tenant.SubmitterIDAnnotation)
	return nil
}

func (g *Gateway) verifiedSubmitter(c *gin.Context, resource string) (workloadSubmitter, error) {
	if resource != "jobs" && resource != "workflows" {
		return workloadSubmitter{}, nil
	}
	subject := c.GetString(authSubjectKey)
	account, machine := strings.CutPrefix(subject, serviceAccountSubject)
	raw := c.GetHeader(submission.Header)
	if raw == "" {
		if machine {
			return workloadSubmitter{}, nil
		}
		return workloadSubmitter{username: subject}, nil
	}
	if len(g.submissionKey) == 0 || !machine ||
		(account != "astribot-iam-admin" && account != "astribot-iam-operator") {
		return workloadSubmitter{}, errors.New("workload submission assertion requires an IAM service account")
	}
	claims, err := submission.Verify(g.submissionKey, raw, account, c.Request.URL.Path)
	if err != nil {
		return workloadSubmitter{}, err
	}
	return workloadSubmitter{username: claims.Username, id: claims.Subject}, nil
}
