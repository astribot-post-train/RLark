package controller

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// setRobotHolder writes who holds a robot on its NodeAdmission, and whether it has its node's components kept.
func setRobotHolder(ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, holder string, kept bool) error {
	return updateRobotAdmission(ctx, reader, writer, name, func(admission *stationv1alpha1.NodeAdmission) { holdRobot(admission, holder, kept) })
}

// updateRobotAdmission changes a robot's NodeAdmission, which is written only when that made it another.
func updateRobotAdmission(ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, change func(*stationv1alpha1.NodeAdmission)) error {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := reader.Get(ctx, name, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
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
	keptAsAsked := holder == RobotHeldRLark || kept == (admission.Annotations[RobotKeptAnnotation] != "")
	if admission.Spec.Labels[RobotHolderLabel] == holder && keptAsAsked {
		return
	}
	if admission.Spec.Labels == nil {
		admission.Spec.Labels = map[string]string{}
	}
	admission.Spec.Labels[RobotHolderLabel] = holder
	if kept {
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, RobotKeptAnnotation, "true")
	} else if holder == RobotHeldVendor {
		delete(admission.Annotations, RobotKeptAnnotation)
	}
	own := strings.FieldsFunc(admission.Annotations[machineLabelsAnnotation], func(r rune) bool { return r == ',' })
	if !slices.Contains(own, RobotHolderLabel) {
		own = append(own, RobotHolderLabel)
	}
	slices.Sort(own)
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, machineLabelsAnnotation, strings.Join(own, ","))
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
