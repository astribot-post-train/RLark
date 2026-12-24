package controller

import (
	"maps"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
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
	return labels, stationv1alpha1.JoinOwnLabels(keys)
}

// classLabels are the class's labels with the machine's own over them.
func classLabels(class *stationv1alpha1.NodeClass, admission *stationv1alpha1.NodeAdmission) map[string]string {
	own := admission.OwnLabels()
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
