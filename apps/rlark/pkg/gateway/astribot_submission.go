package gateway

import (
	"errors"
	"slices"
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
	metadata, err := patchedObject(patch, "metadata")
	if err != nil {
		return err
	}
	labels, _ := metadata["labels"].(map[string]any)
	delete(labels, tenant.IDLabel)
	annotations, err := patchedObject(metadata, "annotations")
	delete(annotations, tenant.CreatedByAnnotation)
	delete(annotations, tenant.SubmittedByAnnotation)
	delete(annotations, tenant.SubmitterIDAnnotation)
	return err
}

// patchedObject is the object a patch has at the key, nil when it does not name the key.
func patchedObject(patch map[string]any, key string) (map[string]any, error) {
	value, present := patch[key]
	object, ok := value.(map[string]any)
	if present && !ok {
		return nil, errors.New(key + " patch must be an object")
	}
	return object, nil
}

func (g *Gateway) verifiedSubmitter(c *gin.Context, resource string) (workloadSubmitter, error) {
	if resource != "jobs" && resource != "workflows" {
		return workloadSubmitter{}, nil
	}
	subject := actorOf(c)
	account, machine := strings.CutPrefix(subject, serviceAccountSubject)
	raw := c.GetHeader(submission.Header)
	if raw == "" {
		if machine {
			return workloadSubmitter{}, nil
		}
		return workloadSubmitter{username: subject}, nil
	}
	ofIAM := machine && slices.Contains([]string{"astribot-iam-admin", "astribot-iam-operator"}, account)
	if len(g.submissionKey) == 0 || !ofIAM {
		return workloadSubmitter{}, errors.New("workload submission assertion requires an IAM service account")
	}
	claims, err := submission.Verify(g.submissionKey, raw, account, c.Request.URL.Path)
	if err != nil {
		return workloadSubmitter{}, err
	}
	return workloadSubmitter{username: claims.Username, id: claims.Subject}, nil
}
