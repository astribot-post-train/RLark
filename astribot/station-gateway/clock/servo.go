package clock

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"golang.org/x/sys/unix"
)

const (
	limitPPM         = 500.0
	preciseRoundTrip = 10 * time.Millisecond // a longer exchange queued on a busy link: its offset is off by up to half of it
)

// servo is a PI servo on the offset (hardware clock rate in ppm), with the gains of the Addon's clock container
// (s1u/clock/clock.py). They are low and critically damped: the clock is the grandmaster of the robot's PTP, and
// linuxptp's own gains (0.7 and 0.3) turn a millisecond of SNTP noise into a jump of its rate the robot reports as a fault.
type servo struct {
	Sum float64 `json:"sum"` // of the offsets, in seconds: the oscillator's learned rate
}

const servoFile = "clock-servo.json"

// readServo returns the servo as the directory keeps it, one that has learned nothing where it keeps none.
func readServo(directory string) *servo {
	s := &servo{}
	if data, err := os.ReadFile(filepath.Join(directory, servoFile)); err == nil {
		_ = json.Unmarshal(data, s)
	}
	return s
}

func (s *servo) keep(directory string) error {
	data, _ := json.Marshal(s)
	return nodefile.Replace(filepath.Join(directory, servoFile), bytes.NewReader(data), 0644)
}

// frequency is the rate for a measurement (offset: how far this clock leads), which it learns from. Of a queued
// exchange only the part of the offset beyond half its round trip is proven, and only that steers.
func (s *servo) frequency(offset, roundTrip time.Duration) float64 {
	if roundTrip > preciseRoundTrip {
		unproven := roundTrip / 2
		offset = max(offset-unproven, min(offset+unproven, 0)) // towards none, never past it
	}
	atLimit := math.Abs(s.rate(offset)) >= limitPPM
	if !atLimit { // no wind-up
		s.Sum += offset.Seconds()
	}
	return s.rate(offset)
}

// rate is the rate at an offset; at none, the learned one, which a clock keeps while it is not measured.
func (s *servo) rate(offset time.Duration) float64 {
	const proportionalGain = 0.05
	const integralGain = proportionalGain * proportionalGain / 4 // critically damped
	proportional, integral := proportionalGain/period.Seconds(), integralGain/period.Seconds()
	ppm := -(proportional*offset.Seconds() + integral*s.Sum) * 1e6
	return max(-limitPPM, min(limitPPM, ppm))
}

func setRate(device string, ppm float64) error {
	file, err := os.OpenFile(device, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	// A file descriptor's dynamic clock: ((~fd) << 3) | 3.
	_, err = unix.ClockAdjtime(int32(^int(file.Fd())<<3|3), &unix.Timex{Modes: unix.ADJ_FREQUENCY, Freq: int64(ppm * 65536)})
	return err
}
