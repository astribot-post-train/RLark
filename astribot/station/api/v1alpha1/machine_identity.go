package v1alpha1

import (
	"cmp"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// LabelledIdentity is the type and model of a machine by its labels: a server says so by its machine type, a robot by
// its model or its category, and any other category is a server's. Labels that name no type are no identity.
func LabelledIdentity(labels map[string]string) (category MachineCategory, model string) {
	robotModel, nodeCategory, model := labels[RobotModelLabel], labels[rlarkv1alpha1.LabelNodeCategory], labels[MachineModelLabel]
	switch {
	case labels[MachineTypeLabel] == "server":
		return MachineCategoryServer, model
	case robotModel != "" || nodeCategory == "robot":
		return MachineCategoryRobot, cmp.Or(model, robotModel)
	case nodeCategory != "":
		return MachineCategoryServer, model
	}
	return "", ""
}
