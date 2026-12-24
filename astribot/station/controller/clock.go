package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	clockPeriod    = 30 * time.Second
	clockRefresh   = time.Minute // a measurement that changes nothing is written this often
	clockMisses    = 3           // periods without an answer before the clock is Unknown
	clockExchanges = 6
	clockLocalTrip = 10 * time.Millisecond // a node this near has its measurement within half of it
)

// errClockContested is the reason of a contested clock; Fleet shows it as it is.
var errClockContested = errors.New("Contested: more than one phc2sys sets the node's system clock, " +
	"so its measured offset cannot be trusted; restart the whole robot to recover")

// ClockReporter measures the clock of every enrolled node against this machine's, which keeps public time, and writes
// it to the node's record against the SiteNetwork's expectation. Every node's station-gateway serves its clock at its
// tunnel address (SNTP), whoever holds the node and whatever runs on it.
type ClockReporter struct {
	Reader  client.Reader
	Writer  client.Client
	Network types.NamespacedName
	Measure func(ctx context.Context, address string) (sntp.Sample, error)
	// Synced says whether this machine's own clock keeps public time.
	Synced func() bool
	Now    func() time.Time
	misses map[types.NamespacedName]int
}

func (r *ClockReporter) Start(ctx context.Context) error {
	log := ctrl.Log.WithName("clocks")
	wait.NonSlidingUntilWithContext(ctx, func(ctx context.Context) {
		if err := r.report(ctx); err != nil {
			log.Error(err, "report the nodes' clocks")
		}
	}, clockPeriod)
	return nil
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
		enrolled := !enrollment.Spec.Retired && enrollment.Status.Phase == stationv1alpha1.NetworkEnrollmentEnrolled
		return !enrolled || enrollment.Status.TunnelAddress == ""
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
	sntp.Sample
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
			measurements[i].Sample, measurements[i].failure = r.Measure(ctx, enrollments[i].Status.TunnelAddress)
		})
	}
	measuring.Wait()
	return measurements
}

// record writes what a measurement makes of a node's clock; a failure counts once it has come clockMisses times in a row.
func (r *ClockReporter) record(
	ctx context.Context, enrollment *stationv1alpha1.NetworkEnrollment, measured clockMeasurement, expected stationv1alpha1.SiteNetworkClock,
) error {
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
func clockOf(
	before *stationv1alpha1.NodeClock, measured clockMeasurement, expected stationv1alpha1.SiteNetworkClock, now metav1.Time,
) *stationv1alpha1.NodeClock {
	clock := answeredClock(measured.Sample, expected, now)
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
		if clock.Reason == before.Reason && clock.Contested == before.Contested {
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
func answeredClock(sample sntp.Sample, expected stationv1alpha1.SiteNetworkClock, now metav1.Time) *stationv1alpha1.NodeClock {
	most := expected.MaxOffsetMilliseconds
	if sample.RoundTrip <= clockLocalTrip {
		most = expected.LocalMaxOffsetMilliseconds
	}
	clock := &stationv1alpha1.NodeClock{
		State:                 stationv1alpha1.NodeClockAligned,
		OffsetMicroseconds:    sample.Offset.Microseconds(),
		RoundTripMicroseconds: sample.RoundTrip.Microseconds(),
		MaxOffsetMilliseconds: most,
		MeasuredAt:            &now,
	}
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
	clock.Contested = errors.Is(failure, errClockContested)
	return clock
}

// MeasureSNTP is the clock served at address (udp/123), from the exchange with the shortest round trip.
func MeasureSNTP(ctx context.Context, address string) (sntp.Sample, error) {
	return measureSNTP(ctx, net.JoinHostPort(address, "123"))
}

func measureSNTP(ctx context.Context, address string) (sntp.Sample, error) {
	sample, err := sntp.Measure(ctx, address, clockExchanges)
	if err == nil && sample.Unsynchronised { // the node's station-gateway says more than one phc2sys sets its clock
		return sntp.Sample{}, errClockContested
	}
	return sample, err
}
