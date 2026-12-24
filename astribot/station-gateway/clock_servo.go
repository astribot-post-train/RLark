package main

import (
	"math"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const (
	clockLimitPPM    = 500.0
	preciseRoundTrip = 10 * time.Millisecond // a longer exchange queued on a busy link: its offset is off by up to half of it
)

// clockServo is a PI servo on the offset (hardware clock rate in ppm), with the gains of the Addon's clock container
// (s1u/clock/clock.py). They are low and critically damped: the clock is the grandmaster of the robot's PTP, and
// linuxptp's own gains (0.7 and 0.3) turn a millisecond of SNTP noise into a jump of its rate the robot reports as a fault.
type clockServo struct {
	Sum float64 `json:"sum"` // of the offsets, in seconds: the oscillator's learned rate
}

// frequency is the rate for a measurement (offset: how far this clock leads), which it learns from. Of a queued
// exchange only the part of the offset beyond half its round trip is proven, and only that steers.
func (s *clockServo) frequency(offset, roundTrip time.Duration) float64 {
	if roundTrip > preciseRoundTrip {
		unproven := roundTrip / 2
		offset = max(offset-unproven, min(offset+unproven, 0)) // towards none, never past it
	}
	atLimit := math.Abs(s.rate(offset)) >= clockLimitPPM
	if !atLimit { // no wind-up
		s.Sum += offset.Seconds()
	}
	return s.rate(offset)
}

// rate is the rate at an offset; at none, the learned one, which a clock keeps while it is not measured.
func (s *clockServo) rate(offset time.Duration) float64 {
	const proportionalGain = 0.05
	const integralGain = proportionalGain * proportionalGain / 4 // critically damped
	proportional, integral := proportionalGain/clockPeriod.Seconds(), integralGain/clockPeriod.Seconds()
	ppm := -(proportional*offset.Seconds() + integral*s.Sum) * 1e6
	return max(-clockLimitPPM, min(clockLimitPPM, ppm))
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
