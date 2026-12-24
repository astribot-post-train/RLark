package stationapi

import (
	"context"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// requestHolder is the holder of the document of a request's proven key; nil when it has answered the request, which is
// for what.
func (d *NetworkDocuments) requestHolder(w http.ResponseWriter, r *http.Request, key, what string) *stationidentity.KeyHolder {
	holder, err := d.holder(r.Context(), key)
	switch {
	case err != nil:
		unavailable(w, r, what, err, "network document storage unavailable")
	case holder == nil:
		writeError(w, r, http.StatusNotFound, "no document for this key")
	default:
		return holder
	}
	return nil
}

// holder is what holds the document of the node with the key: its enrollment, or else the admission the machine
// redeemed and has not yet enrolled from; nil, none.
func (d *NetworkDocuments) holder(ctx context.Context, key string) (*stationidentity.KeyHolder, error) {
	enrollment, err := d.enrollment(ctx, key)
	if err != nil {
		return nil, err
	}
	if enrollment == nil {
		admitted, err := d.Admitted.Lookup(ctx, key)
		return admitted[key], err
	}
	// The key may have left the enrollment since it was listed.
	if enrollment.Status.PublicKey != key {
		return nil, nil
	}
	return stationidentity.EnrolledHolder(enrollment), nil
}

// enrollment is the enrollment the index has for the key, as it is now; nil when it is not Enrolled any more.
func (d *NetworkDocuments) enrollment(ctx context.Context, key string) (*v1alpha1.NetworkEnrollment, error) {
	enrolled, err := d.Enrolled.Lookup(ctx, key)
	if err != nil || enrolled[key] == nil {
		return nil, err
	}
	indexed := enrolled[key]
	enrollment, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, d.Client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(indexed.Namespace), indexed.Name)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
		return nil, nil
	}
	return &enrollment, nil
}
