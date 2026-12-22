package controller

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"sync"
	"syscall"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	clockPeriod    = 30 * time.Second
	clockRefresh   = time.Minute // a measurement that changes nothing is written this often
	clockMisses    = 3           // periods without an answer before the clock is Unknown
	clockExchanges = 6
	clockLocalTrip = 10 * time.Millisecond // a node this near has its measurement within half of it
	ntpUnixEpoch   = 2208988800            // seconds from 1900 to 1970
)

// clockContestedReason starts with the code the console knows it by (Contested); Fleet shows it as it is.
const clockContestedReason = "Contested: more than one phc2sys sets the node's system clock, so its measured offset cannot be trusted; restart the whole robot to recover"

var errClockContested = errors.New(clockContestedReason)

// ClockSample is a clock against this machine's: how far it is ahead, and the round trip of the exchange it is from.
type ClockSample struct{ Offset, RoundTrip time.Duration }

// ClockReporter measures the clock of every enrolled node against this machine's, which keeps public time, and writes
// it to the node's record against the SiteNetwork's expectation. Every node's station-gateway serves its clock at its
// tunnel address (SNTP), whoever holds the node and whatever runs on it.
type ClockReporter struct {
	Reader  client.Reader
	Writer  client.Client
	Network types.NamespacedName
	Measure func(ctx context.Context, address string) (ClockSample, error)
	// Synced says whether this machine's own clock keeps public time.
	Synced func() bool
	Now    func() time.Time
	misses map[types.NamespacedName]int
}

