package gateway

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"

	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

const (
	networkFreshness   = 30 * time.Second
	networkProbeWindow = 5 * time.Minute
	networkTrendBucket = time.Minute

	// A percentile or a verdict takes this many samples.
	networkMinimumSamples = 5
	// So many timeouts in a row are an outage, whatever the rate over the window.
	networkTimeoutsInARow      = 3
	networkDegradedNoReplyRate = .2
	networkDegradedP95Ms       = 150
	// JavaScript reads no larger integer exactly.
	networkMaxRate = 1<<53 - 1
)

type networkClusterRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type networkNode struct {
	observability.NodeRef
	Online *bool `json:"online"`
}

type networkInventory struct {
	Clusters []networkClusterRef  `json:"clusters"`
	Nodes    []networkNode        `json:"nodes"`
	Paths    []networkPathSummary `json:"paths,omitempty"`
}

type networkPathHealth struct {
	SourceOnline      *bool   `json:"sourceOnline"`
	DestinationOnline *bool   `json:"destinationOnline"`
	ProbeState        string  `json:"probeState"`
	Reason            *string `json:"reason"`
}

type networkSampleWindow struct {
	WindowStart   time.Time `json:"windowStart"`
	WindowEnd     time.Time `json:"windowEnd"`
	LastUpdatedAt time.Time `json:"lastUpdatedAt"`
	State         string    `json:"state"`
}

type networkBusinessSample struct {
	networkSampleWindow
	UpBPS   int64 `json:"upBps"`
	DownBPS int64 `json:"downBps"`
}

type networkProbeSample struct {
	networkSampleWindow
	Settled      int      `json:"settledCount"`
	Timeout      int      `json:"timeoutCount"`
	Disconnected int      `json:"disconnectCount"`
	Success      int      `json:"successCount"`
	P50          *float64 `json:"rttP50Ms"`
	P95          *float64 `json:"rttP95Ms"`
	ConnectP50   *float64 `json:"connectP50Ms"`
	ConnectP95   *float64 `json:"connectP95Ms"`
}

type networkPathSummary struct {
	PathID           string                  `json:"pathId"`
	Source           observability.NodeRef   `json:"source"`
	Destination      observability.NodeRef   `json:"destination"`
	Transport        observability.Transport `json:"transport"`
	ProbeConfigured  bool                    `json:"probeConfigured"`
	BusinessExpected bool                    `json:"businessExpected"`
	Health           networkPathHealth       `json:"health"`
	Business         *networkBusinessSample  `json:"business"`
	Probe            *networkProbeSample     `json:"probe"`
}

type networkSamplePoint struct {
	Start    time.Time              `json:"windowStart"`
	End      time.Time              `json:"windowEnd"`
	Business *networkBusinessSample `json:"business"`
	Probe    *networkProbeSample    `json:"probe"`
}

func networkPathKey(row db.NetworkWindow) db.NetworkPathKey {
	return db.NetworkPathKey{SourceUID: row.SourceUID, DestinationUID: row.DestinationUID, Transport: row.Transport, RouteID: row.RouteID}
}

