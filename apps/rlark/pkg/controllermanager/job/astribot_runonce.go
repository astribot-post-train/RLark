package job

import (
	"fmt"
	"slices"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

// validateRunOnceTemplate checks a run-once Task (a Job carrier): a Ray cluster's Tasks do not end, and the others of
// a Job with a head are all workers of its cluster.
func validateRunOnceTemplate(job *rlarkv1alpha1.Job, template *rlarkv1alpha1.JobTaskTemplate, path string) error {
	if template.Workload.Carrier.Type != taskapi.CarrierTypeKubernetesJob {
		return nil
	}
	if findHeadTaskName(job) != "" {
		return fmt.Errorf("%s.workload.carrier %s requires a Job without a head", path, taskapi.CarrierTypeKubernetesJob)
	}
	if _, err := taskapi.DecodeKubernetesJobCompletions(template.Workload.Carrier.Parameters); err != nil {
		return fmt.Errorf("%s.workload.carrier.parameters: %w", path, err)
	}
	return nil
}

// runOnceInstances counts a run-once Task's instances. Parameters that do not decode never get past
// validateRunOnceTemplate.
func runOnceInstances(t rlarkv1alpha1.JobTaskTemplate) int32 {
	completions, _ := taskapi.DecodeKubernetesJobCompletions(t.Workload.Carrier.Parameters)
	return completions
}

// unfinished leaves out the Tasks that have succeeded: a Job whose other Tasks run is running.
func unfinished(phases []string) []string {
	return slices.DeleteFunc(slices.Clone(phases), func(phase string) bool { return phase == string(rlarkv1alpha1.TaskPhaseSucceeded) })
}
