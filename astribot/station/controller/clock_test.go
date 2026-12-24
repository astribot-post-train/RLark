package controller

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestANodesClockIsMeasuredAgainstTheExpectation(t *testing.T) {
	ctx, scheme := context.Background(), runtime.NewScheme()
	_ = stationv1alpha1.AddToScheme(scheme)
	node := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: "robots", Name: "s1u-114"},
		Status: stationv1alpha1.NetworkEnrollmentStatus{Phase: stationv1alpha1.NetworkEnrollmentEnrolled, TunnelAddress: "10.254.240.11"}}
	network := &stationv1alpha1.SiteNetwork{ObjectMeta: metav1.ObjectMeta{Namespace: "station-system", Name: "default"}, Spec: stationv1alpha1.SiteNetworkSpec{Clock: stationv1alpha1.SiteNetworkClock{LocalMaxOffsetMilliseconds: 5, MaxOffsetMilliseconds: 50}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(node).WithObjects(node, network).Build()
	now := time.Unix(1796110000, 0)
	offset, trip, failure, synced := 72*time.Second, time.Millisecond, error(nil), true
	r := &ClockReporter{Reader: c, Writer: asStationController(t, c), Network: types.NamespacedName{Namespace: "station-system", Name: "default"}, Synced: func() bool { return synced }, Now: func() time.Time { return now },
		Measure: func(context.Context, string) (sntp.Sample, error) {
			return sntp.Sample{Offset: offset, RoundTrip: trip}, failure
		}}
	pass := func() stationv1alpha1.NodeClock {
		t.Helper()
		if err := r.report(ctx); err != nil {
			t.Fatal(err)
		}
		got := &stationv1alpha1.NetworkEnrollment{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "robots", Name: "s1u-114"}, got); err != nil {
			t.Fatal(err)
		}
		return *got.Status.Clock
	}
	if clock := pass(); clock.State != stationv1alpha1.NodeClockOff || clock.OffsetMicroseconds != 72e6 || clock.RoundTripMicroseconds != 1000 {
		t.Fatalf("a clock 72 s ahead: %+v", clock)
	}
	started := pass().Since
	now = now.Add(2 * time.Minute)
	if clock := pass(); !clock.Since.Equal(&started) || !clock.MeasuredAt.Time.Equal(now) {
		t.Fatalf("a clock still off: %+v", clock)
	}
	offset, now = -40*time.Millisecond, now.Add(2*time.Minute)
	if clock := pass(); clock.State != stationv1alpha1.NodeClockOff || clock.MaxOffsetMilliseconds != 5 {
		t.Fatalf("a node beside it, 40 ms off: %+v", clock)
	}
	trip, now = 80*time.Millisecond, now.Add(time.Second)
	if clock := pass(); clock.State != stationv1alpha1.NodeClockAligned || clock.MaxOffsetMilliseconds != 50 || !clock.Since.Time.Equal(now) {
		t.Fatalf("a node far away, 40 ms off: %+v", clock)
	}
	offset, trip, now = -243*time.Millisecond, 896*time.Millisecond, now.Add(time.Second)
	if clock := pass(); clock.State != stationv1alpha1.NodeClockAligned {
		t.Fatalf("a node whose upload queues its link, 243 ms off within a 896 ms round trip: %+v", clock)
	}
	offset = -700 * time.Millisecond
	if clock := pass(); clock.State != stationv1alpha1.NodeClockOff {
		t.Fatalf("700 ms off within a 896 ms round trip: %+v", clock)
	}
	offset, trip, now = -40*time.Millisecond, 80*time.Millisecond, now.Add(2*time.Minute)
	if clock := pass(); clock.State != stationv1alpha1.NodeClockAligned {
		t.Fatalf("a node far away, 40 ms off again: %+v", clock)
	}
	// One lost answer says nothing; three in a row do, and the last measurement stays.
	failure = errors.New("no answer")
	for range clockMisses - 1 {
		if clock := pass(); clock.State != stationv1alpha1.NodeClockAligned {
			t.Fatalf("a lost answer: %+v", clock)
		}
	}
	if clock := pass(); clock.State != stationv1alpha1.NodeClockUnknown || clock.Reason != "no answer" || clock.OffsetMicroseconds != -40000 {
		t.Fatalf("a node that does not answer: %+v", clock)
	}
	silent := pass().Since
	failure, now = errClockContested, now.Add(time.Minute)
	if clock := pass(); clock.Reason != errClockContested.Error() || !clock.Contested || !clock.Since.Equal(&silent) {
		t.Fatalf("a node that answers with a contested clock: %+v", clock)
	}
	failure = nil
	if clock := pass(); clock.State != stationv1alpha1.NodeClockAligned || clock.Reason != "" || clock.Contested {
		t.Fatalf("a node that answers again: %+v", clock)
	}
	synced = false
	for range clockMisses {
		pass()
	}
	if clock := pass(); clock.State != stationv1alpha1.NodeClockUnknown {
		t.Fatalf("against a clock that has lost public time: %+v", clock)
	}
}

func TestAClockIsReadOverSNTP(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	var contested atomic.Bool
	go func() {
		buffer := make([]byte, 64)
		for {
			_, from, err := server.ReadFrom(buffer)
			if err != nil {
				return
			}
			at := time.Now().Add(1500 * time.Millisecond)
			reply := make([]byte, 48)
			copy(reply[24:32], buffer[40:48])
			if contested.Load() {
				reply[0] = 3 << 6
			}
			for _, field := range [][]byte{reply[32:40], reply[40:48]} {
				binary.BigEndian.PutUint64(field, sntp.Timestamp(at))
			}
			_, _ = server.WriteTo(reply, from)
		}
	}()
	sample, err := measureSNTP(context.Background(), server.LocalAddr().String())
	if err != nil || (sample.Offset-1500*time.Millisecond).Abs() > 20*time.Millisecond || sample.RoundTrip > 100*time.Millisecond {
		t.Fatalf("%v %v", sample, err)
	}
	contested.Store(true)
	if _, err := measureSNTP(context.Background(), server.LocalAddr().String()); !errors.Is(err, errClockContested) {
		t.Fatalf("a contested clock is no measurement: %v", err)
	}
}
