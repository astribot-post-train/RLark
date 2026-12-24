package v1alpha1

import "cmp"

// Identity is what kind of machine the class is of, and of which model. A class that declares no spec.model is of its
// rlark.io/robot-model label; one that declares no spec.kind is a robot's when it has a model or its
// rlark.io/node-category label says so.
func (class *NodeClass) Identity() (kind MachineCategory, model string) {
	kind, model = class.Spec.Kind, cmp.Or(class.Spec.Model, class.Spec.Labels["rlark.io/robot-model"])
	if kind == "" && (model != "" || class.Spec.Labels["rlark.io/node-category"] == "robot") {
		kind = MachineCategoryRobot
	}
	return kind, model
}
