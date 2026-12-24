package controller

import (
	"maps"
	"slices"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// admissionLabels are a new node's labels: its class's, those it was admitted
// with, and its class's numbered ones; own is their MachineOwnLabelsAnnotation.
func admissionLabels(
	class *stationv1alpha1.NodeClass, admitted map[string]string, number nodeNumber,
) (labels map[string]string, own string) {
	labels, keys := map[string]string{}, slices.Collect(maps.Keys(admitted))
	maps.Copy(labels, class.Spec.Labels)
	maps.Copy(labels, admitted)
	for key, value := range class.Spec.Naming.Labels {
		labels[key] = number.format(value, "-")
		keys = append(keys, key)
	}
	return labels, joinOwnLabels(keys)
}

// ownLabels are the keys of the labels the machine has values of its own for:
// its number, a body that is not the usual one.
func ownLabels(admission *stationv1alpha1.NodeAdmission) []string {
	return strings.FieldsFunc(admission.Annotations[stationv1alpha1.MachineOwnLabelsAnnotation], func(r rune) bool { return r == ',' })
}

// setOwnLabel gives the machine a value of its own for a label, which its class leaves alone.
func setOwnLabel(admission *stationv1alpha1.NodeAdmission, key, value string) {
	if admission.Spec.Labels == nil {
		admission.Spec.Labels = map[string]string{}
	}
	admission.Spec.Labels[key] = value
	own := joinOwnLabels(append(ownLabels(admission), key))
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, stationv1alpha1.MachineOwnLabelsAnnotation, own)
}

// joinOwnLabels writes the keys as ownLabels reads them.
func joinOwnLabels(keys []string) string {
	slices.Sort(keys)
	return strings.Join(slices.Compact(keys), ",")
}

// classLabels are the class's labels with the machine's own over them.
func classLabels(class *stationv1alpha1.NodeClass, admission *stationv1alpha1.NodeAdmission) map[string]string {
	own := ownLabels(admission)
	labels := map[string]string{}
	for key, value := range admission.Spec.Labels {
		if slices.Contains(own, key) {
			labels[key] = value
		}
	}
	for key, value := range class.Spec.Labels {
		if !slices.Contains(own, key) {
			labels[key] = value
		}
	}
	return labels
}
