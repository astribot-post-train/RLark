package controller

import (
	"context"
	"fmt"
	"reflect"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// setRobotHolder writes who holds a robot on its NodeAdmission. One that is its vendor's by this has kept no components
// of its node: only the end of a return (Hold) leaves it with them.
func setRobotHolder(ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, holder string) error {
	return updateRobotAdmission(ctx, reader, writer, name, func(admission *stationv1alpha1.NodeAdmission) {
		holdRobot(admission, holder, false)
	})
}

// updateRobotAdmission changes a robot's NodeAdmission, which is written only when that made it another.
func updateRobotAdmission(
	ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, change func(*stationv1alpha1.NodeAdmission),
) error {
	admission, err := readAdmission(ctx, reader, name.Namespace, name.Name)
	if err != nil {
		return err
	}
	before := admission.DeepCopy()
	change(admission)
	if reflect.DeepEqual(before, admission) {
		return nil
	}
	if err := writer.Update(ctx, admission); err != nil {
		return fmt.Errorf("write the holder of %s: %w", name.Name, err)
	}
	return nil
}

// holdRobot gives a robot its holder, as one of the machine's own labels, and says whether it keeps its components.
// A takeover never takes them away: one that stops on its way is asked for again with them.
func holdRobot(admission *stationv1alpha1.NodeAdmission, holder string, kept bool) {
	keptAsAsked := holder == stationv1alpha1.RobotHeldRLark || kept == (admission.Annotations[RobotKeptAnnotation] != "")
	if admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] == holder && keptAsAsked {
		return
	}
	setOwnLabel(admission, stationv1alpha1.RobotHolderLabel, holder)
	if kept {
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, RobotKeptAnnotation, "true")
	} else if holder == stationv1alpha1.RobotHeldVendor {
		delete(admission.Annotations, RobotKeptAnnotation)
	}
}

// oweHandover records since when a robot's handover to its vendor is owed, or that it is no longer.
func oweHandover(admission *stationv1alpha1.NodeAdmission, owed bool, now time.Time) {
	switch {
	case !owed:
		delete(admission.Annotations, HandoverOwedAnnotation)
	case admission.Annotations[HandoverOwedAnnotation] == "":
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, HandoverOwedAnnotation, now.UTC().Format(time.RFC3339))
	}
}