func (r *ClockReporter) Start(ctx context.Context) error {
	ticker := time.NewTicker(clockPeriod)
	defer ticker.Stop()
	for {
		if err := r.report(ctx); err != nil {
			log.Printf("report the nodes' clocks: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (r *ClockReporter) report(ctx context.Context) error {
	network := &stationv1alpha1.SiteNetwork{}
	if err := r.Reader.Get(ctx, r.Network, network); err != nil {
		return fmt.Errorf("read SiteNetwork: %w", err)
	}
	enrollments := &stationv1alpha1.NetworkEnrollmentList{}
	if err := r.Reader.List(ctx, enrollments); err != nil {
		return fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	inTunnel := slices.DeleteFunc(enrollments.Items, func(enrollment stationv1alpha1.NetworkEnrollment) bool {
		return enrollment.Spec.Retired || enrollment.Status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled || enrollment.Status.TunnelAddress == ""
	})
	measurements := r.measure(ctx, inTunnel)
	var errs []error
	for i := range inTunnel {
		errs = append(errs, r.record(ctx, &inTunnel[i], measurements[i], network.Spec.Clock))
	}
	return errors.Join(errs...)
}

// clockMeasurement is one try to measure a node's clock.
type clockMeasurement struct {
	ClockSample
	failure error
}

// measure asks every node its time at once, unless this machine's own clock is nothing to measure by.
func (r *ClockReporter) measure(ctx context.Context, enrollments []stationv1alpha1.NetworkEnrollment) []clockMeasurement {
	measurements := make([]clockMeasurement, len(enrollments))
	if !r.Synced() {
		for i := range measurements {
			measurements[i].failure = errors.New("the management plane's own clock is not synchronised")
		}
		return measurements
	}
	var measuring sync.WaitGroup
	for i := range enrollments {
		measuring.Go(func() {
			measurements[i].ClockSample, measurements[i].failure = r.Measure(ctx, enrollments[i].Status.TunnelAddress)
		})
	}
	measuring.Wait()
	return measurements
}

// record writes what a measurement makes of a node's clock; a failure counts once it has come clockMisses times in a row.
func (r *ClockReporter) record(ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, measured clockMeasurement, expected stationv1alpha1.SiteNetworkClock) error {
	name := client.ObjectKeyFromObject(enrollment)
	if r.misses == nil {
		r.misses = map[types.NamespacedName]int{}
	}
	if measured.failure == nil {
		delete(r.misses, name)
	} else if r.misses[name]++; r.misses[name] < clockMisses {
		return nil
	}
	clock := clockOf(enrollment.Status.Clock, measured, expected, metav1.NewTime(r.Now().Truncate(time.Second)))
	if clock == nil {
		return nil
	}
	base := enrollment.DeepCopy()
	enrollment.Status.Clock = clock
	if err := r.Writer.Status().Patch(ctx, enrollment, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("write the clock of %s: %w", name, err)
	}
	return nil
}

// clockOf is what a measurement makes of a node's clock, nil when there is nothing new to write.
func clockOf(before *stationv1alpha1.NodeClock, measured clockMeasurement, expected stationv1alpha1.SiteNetworkClock, now metav1.Time) *stationv1alpha1.NodeClock {
	clock := answeredClock(measured.ClockSample, expected, now)
	if measured.failure != nil {
		clock = unknownClock(before, measured.failure)
	}
	if before == nil || before.State != clock.State {
		clock.Since = now
		return clock
	}
	clock.Since = before.Since
	if measured.failure != nil {
		// A node may go from one failure to another, as from no answer to Contested: its reason follows.
		if clock.Reason == before.Reason {
			return nil
		}
		return clock
	}
	if before.MeasuredAt != nil && now.Sub(before.MeasuredAt.Time) < clockRefresh {
		return nil
	}
	return clock
}

// answeredClock judges the clock of a node that answered.
func answeredClock(sample ClockSample, expected stationv1alpha1.SiteNetworkClock, now metav1.Time) *stationv1alpha1.NodeClock {
	most := expected.MaxOffsetMilliseconds
	if sample.RoundTrip <= clockLocalTrip {
		most = expected.LocalMaxOffsetMilliseconds
	}
	clock := &stationv1alpha1.NodeClock{State: stationv1alpha1.NodeClockAligned, OffsetMicroseconds: sample.Offset.Microseconds(),
		RoundTripMicroseconds: sample.RoundTrip.Microseconds(), MaxOffsetMilliseconds: most, MeasuredAt: &now}
	// An SNTP offset is known only to within half its round trip: a node whose own upload queues its link for a second
	// reads hundreds of ms off on a clock that is fine, so it is Off only when past the limit by more than that.
	if sample.Offset.Abs()-sample.RoundTrip/2 > time.Duration(most)*time.Millisecond {
		clock.State = stationv1alpha1.NodeClockOff
	}
	return clock
}

// unknownClock keeps the last measurement of a node that did not answer, beside why.
func unknownClock(before *stationv1alpha1.NodeClock, failure error) *stationv1alpha1.NodeClock {
	clock := &stationv1alpha1.NodeClock{}
	if before != nil {
		clock = before.DeepCopy()
	}
	reason := failure.Error()
	clock.State, clock.Reason = stationv1alpha1.NodeClockUnknown, reason[:min(len(reason), 256)] // the field's limit
	return clock
}

// ClockSynced says whether the kernel holds this machine's clock synchronised.
func ClockSynced() bool {
	var timex syscall.Timex
	state, err := syscall.Adjtimex(&timex)
	return err == nil && state != 5 /* TIME_ERROR */ && timex.Status&0x0040 /* STA_UNSYNC */ == 0
}

// MeasureSNTP is the clock served at address (udp/123), from the exchange with the shortest round trip.
func MeasureSNTP(ctx context.Context, address string) (ClockSample, error) {
	return measureSNTP(ctx, net.JoinHostPort(address, "123"))
}

func measureSNTP(ctx context.Context, address string) (ClockSample, error) {
	connection, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "udp", address)
	if err != nil {
		return ClockSample{}, fmt.Errorf("ask %s its time: %w", address, err)
	}
	defer func() { _ = connection.Close() }()
	best, answered := ClockSample{}, false
	for range clockExchanges {
		sample, err := exchangeSNTP(connection)
		if errors.Is(err, errClockContested) {
			return ClockSample{}, err
		}
		if err == nil && (!answered || sample.RoundTrip < best.RoundTrip) {
			best, answered = sample, true
		}
	}
	if !answered {
		return ClockSample{}, fmt.Errorf("no answer from the time service at %s", address)
	}
	return best, nil
}

// exchangeSNTP asks once and waits a second for the answer.
func exchangeSNTP(connection net.Conn) (ClockSample, error) {
	request := make([]byte, 48)
	request[0] = 0x23 // version 4, client
	sent := time.Now()
	binary.BigEndian.PutUint64(request[40:], uint64(sent.UnixNano()))
	if _, err := connection.Write(request); err != nil {
		return ClockSample{}, err
	}
	_ = connection.SetReadDeadline(sent.Add(time.Second))
	reply := make([]byte, 64)
	for answered := false; !answered; {
		n, err := connection.Read(reply)
		if err != nil {
			return ClockSample{}, err
		}
		answered = n >= 48 && string(reply[24:32]) == string(request[40:]) // or it is a late answer to an earlier exchange
	}
	received := time.Now()
	if reply[0]>>6 == 3 { // leap indicator 3: the node's station-gateway says more than one phc2sys sets its clock
		return ClockSample{}, errClockContested
	}
	there, back := ntpInstant(reply[32:40]), ntpInstant(reply[40:48])
	return ClockSample{Offset: (there.Sub(sent) + back.Sub(received)) / 2, RoundTrip: received.Sub(sent) - back.Sub(there)}, nil
}

func ntpInstant(field []byte) time.Time {
	seconds, fraction := binary.BigEndian.Uint32(field), binary.BigEndian.Uint32(field[4:])
	return time.Unix(int64(seconds)-ntpUnixEpoch, int64(uint64(fraction)*1e9>>32))
}
