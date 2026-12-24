package pathhealth

import (
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

type TrendPoint struct {
	Start    time.Time       `json:"windowStart"`
	End      time.Time       `json:"windowEnd"`
	Business *BusinessSample `json:"business"`
	Probe    *ProbeSample    `json:"probe"`
}

// Trend is the history before now in buckets of a minute.
func Trend(rows []db.NetworkWindow, now time.Time, history time.Duration) []TrendPoint {
	n := int(history / trendBucket)
	end := now.Truncate(trendBucket)
	if now.After(end) {
		end = end.Add(trendBucket)
	}
	start := end.Add(-history)
	points := make([]TrendPoint, n)
	buckets := make([][]db.NetworkWindow, n)
	for _, row := range rows {
		if row.WindowEnd.Before(start) {
			continue
		}
		i := min(n-1, int(row.WindowEnd.Sub(start)/trendBucket))
		buckets[i] = append(buckets[i], row)
	}
	for i, bucket := range buckets {
		bucketStart := start.Add(time.Duration(i) * trendBucket)
		bucketEnd := bucketStart.Add(trendBucket)
		if bucketEnd.After(now) {
			bucketEnd = now
		}
		point := TrendPoint{Start: bucketStart, End: bucketEnd, Business: latestBusiness(bucket, bucketEnd)}
		if slices.ContainsFunc(bucket, func(row db.NetworkWindow) bool { return row.Window.Probe != nil }) {
			point.Probe, _, _ = probeSample(bucket, bucketEnd, trendBucket)
		}
		points[i] = point
	}
	return points
}
