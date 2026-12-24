package stations

import (
	"context"
	"errors"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var ErrEnrollmentChanged = errors.New("the enrollment changed or no longer has a Node UID conflict; refresh the record")

// HasNodeUIDConflict distinguishes stale enrollment identity from other kinds
// of conflict the Station controller may report.
func HasNodeUIDConflict(record *stationv1alpha1.NetworkEnrollment) bool {
	node := record.Status.Node
	if node == nil || node.State != stationv1alpha1.NodeStateConflict {
		return false
	}
	matched := meta.FindStatusCondition(node.Conditions, "IdentityMatched")
	return matched != nil && matched.Status == metav1.ConditionFalse && matched.Reason == "NodeUIDChanged"
}

// reportsAnotherNode says that the last report under the enrollment's name came from another Node instance.
func reportsAnotherNode(record *stationv1alpha1.NetworkEnrollment) bool {
	bound, observation := record.Spec.NodeUID, record.Status.Observation
	return bound != "" && observation != nil && observation.NodeUID != "" && observation.NodeUID != bound
}

// ForgetConflictingEnrollment owns only the original NetworkEnrollment. It
// has no Node or NodeOperation client, even if another Node uses the name.
func ForgetConflictingEnrollment(ctx context.Context, resource dynamic.ResourceInterface, name string, expected types.UID) error {
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, resource, name)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.UID != expected || !HasNodeUIDConflict(&record) || !reportsAnotherNode(&record) {
		return ErrEnrollmentChanged
	}
	asRead := &metav1.Preconditions{UID: &expected, ResourceVersion: &record.ResourceVersion}
	err = resource.Delete(ctx, name, metav1.DeleteOptions{Preconditions: asRead})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if apierrors.IsConflict(err) {
		return ErrEnrollmentChanged
	}
	return err
}
