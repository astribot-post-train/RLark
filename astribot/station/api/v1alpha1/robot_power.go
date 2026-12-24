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
	record, _ := json.Marshal(RobotPowerRecord{At: at.UTC().Format(time.RFC3339), By: by, Desired: desired})
	return RobotPowerRequest{Label: fmt.Sprintf("%s.%d", desired, at.UnixMilli()), Record: string(record)}
}

// RobotPowerRecord is what RobotPowerSetAnnotation says of the last press.
// +kubebuilder:object:generate=false
type RobotPowerRecord struct {
	At      string `json:"at"`
	By      string `json:"by"`
	Desired string `json:"desired"`
}

// ParseRobotPowerRecord reads a RobotPowerSetAnnotation; one that is missing or not a record is of nobody.
func ParseRobotPowerRecord(annotation string) RobotPowerRecord {
	var record RobotPowerRecord
	_ = json.Unmarshal([]byte(annotation), &record)
	return record
}
