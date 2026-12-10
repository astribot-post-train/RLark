package gateway

import (
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/stretchr/testify/require"
)

func TestNetworkProbeKeepsLegacySuccessesAndExcludesLegacyMixedLatency(t *testing.T) {
	now := time.Now().UTC()
	source := observability.NodeRef{UID: "source"}
	destination := observability.NodeRef{UID: "destination"}
	row := func(seq int64, probe observability.ProbeWindow) db.NetworkWindow {
		end := now.Add(-time.Duration(10-seq) * time.Second)
		return db.NetworkWindow{SourceUID: source.UID, DestinationUID: destination.UID, ReceivedAt: end, WindowEnd: end,
			Window: observability.Window{Sequence: seq, Destination: destination, Transport: observability.DirectTCP, RouteID: "route", Start: end.Add(-time.Second), End: end, Probe: &probe}}
	}
	rows := []db.NetworkWindow{
		row(1, observability.ProbeWindow{RTTMicroseconds: []int64{999999}, TimeoutCount: 1}), // legacy fields have no connect sample
		row(2, observability.ProbeWindow{Outcomes: []observability.ProbeOutcome{observability.ProbeSucceeded, observability.ProbeSucceeded, observability.ProbeSucceeded, observability.ProbeSucceeded, observability.ProbeSucceeded}, RTTMicroseconds: []int64{1000, 2000, 3000, 4000, 5000}, ConnectMicroseconds: []int64{10000, 20000, 30000, 40000, 50000}}),
		row(3, observability.ProbeWindow{Outcomes: []observability.ProbeOutcome{observability.ProbeDisconnected}}),
	}
	sample, state, reason := networkProbe(rows, now, time.Minute)
	require.Equal(t, "unreachable", state)
	require.NotNil(t, reason)
	require.Equal(t, string(observability.ProbeDisconnected), *reason)
	require.Equal(t, 6, sample.Success, "legacy successful samples remain in the displayed count")
	require.Equal(t, 1, sample.Timeout)
	require.Equal(t, 1, sample.Disconnected)
	require.Equal(t, 8, sample.Settled, "disconnects contribute to the settled denominator")
	require.NotNil(t, sample.P95)
	require.InDelta(t, 5.0, *sample.P95, 0.001, "legacy RTT samples are excluded because they mix setup and exchange")
	require.NotNil(t, sample.ConnectP95)
	require.InDelta(t, 50.0, *sample.ConnectP95, 0.001)
}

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
	sample, state, reason := networkProbe(rows, now, time.Minute)
	require.Equal(t, "unsupported", state)
	require.Equal(t, string(observability.ProbeRouteMismatch), *reason)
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
	sample, _, _ := networkProbe(rows, now, time.Minute)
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
	sample, state, reason := networkProbe(rows, now, time.Minute)
	require.Equal(t, "unknown", state, "a stopped echo workload is not a network outage")
	require.Equal(t, string(observability.ProbeTargetUnavailable), *reason)
	require.Equal(t, 2, sample.Settled)
	require.Zero(t, sample.Disconnected)
}
