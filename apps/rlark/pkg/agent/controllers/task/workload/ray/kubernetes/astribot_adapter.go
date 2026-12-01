package kubernetes

import (
	"encoding/json"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/fault"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// daemonSetRollout decodes a per-node Task's DaemonSet carrier parameters, its rollout policy; the other carriers
// have none.
func daemonSetRollout(kind string, carrier coordination.VersionedConfiguration) (rlarkv1alpha1.RolloutPolicy, error) {
	if kind != CarrierDaemonSet {
		return rlarkv1alpha1.RolloutPolicy{}, nil
	}
	decoded, err := taskapi.DecodeKubernetesDaemonSetCarrierParameters(apiextensionsv1.JSON{Raw: carrier.Parameters})
	if err != nil {
		return rlarkv1alpha1.RolloutPolicy{}, fault.Wrap(fault.InvalidArgument, "decode DaemonSet Kubernetes carrier parameters", err)
	}
	return decoded.RolloutPolicy, nil
}

// launcherArgs: a Task without a Ray role (its Job has no head) still runs through the launcher, which then runs
// only its prepare and run scripts.
func launcherArgs(role string) []string {
	if role == "" {
		return []string{"ray-launcher"}
	}
	return []string{"ray-launcher", "--role=" + role}
}

// observeDaemonSet projects a per-node Task's DaemonSet. A failing instance holds the Task in Pending but does not
// fail it as it would a replicated carrier.
func observeDaemonSet(manifest []byte, instances agentruntime.InstanceSnapshot) (rlarkv1alpha1.TaskPhase, string, error) {
	var object appsv1.DaemonSet
	if err := json.Unmarshal(manifest, &object); err != nil {
		return "", "", err
	}
	phase, message := DaemonSetStatusPhase(&object, instances)
	return phase, message, nil
}

func carrierGroup(kind string) string {
	if kind == CarrierJob {
		return batchv1.GroupName
	}
	return appsv1.GroupName
}

func decodeJobCarrier(parameters apiextensionsv1.JSON) (string, *int32, error) {
	completions, err := taskapi.DecodeKubernetesJobCompletions(parameters)
	if err != nil {
		return "", nil, fault.Wrap(fault.InvalidArgument, "decode Job Kubernetes carrier parameters", err)
	}
	return CarrierJob, &completions, nil
}

// runScriptsOnce makes a run-once Task's prepare and run scripts one script: the launcher ignores the status prepare
// ends with, and a run-once Task ends with its script's status, whichever of the two it has.
func runScriptsOnce(kind string, ray *taskapi.RayExecutionParametersV1) {
	if kind != CarrierJob || ray.Prepare == nil {
		return
	}
	script := ray.Prepare.Inline
	if ray.Run != nil {
		script += "\n" + ray.Run.Inline
	}
	ray.Prepare, ray.Run = nil, &taskapi.InlineScript{Inline: script}
}

// observeJob projects a run-once Task's Job.
func observeJob(object agentruntime.Object, instances agentruntime.InstanceSnapshot) (rlarkv1alpha1.TaskPhase, string, error) {
	var job batchv1.Job
	if err := json.Unmarshal(object.Manifest.Object, &job); err != nil {
		return "", "", err
	}
	phase, message := JobStatusPhase(&job, object.Conditions, instances)
	return phase, message, nil
}
