package stations

import (
	"encoding/json"
)

const (
	// RobotPowerLabel is, on a robot's management Node, the power an
	// administrator wants it to have: off, powered or ready, and when that
	// was set (milliseconds). The agents carry it to the cluster's Node, where the robot's
	// model Addon converges on it.
	RobotPowerLabel = "rlark.io/robot-power"
	// RobotPowerSetAnnotation says beside it who set it last, and when.
	RobotPowerSetAnnotation = "rlark.io/robot-power-set"
)

func robotPowerIn(body []byte) (value string, named bool) { return robotLabelIn(body, RobotPowerLabel) }

// robotLabelIn reads one of a robot's labels (its desired power, its claim)
// out of a Node's patch or new object: its value (empty where the body takes
// the label away) and whether the body names the label at all.
func robotLabelIn(body []byte, label string) (value string, named bool) {
	var object struct {
		Metadata struct {
			Labels map[string]*string `json:"labels"`
		} `json:"metadata"`
	}
	_ = json.Unmarshal(body, &object)
	set, named := object.Metadata.Labels[label]
	if set != nil {
		value = *set
	}
	return value, named
}

const robotPowerRefused = "a robot's desired power (label " + RobotPowerLabel + ") is set with PUT /api/v1/rlinf.io/v1alpha1/robots/power"
