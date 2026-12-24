package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const nodeJoinCleanupAnnotation = "station.rlark.io/admission-cleanup"

// joinAdmissionCleanup is, on a join, the Admission of its code that a clear retired: it survives the Admission's deletion.
type joinAdmissionCleanup struct{ AdmissionUID types.UID }

func admissionCleanupConflict(j *rlark.NodeJoin, message string) error {
	return apierrors.NewConflict(stationidentity.NodeAdmissionGVR.GroupResource(), j.Spec.NodeName, errors.New(message))
}

func readJoinAdmissionCleanup(j *rlark.NodeJoin) (receipt joinAdmissionCleanup, err error) {
	if raw := j.Annotations[nodeJoinCleanupAnnotation]; raw != "" {
		err = json.Unmarshal([]byte(raw), &receipt)
	}
	return receipt, err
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

// retireJoinAdmission deletes the join's unredeemed Admission, in steps a clear that was cut off does again. It is marked
// and expired first, by an update that a machine redeeming the code meanwhile refuses; from then on nothing redeems or
// reissues it. Only so can the join record that its code was never used, and the record is there before the Admission
// is gone.
func (g *Service) retireJoinAdmission(
	ctx context.Context, j *rlark.NodeJoin, namespace string, admission *stationv1alpha1.NodeAdmission, receipt joinAdmissionCleanup,
) error {
	if receipt.AdmissionUID != "" && receipt.AdmissionUID != admission.UID {
		return admissionCleanupConflict(j, "the Admission identity does not match the original cleanup")
	}
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, nodeadmission.CleanupAnnotation, string(j.UID))
	admission.Spec.ExpiresAt = metav1.NewTime(time.Unix(0, 0).UTC())
	resource := g.admissions(namespace)
	retired, err := typedobject.Update(ctx, resource, admission)
	if err != nil {
		return fmt.Errorf("retire the unused SSH admission: %w", err)
	}
	if err := g.storeJoinAdmissionCleanup(ctx, j, joinAdmissionCleanup{AdmissionUID: admission.UID}); err != nil {
		return fmt.Errorf("record the original SSH admission cleanup: %w", err)
	}
	if err := resource.Delete(ctx, admission.Name, deleteAsRead(&retired)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete the retired SSH admission: %w", err)
	}
	return nil
}
