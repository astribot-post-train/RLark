package stations

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var errEnrollmentChanged = refuse.Conflict("the enrollment changed or no longer has a Node UID conflict; refresh the record")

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
func ForgetConflictingEnrollment(ctx context.Context, enrollments dynamic.ResourceInterface, name string, expected types.UID) *refuse.Refusal {
	_, refused := deleteEnrollment(ctx, enrollments, name, errEnrollmentChanged, func(record *stationv1alpha1.NetworkEnrollment) *refuse.Refusal {
		if record.UID != expected || !HasNodeUIDConflict(record) || !reportsAnotherNode(record) {
			return errEnrollmentChanged
		}
		return nil
	})
	return refused
}

// DeleteEnrollment deletes a site node's record when its node was removed (retired), when another Node reports under the
// name (Conflict), or when the node does not report (is not Bound) and RLark has no Node of the name. found is false for
// a record that is gone already.
func DeleteEnrollment(ctx context.Context, enrollments, nodes dynamic.ResourceInterface, name string) (found bool, refused *refuse.Refusal) {
	changed := refuse.Conflict("the record changed while it was being deleted: look at it again")
	return deleteEnrollment(ctx, enrollments, name, changed, func(record *stationv1alpha1.NetworkEnrollment) *refuse.Refusal {
		if HasNodeUIDConflict(record) {
			return refuse.Conflict("use the UID-bound action to clear this conflicting enrollment")
		}
		return enrollmentInUse(ctx, nodes, record)
	})
}

// deleteEnrollment deletes the record as it was read unless the rule refuses it; changed is the answer when it was written
// meanwhile. found is false for a record that is gone already.
func deleteEnrollment(
	ctx context.Context, enrollments dynamic.ResourceInterface, name string, changed *refuse.Refusal,
	rule func(*stationv1alpha1.NetworkEnrollment) *refuse.Refusal,
) (found bool, refused *refuse.Refusal) {
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, name)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, refuse.Unavailable(refuse.StationRequestFailed)
	}
	if refused := rule(&record); refused != nil {
		return true, refused
	}
	asRead := &metav1.Preconditions{UID: &record.UID, ResourceVersion: &record.ResourceVersion}
	err = enrollments.Delete(ctx, name, metav1.DeleteOptions{Preconditions: asRead})
	if apierrors.IsConflict(err) {
		return true, changed
	}
	return true, refuse.Delete(err, "", refuse.StationRequestFailed)
}

// enrollmentInUse refuses to delete the record of a node that is in its cluster; nil when the record may go.
func enrollmentInUse(ctx context.Context, nodes dynamic.ResourceInterface, record *stationv1alpha1.NetworkEnrollment) *refuse.Refusal {
	phase := EnrollmentPhase(record)
	if record.Spec.Retired || phase == "Conflict" {
		return nil
	}
	_, err := nodes.Get(ctx, record.Name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return refuse.Unavailable(refuse.StationRequestFailed)
	}
	if err == nil || phase == "Bound" {
		return refuse.Conflict("the node is in the cluster: remove it first")
	}
	return nil
}
