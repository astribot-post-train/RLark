package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const nodeJoinCleanupAnnotation = "station.rlark.io/admission-cleanup"

var retiredAdmissionExpiry = metav1.NewTime(time.Unix(0, 0).UTC())

// joinAdmissionCleanup is, on a join, the retired Admission of its code: it survives the deletion of the Admission.
type joinAdmissionCleanup struct {
	AdmissionUID     types.UID
	AdmissionVersion string
}

func admissionCleanupConflict(j *rlark.NodeJoin, message string) error {
	return apierrors.NewConflict(stationidentity.NodeAdmissionGVR.GroupResource(), j.Spec.NodeName, fmt.Errorf("%s", message))
}

func readJoinAdmissionCleanup(j *rlark.NodeJoin) (joinAdmissionCleanup, error) {
	var receipt joinAdmissionCleanup
	raw := j.Annotations[nodeJoinCleanupAnnotation]
	if raw == "" {
		return receipt, nil
	}
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil || receipt.AdmissionUID == "" || receipt.AdmissionVersion == "" {
		return receipt, admissionCleanupConflict(j, "the stored Admission cleanup receipt is invalid")
	}
	return receipt, nil
}

// storeJoinAdmissionCleanup writes the receipt on the join, if it is still as it was read.
func (g *Service) storeJoinAdmissionCleanup(ctx context.Context, j *rlark.NodeJoin, receipt joinAdmissionCleanup) error {
	encoded, _ := json.Marshal(receipt)
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"resourceVersion": j.ResourceVersion, "annotations": map[string]string{nodeJoinCleanupAnnotation: string(encoded)},
	}})
	written, err := g.kubeClient.RlinfV1alpha1().NodeJoins().Patch(ctx, j.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return err
	}
	j.ResourceVersion, j.Annotations = written.ResourceVersion, written.Annotations
	return nil
}

// retireJoinAdmission deletes the join's unredeemed Admission in steps a clear can go on from: it is marked and expired,
// so that nothing redeems it any more, its UID and version are recorded on the join, it is deleted at that version, and
// it is seen gone before its Hub is cleared.
func (g *Service) retireJoinAdmission(
	ctx context.Context, j *rlark.NodeJoin, namespace string, admission *stationv1alpha1.NodeAdmission, receipt joinAdmissionCleanup,
) error {
	facts := j.Status.Facts
	if facts.DeclaredHub && (facts.PublicKey == "" || facts.TunnelAddress == "") {
		return admissionCleanupConflict(j, "the Hub declaration has no verified key or address for cleanup")
	}
	if receipt.AdmissionUID != "" && receipt.AdmissionUID != admission.UID {
		return admissionCleanupConflict(j, "the Admission identity does not match the original cleanup")
	}
	resource := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
	version, err := fenceAdmission(ctx, resource, j, admission, receipt)
	if err != nil {
		return err
	}
	retired := joinAdmissionCleanup{AdmissionUID: admission.UID, AdmissionVersion: version}
	if receipt != retired {
		if err := g.storeJoinAdmissionCleanup(ctx, j, retired); err != nil {
			return fmt.Errorf("record the original SSH admission cleanup: %w", err)
		}
	}
	if err := resource.Delete(ctx, admission.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &retired.AdmissionUID, ResourceVersion: &retired.AdmissionVersion},
	}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete the retired SSH admission: %w", err)
	}
	if _, err := resource.Get(ctx, admission.Name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		if err != nil {
			return err
		}
		return admissionCleanupConflict(j, "the original Admission has not cleared or a replacement exists; retry cleanup")
	}
	return nil
}

// fenceAdmission marks the Admission as retired by the join and expires it, unless an earlier clear has; it answers the
// version that holds both.
func fenceAdmission(
	ctx context.Context, resource dynamic.ResourceInterface, j *rlark.NodeJoin, admission *stationv1alpha1.NodeAdmission, receipt joinAdmissionCleanup,
) (string, error) {
	marker := admission.Annotations[stationidentity.AdmissionCleanupAnnotation]
	begun := receipt.AdmissionUID != "" || marker != ""
	switch {
	case begun && marker != string(j.UID):
		return "", admissionCleanupConflict(j, "the Admission retirement owner changed")
	case admission.DeletionTimestamp != nil:
		return "", admissionCleanupConflict(j, "the original Admission is still being deleted; retry cleanup")
	case begun && !admission.Spec.ExpiresAt.Equal(&retiredAdmissionExpiry):
		return "", admissionCleanupConflict(j, "the retired Admission expiry changed")
	case begun:
		return admission.ResourceVersion, nil
	}
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, stationidentity.AdmissionCleanupAnnotation, string(j.UID))
	admission.Spec.ExpiresAt = retiredAdmissionExpiry
	object, err := toUnstructured(admission)
	if err != nil {
		return "", err
	}
	written, err := resource.Update(ctx, object, metav1.UpdateOptions{})
	if err != nil {
		return "", fmt.Errorf("retire the unused SSH admission: %w", err)
	}
	return written.GetResourceVersion(), nil
}
