package pathhealth

import (
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/stretchr/testify/require"
)

func TestNetworkProbeLatestFailureOverridesHealthyLatencyState(t *testing.T) {
	now := time.Now().UTC()
	source := observability.NodeRef{UID: "source"}
	destination := observability.NodeRef{UID: "destination"}
	rows := make([]db.NetworkWindow, 0, 5)
	for i := range 5 {
		end := now.Add(-time.Duration(5-i) * time.Second)
		probe := observability.ProbeWindow{Outcomes: []observability.ProbeOutcome{observability.ProbeSucceeded}, RTTMicroseconds: []int64{1000}, ConnectMicroseconds: []int64{500}}
		if i == 4 {
			probe.Outcomes = []observability.ProbeOutcome{observability.ProbeRouteMismatch}
		}
		rows = append(rows, db.NetworkWindow{SourceUID: source.UID, DestinationUID: destination.UID, ReceivedAt: end, WindowEnd: end,
			Window: observability.Window{Destination: destination, Transport: observability.DirectTCP, RouteID: "route", Start: end.Add(-time.Second), End: end, Probe: &probe}})
	}
	sample, health := probeSample(rows, now, time.Minute)
	require.Equal(t, "unsupported", health.ProbeState)
	require.Equal(t, string(observability.ProbeRouteMismatch), *health.Reason)
	require.Equal(t, 0, sample.Success, "the latest anomalous outcome suppresses latency and success summaries")
}

func TestNetworkProbeExcludesUnconfirmedSidecarFromSLACount(t *testing.T) {
	now := time.Now().UTC()
	source := observability.NodeRef{UID: "source"}
	destination := observability.NodeRef{UID: "destination"}
	end := now.Add(-time.Second)
	probe := observability.ProbeWindow{
		Outcomes: []observability.ProbeOutcome{
			observability.ProbeSucceeded, observability.ProbeSucceeded, observability.ProbeSucceeded,
			observability.ProbeSucceeded, observability.ProbeSucceeded, observability.ProbeUnconfirmed,
		},
		RTTMicroseconds:     []int64{1000, 1000, 1000, 1000, 1000},
		ConnectMicroseconds: []int64{100, 100, 100, 100, 100},
	}
	rows := []db.NetworkWindow{{SourceUID: source.UID, DestinationUID: destination.UID, WindowEnd: end, ReceivedAt: end,
		Window: observability.Window{Destination: destination, Transport: observability.DirectTCP, RouteID: "route", Start: end.Add(-time.Second), End: end, Probe: &probe}}}
	sample, _ := probeSample(rows, now, time.Minute)
	require.Equal(t, 5, sample.Settled)
	require.Equal(t, 5, sample.Success)
	require.Zero(t, sample.Timeout)
	require.Zero(t, sample.Disconnected)
}

func TestNetworkProbeReportsUnavailableEchoWorkloadAsUnknown(t *testing.T) {
	now := time.Now().UTC()
	destination := observability.NodeRef{UID: "destination"}
	end := now.Add(-time.Second)
	probe := observability.ProbeWindow{
		Outcomes: []observability.ProbeOutcome{
			observability.ProbeSucceeded, observability.ProbeSucceeded, observability.ProbeTargetUnavailable,
		},
		RTTMicroseconds:     []int64{1000, 1000},
		ConnectMicroseconds: []int64{100, 100},
	}
	rows := []db.NetworkWindow{{SourceUID: "source", DestinationUID: destination.UID, WindowEnd: end, ReceivedAt: end,
		Window: observability.Window{Destination: destination, Transport: observability.DirectTCP, RouteID: "route", Start: end.Add(-time.Second), End: end, Probe: &probe}}}
	sample, health := probeSample(rows, now, time.Minute)
	require.Equal(t, "unknown", health.ProbeState, "a stopped echo workload is not a network outage")
	require.Equal(t, string(observability.ProbeTargetUnavailable), *health.Reason)
	require.Equal(t, 2, sample.Settled)
	require.Zero(t, sample.Disconnected)
}

func TestZeroBusinessSampleRemainsPresent(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	end := start.Add(10 * time.Second)
	row := db.NetworkWindow{Window: observability.Window{
		Start: start, End: end, Business: &observability.BusinessWindow{},
	}}
	if sample := business(row, end); sample == nil || sample.UpBPS != 0 || sample.DownBPS != 0 {
		t.Fatalf("zero traffic was not represented as a present sample: %#v", sample)
	}
	row.Window.Business = nil
	if sample := business(row, end); sample != nil {
		t.Fatalf("missing business observation was represented as zero: %#v", sample)
	}
}
