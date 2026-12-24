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

// IsRobotPower says whether a robot can be asked to have the power desired.
func IsRobotPower(desired string) bool {
	return desired == "off" || desired == "powered" || desired == "ready"
}

// NewRobotPowerRequest asks for the power desired (off, powered or ready) in the name of by.
func NewRobotPowerRequest(desired, by string, at time.Time) RobotPowerRequest {
	return RobotPowerRequest{Label: fmt.Sprintf("%s.%d", desired, at.UnixMilli()), Record: NewRobotDesiredRecord(desired, by, at)}
}

// RobotDesiredRecord is what the annotation beside a desired state of a robot (its power, its pose, its call) says of
// who set it last.
// +kubebuilder:object:generate=false
type RobotDesiredRecord struct {
	At      string `json:"at"`
	By      string `json:"by"`
	Desired string `json:"desired"`
}

// NewRobotDesiredRecord is the annotation of a state set to desired in the name of by.
func NewRobotDesiredRecord(desired, by string, at time.Time) string {
	record, _ := json.Marshal(RobotDesiredRecord{At: at.UTC().Format(time.RFC3339), By: by, Desired: desired})
	return string(record)
}

// ParseRobotDesiredRecord reads such an annotation; one that is missing or not a record is of nobody.
func ParseRobotDesiredRecord(annotation string) RobotDesiredRecord {
	var record RobotDesiredRecord
	_ = json.Unmarshal([]byte(annotation), &record)
	return record
}
