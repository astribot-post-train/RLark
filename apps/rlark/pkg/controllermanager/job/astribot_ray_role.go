package job

import (
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

// clearRoleWithoutHead and dropRoleWithoutHead take the worker role the official code gives every Task that is not
// the head off again in a Job without a head: its Tasks form no Ray cluster and only run their own scripts.
func clearRoleWithoutHead(parameters *taskapi.RayExecutionParametersV1) {
	if parameters.Role == taskapi.RayRoleWorker && parameters.HeadTaskName == "" {
		parameters.Role = ""
	}
}

func dropRoleWithoutHead(annotations map[string]string) {
	if annotations[rlarkv1alpha1.RayRoleAnnotation] == rlarkv1alpha1.RayRoleWorker && annotations[rlarkv1alpha1.RayHeadTaskNameAnnotation] == "" {
		delete(annotations, rlarkv1alpha1.RayRoleAnnotation)
	}
}
