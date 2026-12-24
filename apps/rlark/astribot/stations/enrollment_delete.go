package stations

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// DeleteEnrollment deletes a site node's record when its node was removed (retired), when another Node reports under the
// name (Conflict), or when the node does not report (is not Bound) and RLark has no Node of the name. It is deleted as it
// was read. found is false for a record that is gone already.
func DeleteEnrollment(ctx context.Context, enrollments, nodes dynamic.ResourceInterface, name string) (found bool, refused *refuse.Refusal) {
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, name)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, refuse.Unavailable(refuse.StationRequestFailed)
	}
	if HasNodeUIDConflict(&record) {
		return true, refuse.Conflict("use the UID-bound action to clear this conflicting enrollment")
	}
	if refused := enrollmentInUse(ctx, nodes, &record); refused != nil {
		return true, refused
	}
	asRead := &metav1.Preconditions{UID: &record.UID, ResourceVersion: &record.ResourceVersion}
	err = enrollments.Delete(ctx, name, metav1.DeleteOptions{Preconditions: asRead})
	if apierrors.IsConflict(err) {
		return true, refuse.Conflict("the record changed while it was being deleted: look at it again")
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
