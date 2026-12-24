package clusterupgrade

import (
	"context"
	"errors"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

var ErrBatchAuthority = errors.New("member can write upgrade approval resources or its permissions could not be verified")

// Effective permissions can differ from the role templates. Old Agents must
// refresh their roles before the management plane can trust child provenance.
func verifyBatchWriters(ctx context.Context, management kubernetes.Interface, namespace, child, parent string) error {
	identity := "system:serviceaccount:" + namespace + ":" + apis.RLarkAgentServiceAccountName
	groups := []string{"system:serviceaccounts", "system:serviceaccounts:" + namespace, "system:authenticated"}
	for _, target := range []authv1.ResourceAttributes{
		{Resource: "clusterupgradejobs", Namespace: namespace, Name: child},
		{Resource: "upgradejobs", Name: parent},
		{Resource: "clusters", Name: namespace},
	} {
		target.Group = rlark.GroupVersion.Group
		for _, verb := range []string{"create", "update", "patch", "delete", "deletecollection"} {
			attributes := target
			attributes.Verb = verb
			if verb == "create" || verb == "deletecollection" {
				attributes.Name = ""
			}
			sar, err := management.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authv1.SubjectAccessReview{
				Spec: authv1.SubjectAccessReviewSpec{User: identity, Groups: groups, ResourceAttributes: &attributes},
			}, metav1.CreateOptions{})
			if err != nil {
				return err
			}
			if sar.Status.Allowed || sar.Status.EvaluationError != "" {
				return ErrBatchAuthority
			}
		}
	}
	return nil
}
