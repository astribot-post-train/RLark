package gateway

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

const (
	networkFreshness   = 30 * time.Second
	networkProbeWindow = 5 * time.Minute
	networkTrendBucket = time.Minute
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
		return int64(min(9007199254740991, math.Round(float64(bytes)*8/window.End.Sub(window.Start).Seconds())))
	}
	return &networkBusinessSample{
		networkSampleWindow: networkSampleWindow{window.Start, window.End, row.ReceivedAt, networkWindowFreshness(now, window.End)},
		UpBPS:               rate(window.Business.UpBytes), DownBPS: rate(window.Business.DownBytes),
	}
}

func networkProbe(rows []db.NetworkWindow, now time.Time, history time.Duration) (*networkProbeSample, string, *string) {
	var timeouts, successes, disconnects int
	var rtts, connectTimes []int64
	var last db.NetworkWindow
	var outcomes []observability.ProbeOutcome
	cutoff := now.Add(-history)
	for _, row := range rows {
		p := row.Window.Probe
		if p == nil || !row.Window.End.After(cutoff) || row.Window.End.After(now) {
			continue
		}
		last = row
		timeouts += p.TimeoutCount
		successes += len(p.RTTMicroseconds)
		// Legacy windows timed setup and exchange together.
		if len(p.ConnectMicroseconds) != 0 {
			rtts = append(rtts, p.RTTMicroseconds...)
			connectTimes = append(connectTimes, p.ConnectMicroseconds...)
		}
		if len(p.Outcomes) > 0 {
			outcomes = append(outcomes, p.Outcomes...)
			for _, outcome := range p.Outcomes {
				if outcome == observability.ProbeDialFailed || outcome == observability.ProbeDisconnected {
					disconnects++
				}
			}
		} else {
			for range p.TimeoutCount {
				outcomes = append(outcomes, observability.ProbeTimedOut)
			}
			for range p.RTTMicroseconds {
				outcomes = append(outcomes, observability.ProbeSucceeded)
			}
		}
	}
	settled := timeouts + disconnects + successes
	if len(outcomes) == 0 {
		return nil, "queued", nil
	}
	sourceState := networkWindowFreshness(now, last.WindowEnd)
	result := &networkProbeSample{
		networkSampleWindow: networkSampleWindow{cutoff, now, last.ReceivedAt, sourceState},
		Settled:             settled, Timeout: timeouts, Disconnected: disconnects, Success: successes,
	}
	result.P50, result.P95 = networkProbePercentiles(rtts)
	result.ConnectP50, result.ConnectP95 = networkProbePercentiles(connectTimes)
	if sourceState == "stale" {
		return result, "unknown", nil
	}
	latest := outcomes[len(outcomes)-1]
	reason := string(latest)
	switch latest {
	case observability.ProbeDialFailed, observability.ProbeDisconnected:
		return result, "unreachable", &reason
	case observability.ProbeRouteMismatch:
		sample := &networkProbeSample{networkSampleWindow: result.networkSampleWindow}
		sample.State = "unsupported"
		return sample, "unsupported", &reason
	case observability.ProbeBusy, observability.ProbeFailed, observability.ProbeUnconfirmed, observability.ProbeTargetUnavailable:
		if settled == 0 {
			result.State = "unavailable"
		}
		return result, "unknown", &reason
	}
	if n := len(outcomes); n >= 3 && outcomes[n-1] == observability.ProbeTimedOut &&
		outcomes[n-2] == observability.ProbeTimedOut && outcomes[n-3] == observability.ProbeTimedOut {
		return result, "timeout", &reason
	}
	if settled < 5 {
		return result, "insufficient_samples", nil
	}
	recentFailure := slices.ContainsFunc(outcomes[max(0, len(outcomes)-2):], func(outcome observability.ProbeOutcome) bool {
		return outcome == observability.ProbeTimedOut || outcome == observability.ProbeDialFailed || outcome == observability.ProbeDisconnected
	})
	if (recentFailure && float64(timeouts+disconnects)/float64(settled) >= .2) || (result.P95 != nil && *result.P95 >= 150) {
		degraded := "high_rtt"
		if recentFailure && float64(timeouts+disconnects)/float64(settled) >= .2 {
			degraded = "no_reply_rate"
		}
		return result, "degraded", &degraded
	}
	return result, "healthy", nil
}

func networkProbePercentiles(samples []int64) (*float64, *float64) {
	if len(samples) < 5 {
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
			for i := len(windows) - 1; i >= 0; i-- {
				if sample := networkBusiness(windows[i], now); sample != nil {
					path.Business = sample
					break
				}
			}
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
		bucketEnd := minTime(bucketStart.Add(networkTrendBucket), now)
		point := networkSamplePoint{Start: bucketStart, End: bucketEnd}
		for j := len(bucket) - 1; j >= 0; j-- {
			if point.Business = networkBusiness(bucket[j], bucketEnd); point.Business != nil {
				break
			}
		}
		if slices.ContainsFunc(bucket, func(row db.NetworkWindow) bool { return row.Window.Probe != nil }) {
			point.Probe, _, _ = networkProbe(bucket, bucketEnd, networkTrendBucket)
		}
		points[i] = point
	}
	return points
}

func minTime(first, second time.Time) time.Time {
	if first.Before(second) {
		return first
	}
	return second
}
