package stations

import (
	"cmp"
	"encoding/json"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// RestartRequestLabel is, on a robot's management Node, the id of the last whole-machine restart asked for. The robot's
// node tuner takes each new id up once, under its own safety checks, and records on the Node how far it is.
const RestartRequestLabel = "rlark.io/restart-request"

// RestartRequestPatch asks for a restart by id, unless the Node has changed since the version that was checked.
func RestartRequestPatch(id, version string) map[string]any {
	return map[string]any{"metadata": map[string]any{
		"labels": map[string]string{RestartRequestLabel: id}, "resourceVersion": version,
	}}
}

// RestartPhase is how far the node tuner says it is with a request (submitted, waiting, acting, done or failed) and why.
func RestartPhase(node *rlarkv1alpha1.Node, request string) (phase, why string) {
	var record struct{ Profile, Said, Done, Failed string }
	_ = json.Unmarshal([]byte(node.Annotations["rlark.io/restart-request-state"]), &record)
	if record.Profile == request {
		switch {
		case record.Done != "":
			return "done", "booted " + record.Done
		case record.Failed != "":
			return "failed", record.Failed
		}
	}
	var maintenance struct{ Of, State, Why string }
	_ = json.Unmarshal([]byte(node.Annotations["rlark.io/maintenance"]), &maintenance)
	if maintenance.Of != "request "+request { // it is of other work
		maintenance.State, maintenance.Why = "", ""
	}
	switch {
	case record.Profile == request, maintenance.State == "lowering", maintenance.State == "acting":
		return "acting", cmp.Or(maintenance.Why, record.Said)
	case maintenance.State == "waiting", maintenance.State == "queued":
		return "waiting", maintenance.Why
	}
	return "submitted", ""
}

// OutstandingRestart is the request of the Node's label while it is neither done nor failed; "" when none is.
func OutstandingRestart(node *rlarkv1alpha1.Node) (request, phase, why string) {
	request = node.Labels[RestartRequestLabel]
	phase, why = RestartPhase(node, request)
	if request == "" || phase == "done" || phase == "failed" {
		return "", "", ""
	}
	return request, phase, why
}
