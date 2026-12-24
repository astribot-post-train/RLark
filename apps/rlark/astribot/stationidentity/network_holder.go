package stationidentity

import (
	"context"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// holder is what holds the document of the node with the key: its enrollment, or else the admission the machine
// redeemed and has not yet enrolled from; nil, none.
func (d *NetworkDocuments) holder(ctx context.Context, key string) (*KeyHolder, error) {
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
	return enrolledHolder(enrollment), nil
}

// enrollment is the enrollment the index has for the key, as it is now; nil when it is not Enrolled any more.
func (d *NetworkDocuments) enrollment(ctx context.Context, key string) (*v1alpha1.NetworkEnrollment, error) {
	enrolled, err := d.Enrolled.Lookup(ctx, key)
	if err != nil || enrolled[key] == nil {
		return nil, err
	}
	indexed := enrolled[key]
	object, err := d.Client.Resource(NetworkEnrollmentGVR).Namespace(indexed.namespace).Get(ctx, indexed.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	enrollment := typed[v1alpha1.NetworkEnrollment](object.Object)
	if enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
		return nil, nil
	}
	return enrollment, nil
}
