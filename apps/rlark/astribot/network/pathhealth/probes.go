package pathhealth

import (
	"math"
	"slices"
	"time"

	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

const (
	freshFor    = 30 * time.Second
	probeWindow = 5 * time.Minute
	trendBucket = time.Minute

	// A percentile or a verdict takes this many samples.
	minimumSamples = 5
	// So many timeouts in a row are an outage, whatever the rate over the window.
	timeoutsInARow      = 3
	degradedNoReplyRate = .2
	degradedP95Ms       = 150
	// JavaScript reads no larger integer exactly.
	maxRate = 1<<53 - 1
)

func freshness(now, end time.Time) string {
	if now.Sub(end) > freshFor {
		return "stale"
	}
	return "fresh"
}

func business(row db.NetworkWindow, now time.Time) *BusinessSample {
	window := row.Window
	if window.Business == nil || !window.End.After(window.Start) {
		return nil
	}
	rate := func(bytes int64) int64 {
		return int64(min(maxRate, math.Round(float64(bytes)*8/window.End.Sub(window.Start).Seconds())))
	}
	return &BusinessSample{
		SampleWindow: SampleWindow{window.Start, window.End, row.ReceivedAt, freshness(now, window.End)},
		UpBPS:        rate(window.Business.UpBytes), DownBPS: rate(window.Business.DownBytes),
	}
}

// latestBusiness is the business traffic of the last window that measured any, nil without one.
func latestBusiness(rows []db.NetworkWindow, now time.Time) *BusinessSample {
	for _, row := range slices.Backward(rows) {
		if sample := business(row, now); sample != nil {
			return sample
		}
	}
	return nil
}

// probeSample sums up the probes whose windows ended in the history before now, with the path's state and its reason.
func probeSample(rows []db.NetworkWindow, now time.Time, history time.Duration) (*ProbeSample, string, *string) {
	sample, outcomes := aggregateProbes(rows, now, history)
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
		unsupported := &ProbeSample{SampleWindow: sample.SampleWindow}
		unsupported.State = "unsupported"
		return unsupported, "unsupported", &reason
	case observability.ProbeBusy, observability.ProbeFailed, observability.ProbeUnconfirmed, observability.ProbeTargetUnavailable:
		if sample.Settled == 0 {
			sample.State = "unavailable"
		}
		return sample, "unknown", &reason
	}
	state, reasonOfRate := replyState(sample, outcomes)
	return sample, state, reasonOfRate
}

func aggregateProbes(rows []db.NetworkWindow, now time.Time, history time.Duration) (*ProbeSample, []observability.ProbeOutcome) {
	var rtts, connectTimes []int64
	var last db.NetworkWindow
	var outcomes []observability.ProbeOutcome
	sample := &ProbeSample{}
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
	sample.SampleWindow = SampleWindow{cutoff, now, last.ReceivedAt, freshness(now, last.WindowEnd)}
	sample.Settled = sample.Timeout + sample.Disconnected + sample.Success
	sample.P50, sample.P95 = percentiles(rtts)
	sample.ConnectP50, sample.ConnectP95 = percentiles(connectTimes)
	return sample, outcomes
}

// replyState judges a path whose latest probe was answered or timed out.
func replyState(sample *ProbeSample, outcomes []observability.ProbeOutcome) (string, *string) {
	unanswered := func(outcome observability.ProbeOutcome) bool {
		return outcome == observability.ProbeTimedOut || outcome == observability.ProbeDialFailed || outcome == observability.ProbeDisconnected
	}
	notTimedOut := func(outcome observability.ProbeOutcome) bool { return outcome != observability.ProbeTimedOut }
	n := len(outcomes)
	if n >= timeoutsInARow && !slices.ContainsFunc(outcomes[n-timeoutsInARow:], notTimedOut) {
		return "timeout", ptr.To(string(observability.ProbeTimedOut))
	}
	if sample.Settled < minimumSamples {
		return "insufficient_samples", nil
	}
	recentFailure := slices.ContainsFunc(outcomes[max(0, n-2):], unanswered)
	noReplyRate := float64(sample.Timeout+sample.Disconnected) / float64(sample.Settled)
	if recentFailure && noReplyRate >= degradedNoReplyRate {
		return "degraded", ptr.To("no_reply_rate")
	}
	if sample.P95 != nil && *sample.P95 >= degradedP95Ms {
		return "degraded", ptr.To("high_rtt")
	}
	return "healthy", nil
}

func percentiles(samples []int64) (*float64, *float64) {
	if len(samples) < minimumSamples {
		return nil, nil
	}
	slices.Sort(samples)
	p50 := float64(samples[int(math.Ceil(float64(len(samples))*.5))-1]) / 1000
	p95 := float64(samples[int(math.Ceil(float64(len(samples))*.95))-1]) / 1000
	return &p50, &p95
}