func networkPathID(key db.NetworkPathKey) string {
	encoded, _ := json.Marshal(key)
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func decodeNetworkPathID(id string) (db.NetworkPathKey, error) {
	var key db.NetworkPathKey
	if len(id) > 600 {
		return key, fmt.Errorf("invalid path ID")
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || json.Unmarshal(raw, &key) != nil || key.SourceUID == "" || key.DestinationUID == "" ||
		key.RouteID == "" || (key.Transport != observability.DirectTCP && key.Transport != observability.SSHRelay) ||
		networkPathID(key) != id {
		return db.NetworkPathKey{}, fmt.Errorf("invalid path ID")
	}
	return key, nil
}

func networkWindowFreshness(now, end time.Time) string {
	if now.Sub(end) > networkFreshness {
		return "stale"
	}
	return "fresh"
}

func networkBusiness(row db.NetworkWindow, now time.Time) *networkBusinessSample {
	window := row.Window
	if window.Business == nil || !window.End.After(window.Start) {
		return nil
	}
	rate := func(bytes int64) int64 {
		return int64(min(networkMaxRate, math.Round(float64(bytes)*8/window.End.Sub(window.Start).Seconds())))
	}
	return &networkBusinessSample{
		networkSampleWindow: networkSampleWindow{window.Start, window.End, row.ReceivedAt, networkWindowFreshness(now, window.End)},
		UpBPS:               rate(window.Business.UpBytes), DownBPS: rate(window.Business.DownBytes),
	}
}

// latestNetworkBusiness is the business traffic of the last window that measured any, nil without one.
func latestNetworkBusiness(rows []db.NetworkWindow, now time.Time) *networkBusinessSample {
	for _, row := range slices.Backward(rows) {
		if sample := networkBusiness(row, now); sample != nil {
			return sample
		}
	}
	return nil
}

// networkProbe sums up the probes whose windows ended in the history before now, with the path's state and its reason.
func networkProbe(rows []db.NetworkWindow, now time.Time, history time.Duration) (*networkProbeSample, string, *string) {
	sample, outcomes := aggregateNetworkProbes(rows, now, history)
	if len(outcomes) == 0 {
		return nil, "queued", nil
	}
	if sample.State == "stale" {
		return sample, "unknown", nil
	}
	latest := outcomes[len(outcomes)-1]
	reason := string(latest)
	switch latest {
	case observability.ProbeDialFailed, observability.ProbeDisconnected:
		return sample, "unreachable", &reason
	case observability.ProbeRouteMismatch:
		unsupported := &networkProbeSample{networkSampleWindow: sample.networkSampleWindow}
		unsupported.State = "unsupported"
		return unsupported, "unsupported", &reason
	case observability.ProbeBusy, observability.ProbeFailed, observability.ProbeUnconfirmed, observability.ProbeTargetUnavailable:
		if sample.Settled == 0 {
			sample.State = "unavailable"
		}
		return sample, "unknown", &reason
	}
	state, reasonOfRate := networkReplyState(sample, outcomes)
	return sample, state, reasonOfRate
}

func aggregateNetworkProbes(rows []db.NetworkWindow, now time.Time, history time.Duration) (*networkProbeSample, []observability.ProbeOutcome) {
	var rtts, connectTimes []int64
	var last db.NetworkWindow
	var outcomes []observability.ProbeOutcome
	sample := &networkProbeSample{}
	cutoff := now.Add(-history)
	for _, row := range rows {
		p := row.Window.Probe
		if p == nil || !row.Window.End.After(cutoff) || row.Window.End.After(now) {
			continue
		}
		last = row
		sample.Timeout += p.TimeoutCount
		sample.Success += len(p.RTTMicroseconds)
		rtts = append(rtts, p.RTTMicroseconds...)
		connectTimes = append(connectTimes, p.ConnectMicroseconds...)
		outcomes = append(outcomes, p.Outcomes...)
	}
	for _, outcome := range outcomes {
		if outcome == observability.ProbeDialFailed || outcome == observability.ProbeDisconnected {
			sample.Disconnected++
		}
	}
	sample.networkSampleWindow = networkSampleWindow{cutoff, now, last.ReceivedAt, networkWindowFreshness(now, last.WindowEnd)}
	sample.Settled = sample.Timeout + sample.Disconnected + sample.Success
	sample.P50, sample.P95 = networkProbePercentiles(rtts)
	sample.ConnectP50, sample.ConnectP95 = networkProbePercentiles(connectTimes)
	return sample, outcomes
}

// networkReplyState judges a path whose latest probe was answered or timed out.
func networkReplyState(sample *networkProbeSample, outcomes []observability.ProbeOutcome) (string, *string) {
	unanswered := func(outcome observability.ProbeOutcome) bool {
		return outcome == observability.ProbeTimedOut || outcome == observability.ProbeDialFailed || outcome == observability.ProbeDisconnected
	}
	notTimedOut := func(outcome observability.ProbeOutcome) bool { return outcome != observability.ProbeTimedOut }
	n := len(outcomes)
	if n >= networkTimeoutsInARow && !slices.ContainsFunc(outcomes[n-networkTimeoutsInARow:], notTimedOut) {
		return "timeout", ptr.To(string(observability.ProbeTimedOut))
	}
	if sample.Settled < networkMinimumSamples {
		return "insufficient_samples", nil
	}
	recentFailure := slices.ContainsFunc(outcomes[max(0, n-2):], unanswered)
	noReplyRate := float64(sample.Timeout+sample.Disconnected) / float64(sample.Settled)
	if recentFailure && noReplyRate >= networkDegradedNoReplyRate {
		return "degraded", ptr.To("no_reply_rate")
	}
	if sample.P95 != nil && *sample.P95 >= networkDegradedP95Ms {
		return "degraded", ptr.To("high_rtt")
	}
	return "healthy", nil
}

func networkProbePercentiles(samples []int64) (*float64, *float64) {
	if len(samples) < networkMinimumSamples {
		return nil, nil
	}
	slices.Sort(samples)
	p50 := float64(samples[int(math.Ceil(float64(len(samples))*.5))-1]) / 1000
	p95 := float64(samples[int(math.Ceil(float64(len(samples))*.95))-1]) / 1000
	return &p50, &p95
}

func networkSummaries(rows []db.NetworkWindow, inventory networkInventory, now time.Time) []networkPathSummary {
	nodes := make(map[string]networkNode, len(inventory.Nodes))
	for _, node := range inventory.Nodes {
		nodes[node.UID] = node
	}
	groups := make(map[db.NetworkPathKey][]db.NetworkWindow)
	for _, row := range rows {
		source, sourceCurrent := nodes[row.SourceUID]
		destination, destinationCurrent := nodes[row.DestinationUID]
		if !sourceCurrent || !destinationCurrent || source.NodeRef != row.Source || destination.NodeRef != row.Window.Destination {
			continue
		}
		key := networkPathKey(row)
		groups[key] = append(groups[key], row)
	}
	paths := make([]networkPathSummary, 0, len(groups))
	for key, windows := range groups {
		from, to := nodes[key.SourceUID], nodes[key.DestinationUID]
		last := windows[len(windows)-1]
		path := networkPathSummary{
			PathID: networkPathID(key), Source: from.NodeRef, Destination: to.NodeRef, Transport: key.Transport,
			ProbeConfigured: last.Window.ProbeConfigured || last.Window.Probe != nil,
			Health:          networkPathHealth{SourceOnline: from.Online, DestinationOnline: to.Online, ProbeState: "unconfigured"},
		}
		if path.ProbeConfigured {
			path.Probe, path.Health.ProbeState, path.Health.Reason = networkProbe(windows, now, networkProbeWindow)
		}
		path.BusinessExpected = last.Window.BusinessConfigured || last.Window.Business != nil
		if path.BusinessExpected {
			path.Business = latestNetworkBusiness(windows, now)
		}
		paths = append(paths, path)
	}
	return paths
}

func networkTrend(rows []db.NetworkWindow, now time.Time, history time.Duration) []networkSamplePoint {
	n := int(history / networkTrendBucket)
	end := now.Truncate(networkTrendBucket)
	if now.After(end) {
		end = end.Add(networkTrendBucket)
	}
	start := end.Add(-history)
	points := make([]networkSamplePoint, n)
	buckets := make([][]db.NetworkWindow, n)
	for _, row := range rows {
		if row.WindowEnd.Before(start) {
			continue
		}
		i := min(n-1, int(row.WindowEnd.Sub(start)/networkTrendBucket))
		buckets[i] = append(buckets[i], row)
	}
	for i, bucket := range buckets {
		bucketStart := start.Add(time.Duration(i) * networkTrendBucket)
		bucketEnd := bucketStart.Add(networkTrendBucket)
		if bucketEnd.After(now) {
			bucketEnd = now
		}
		point := networkSamplePoint{Start: bucketStart, End: bucketEnd, Business: latestNetworkBusiness(bucket, bucketEnd)}
		if slices.ContainsFunc(bucket, func(row db.NetworkWindow) bool { return row.Window.Probe != nil }) {
			point.Probe, _, _ = networkProbe(bucket, bucketEnd, networkTrendBucket)
		}
		points[i] = point
	}
	return points
}
