package v1alpha1

import (
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OwnLabels are the keys of the labels the machine has values of its own for:
// its number, a body that is not the usual one.
func (admission *NodeAdmission) OwnLabels() []string {
	return strings.FieldsFunc(admission.Annotations[MachineOwnLabelsAnnotation], func(r rune) bool { return r == ',' })
}

// SetOwnLabel gives the machine a value of its own for a label, which its class leaves alone.
func (admission *NodeAdmission) SetOwnLabel(key, value string) {
	if admission.Spec.Labels == nil {
		admission.Spec.Labels = map[string]string{}
	}
	admission.Spec.Labels[key] = value
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, MachineOwnLabelsAnnotation, JoinOwnLabels(append(admission.OwnLabels(), key)))
}

// JoinOwnLabels writes the keys as OwnLabels reads them.
func JoinOwnLabels(keys []string) string {
	slices.Sort(keys)
	return strings.Join(slices.Compact(keys), ",")
}
