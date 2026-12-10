package observability

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBusinessCollectorSeparatesRoutesAndContinuesIdleWindows(t *testing.T) {
	source := NodeRef{ClusterID: "cluster-a", Name: "source", UID: "source-uid"}
	directTarget := NodeRef{ClusterID: "cluster-a", Name: "node", UID: "direct-uid"}
	relayTarget := NodeRef{ClusterID: "cluster-b", Name: "node", UID: "relay-uid"}
	direct := Route{Namespace: "agents-a", Node: "node", Transport: DirectTCP, ID: "direct"}
	relay := Route{Namespace: "agents-b", Node: "node", Transport: SSHRelay, ID: SSHRouteID("relay.example:22")}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	collector := NewBusinessCollector(source, map[Route]NodeRef{direct: directTarget, relay: relayTarget}, start)
	directObserver := collector.Observer(direct)
	relayObserver := collector.Observer(relay)
	require.NotNil(t, directObserver)
	require.NotNil(t, relayObserver)
	wrongRelay := relay
	wrongRelay.ID = SSHRouteID("other-relay.example:22")
	require.Nil(t, collector.Observer(wrongRelay))

	directObserver(true, 11)
	directObserver(true, 3)
	directObserver(false, 5)
	relayObserver(true, 7)
	relayObserver(false, 19)

	var epoch string
	for sequence := int64(1); sequence <= 3; sequence++ {
		windowStart := start.Add(time.Duration(sequence-1) * businessWindowInterval)
		windowEnd := windowStart.Add(businessWindowInterval)
		batch := collector.closeWindow(windowEnd)
		require.NoError(t, batch.Validate(windowEnd))
		if sequence == 1 {
			epoch = batch.Epoch
		}
		require.Equal(t, epoch, batch.Epoch)
		require.Equal(t, source, batch.Source)
		wantDirect := Window{
			Sequence: sequence, Destination: directTarget, DestinationNamespace: direct.Namespace,
			Transport: direct.Transport, RouteID: direct.ID, Start: windowStart, End: windowEnd,
			BusinessConfigured: true, Business: &BusinessWindow{},
		}
		wantRelay := Window{
			Sequence: sequence, Destination: relayTarget, DestinationNamespace: relay.Namespace,
			Transport: relay.Transport, RouteID: relay.ID, Start: windowStart, End: windowEnd,
			BusinessConfigured: true, Business: &BusinessWindow{},
		}
		if sequence == 1 {
			*wantDirect.Business = BusinessWindow{UpBytes: 14, DownBytes: 5}
			*wantRelay.Business = BusinessWindow{UpBytes: 7, DownBytes: 19}
		}
		require.ElementsMatch(t, []Window{wantDirect, wantRelay}, batch.Windows)
	}
}

func TestBusinessCollectorRetainsNonSLAFailureOutcomes(t *testing.T) {
	source := NodeRef{ClusterID: "cluster-a", Name: "source", UID: "source-uid"}
	destination := NodeRef{ClusterID: "cluster-b", Name: "destination", UID: "destination-uid"}
	route := Route{Namespace: "agents-b", Node: "node", Transport: SSHRelay, ID: "relay"}
	start := time.Now().UTC().Add(-time.Second)
	collector := NewBusinessCollector(source, map[Route]NodeRef{route: destination}, start)
	collector.ConfigureProbe(route)
	collector.paths[route].probe.Outcomes = []ProbeOutcome{ProbeBusy, ProbeFailed, ProbeUnconfirmed}
	batch := collector.closeWindow(time.Now().UTC())
	require.Len(t, batch.Windows, 1)
	require.NotNil(t, batch.Windows[0].Probe)
	require.Equal(t, []ProbeOutcome{ProbeBusy, ProbeFailed, ProbeUnconfirmed}, batch.Windows[0].Probe.Outcomes)
	require.Zero(t, batch.Windows[0].Probe.TimeoutCount)
	require.Empty(t, batch.Windows[0].Probe.RTTMicroseconds)
	require.Empty(t, batch.Windows[0].Probe.ConnectMicroseconds)
}
