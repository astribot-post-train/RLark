package v1alpha1

import (
	"encoding/json"
	"fmt"
	"time"
)

// RobotPowerRequest is one press of a robot's power, as it is written on the robot's management Node by whoever asks.
// +kubebuilder:object:generate=false
type RobotPowerRequest struct {
	// Label is RobotPowerLabel's value: the power wanted and the time of the press in milliseconds. A robot converges
	// anew on each new value, also of the power it was last wanted at.
	Label string
	// Record is RobotPowerSetAnnotation's value.
	Record string
}

// NewRobotPowerRequest asks for the power desired (off, powered or ready) in the name of by.
func NewRobotPowerRequest(desired, by string, at time.Time) RobotPowerRequest {
	record, _ := json.Marshal(map[string]string{"desired": desired, "by": by, "at": at.UTC().Format(time.RFC3339)})
	return RobotPowerRequest{Label: fmt.Sprintf("%s.%d", desired, at.UnixMilli()), Record: string(record)}
}
