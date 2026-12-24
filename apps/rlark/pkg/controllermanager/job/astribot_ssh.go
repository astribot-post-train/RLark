package job

import (
	"cmp"
	"encoding/json"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

// setDeclaredSSHEnvironment gives the Job's key to the Task's own SSH environment, when its template declares one,
// keeping the port it names (2222 when it names none that can be read). Tasks whose pods share a node's network (a
// robot's device layer and its station) cannot all listen on the same port, so their template says which. Of several
// declared SSH environments the last one is replaced.
func setDeclaredSSHEnvironment(spec *rlarkv1alpha1.TaskSpec, publicKey string) bool {
	port := int32(2222)
	index := -1
	for i, environment := range spec.Environments {
		if environment.Type == taskapi.EnvironmentTypeSSH && environment.Version == taskapi.EnvironmentVersionSSHV1 {
			index = i
			port = cmp.Or(declaredSSHPort(environment), port)
		}
	}
	if index < 0 {
		return false
	}
	parameters, _ := json.Marshal(taskapi.SSHEnvironmentParametersV1{AuthorizedKeys: []string{publicKey}, Port: port})
	spec.Environments[index].Parameters.Raw = parameters
	return true
}

// declaredSSHPort is the port an SSH environment names, 0 when it names none or not a port.
func declaredSSHPort(environment rlarkv1alpha1.TaskEnvironment) int32 {
	var declared taskapi.SSHEnvironmentParametersV1
	err := json.Unmarshal(environment.Parameters.Raw, &declared)
	if err != nil || declared.Port < 1 || declared.Port > 65535 {
		return 0
	}
	return declared.Port
}
